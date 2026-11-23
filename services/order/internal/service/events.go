package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

func (s *Service) HandleEvent(ctx context.Context, event mq.Envelope) error {
	if event.EventType == "review.submitted" {
		return s.applyReviewSubmitted(ctx, event, nil)
	}
	if event.EventType == "order.shipped" {
		return s.sendShipmentToLogistics(ctx, event.Data)
	}
	if event.EventType == "logistics.delivered" {
		return s.scheduleAutoReceipt(ctx, event.Data)
	}
	if strings.HasPrefix(event.EventType, "aftersale.") {
		return s.applyAftersale(ctx, event)
	}
	if event.EventType == "flashsale.reserved" {
		return s.flashReserved(ctx, event.Data)
	}
	var data struct {
		TradeNo     string `json:"trade_no"`
		PaymentNo   string `json:"payment_no"`
		AmountCents int64  `json:"amount_cents"`
		PaidAtMS    int64  `json:"paid_at_ms"`
	}
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return fmt.Errorf("%w: 订单事件载荷: %v", mq.ErrPermanent, err)
	}
	if data.TradeNo == "" {
		return fmt.Errorf("%w: 缺少交易单号", mq.ErrPermanent)
	}
	switch event.EventType {
	case "payment.succeeded":
		if data.AmountCents <= 0 || data.PaymentNo == "" {
			return fmt.Errorf("%w: 支付事件缺少支付单号或金额", mq.ErrPermanent)
		}
		// 旧事件用支付服务同事务登记的信封时间，避免按消费时间延长发货窗口。
		paidAt := event.OccurredAt
		if data.PaidAtMS > 0 {
			paidAt = time.UnixMilli(data.PaidAtMS)
		}
		if paidAt.IsZero() || data.PaidAtMS < 0 {
			return fmt.Errorf("%w: 支付成功时间不合法", mq.ErrPermanent)
		}
		return s.markPaid(ctx, data.TradeNo, data.PaymentNo, data.AmountCents, paidAt)
	case "order.close_timeout":
		_, err := s.closeTrade(ctx, &order.TradeRefReq{TradeNo: data.TradeNo}, true, "system", "超时未支付")
		return err
	default:
		return fmt.Errorf("%w: 不支持的订单事件 %s", mq.ErrPermanent, event.EventType)
	}
}

// applyAftersale 消费 vc_aftersale：opened 占用店铺单的进行中售后计数，closed 释放，refunded 释放并把退款金额累加到订单行；
// 随后按计数与各行已退金额重算店铺单售后标记（in_progress / refunded / partially_refunded / none）。
// 同一售后单可能多次 opened/closed（拒绝后申请平台介入），按事件 ID 去重；refunded 每张售后单只有一次，按售后单号去重。
func (s *Service) applyAftersale(ctx context.Context, event mq.Envelope) error {
	var data struct {
		AsNo        string `json:"as_no"`
		OrderNo     string `json:"order_no"`
		OrderItemID string `json:"order_item_id"`
		AmountCents int64  `json:"amount_cents"`
	}
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return fmt.Errorf("%w: 售后事件载荷: %v", mq.ErrPermanent, err)
	}
	item, err := strconv.ParseInt(data.OrderItemID, 10, 64)
	if err != nil || data.AsNo == "" || len(data.AsNo) > 32 || data.AmountCents <= 0 {
		return fmt.Errorf("%w: 售后事件缺少售后单号、订单行或金额", mq.ErrPermanent)
	}
	shard, err := s.shardByNo(data.OrderNo)
	if err != nil {
		return fmt.Errorf("%w: 售后事件的订单号 %q 不合法", mq.ErrPermanent, data.OrderNo)
	}
	delta, key := -1, event.EventID
	switch event.EventType {
	case "aftersale.opened":
		delta = 1
	case "aftersale.closed":
	case "aftersale.refunded":
		key = "aftersale.refunded:" + data.AsNo
	default:
		return fmt.Errorf("%w: 不支持的售后事件 %s", mq.ErrPermanent, event.EventType)
	}
	_, err = outbox.Consume(ctx, shard.DB, "cg_order", key, func(tx *sql.Tx) error {
		n, err := store.Affected(tx.ExecContext(ctx, shard.SQL(`UPDATE {shop_order} SET aftersale_active=aftersale_active+? WHERE order_no=? AND aftersale_active+?>=0`, "shop_order"),
			delta, data.OrderNo, delta))
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("%w: 店铺单 %s 不存在或售后计数不一致（%s %s）", mq.ErrPermanent, data.OrderNo, event.EventType, data.AsNo)
		}
		if event.EventType == "aftersale.refunded" {
			n, err := store.Affected(tx.ExecContext(ctx, shard.SQL(`UPDATE {order_item} SET refunded_cents=refunded_cents+? WHERE id=? AND order_no=? AND refunded_cents+?<=pay_cents`, "order_item"),
				data.AmountCents, item, data.OrderNo, data.AmountCents))
			if err != nil {
				return err
			}
			if n != 1 {
				return fmt.Errorf("%w: 订单行 %d 不存在或累计退款超过实付（%s）", mq.ErrPermanent, item, data.AsNo)
			}
		}
		_, err = tx.ExecContext(ctx, shard.SQL(`UPDATE {shop_order} o SET o.aftersale_status=CASE
WHEN o.aftersale_active>0 THEN 'in_progress'
WHEN NOT EXISTS (SELECT 1 FROM {order_item} i WHERE i.order_no=o.order_no AND i.refunded_cents>0) THEN 'none'
WHEN NOT EXISTS (SELECT 1 FROM {order_item} i WHERE i.order_no=o.order_no AND i.refunded_cents<i.pay_cents) THEN 'refunded'
ELSE 'partially_refunded' END
WHERE o.order_no=?`, "shop_order", "order_item"), data.OrderNo)
		return err
	})
	if err != nil {
		return fmt.Errorf("order: 处理 %s %s: %w", event.EventType, data.AsNo, err)
	}
	return nil
}
