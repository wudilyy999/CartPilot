package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/sharding"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

var shipWaybill = regexp.MustCompile(`^[A-Z0-9]{8,20}$`)

var shipmentAftersaleBlock = errs.Business("AFTERSALE_IN_PROGRESS", "请先处理订单正在进行的售后")

// ShipShopOrder 将店铺归属、订单状态、运单唯一性和发货事件放在同一订单库事务。
func (s *Service) ShipShopOrder(ctx context.Context, req *order.ShipShopOrderReq) (*order.EmptyResult_, error) {
	no, shop := req.GetOrderNo(), req.GetShopId()
	shard, err := s.shopOrderShard(shop, no)
	if err != nil {
		return nil, err
	}
	carrier, waybill := req.GetCarrier(), req.GetWaybillNo()
	switch carrier {
	case "sf", "zto", "jd", "yto", "yd", "ems":
	default:
		return nil, errs.InvalidField("carrier", "请选择支持的承运商")
	}
	if !shipWaybill.MatchString(waybill) {
		return nil, errs.InvalidField("waybill_no", "运单号须为 8–20 位字母或数字")
	}
	// 持订单事务向售后复核的请求最多占用一半连接，保留订单读取能力。
	if err := s.crossService.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer s.crossService.Release(1)
	err = store.Tx(ctx, shard.DB, func(tx *sql.Tx) error {
		var state, tradeNo, saleStatus string
		var buyer, active int64
		err := tx.QueryRowContext(ctx, shard.SQL(`SELECT status, trade_no, buyer_id, aftersale_active, aftersale_status
FROM {shop_order} WHERE order_no=? AND shop_id=? FOR UPDATE`, "shop_order"), no, shop).
			Scan(&state, &tradeNo, &buyer, &active, &saleStatus)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		var shippedCarrier, shippedWaybill string
		err = tx.QueryRowContext(ctx, `SELECT carrier, waybill_no FROM merchant_shipment WHERE order_no=? AND shop_id=?`, no, shop).
			Scan(&shippedCarrier, &shippedWaybill)
		if err == nil {
			if carrier != shippedCarrier || waybill != shippedWaybill {
				return errs.Business("SHIPMENT_ORDER_CONFLICT", "该订单已使用其他承运商或运单号")
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if state != statusPaid || saleStatus == "refunded" {
			return errs.Conflict(state)
		}
		if active > 0 {
			return shipmentAftersaleBlock
		}
		// 售后投影可能尚未收到 opened，再核对售后服务已有的最近售后接口。
		blocked, err := s.hasActiveOrderAftersale(ctx, tx, shard, no, buyer, true)
		if err != nil {
			return err
		}
		if blocked {
			return shipmentAftersaleBlock
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO merchant_shipment (order_no, shop_id, carrier, waybill_no, created_at)
VALUES (?, ?, ?, ?, UTC_TIMESTAMP(3))`, no, shop, carrier, waybill); err != nil {
			if store.IsDuplicate(err) {
				return errs.Business("WAYBILL_EXISTS", "该承运商的运单已属于其他订单")
			}
			return err
		}
		if _, err = tx.ExecContext(ctx, shard.SQL(`UPDATE {shop_order} SET status='shipped', shipped_at=UTC_TIMESTAMP(3)
WHERE order_no=? AND shop_id=? AND status='paid'`, "shop_order"), no, shop); err != nil {
			return err
		}
		logID, err := s.ids.Next()
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, shard.SQL(`INSERT INTO {order_status_log}
(id, order_no, from_status, to_status, actor, created_at) VALUES (?, ?, 'paid', 'shipped', 'merchant', UTC_TIMESTAMP(3))`,
			"order_status_log"), logID, no); err != nil {
			return err
		}
		_, err = s.events.Add(ctx, tx, outbox.Event{
			Topic: "vc_order", Tag: "shipped", Type: "order.shipped", ShardingKey: tradeNo,
			Data: map[string]any{"order_no": no, "trade_no": tradeNo, "buyer_id": fmt.Sprint(buyer), "shop_id": fmt.Sprint(shop),
				"carrier": carrier, "waybill_no": waybill},
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("order: 商家发货: %w", err)
	}
	return &order.EmptyResult_{Ok: true}, nil
}

func (s *Service) hasActiveOrderAftersale(ctx context.Context, tx *sql.Tx, shard sharding.Shard, no string, buyer int64, refundOnly bool) (bool, error) {
	rows, err := tx.QueryContext(ctx, shard.SQL(`SELECT id FROM {order_item} WHERE order_no=? ORDER BY id`, "order_item"), no)
	if err != nil {
		return false, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return false, errors.Join(err, rows.Close())
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return false, err
	}
	for items := range slices.Chunk(ids, 100) {
		sales, err := s.LatestShipmentAftersales(ctx, &aftersale.LatestByItemsReq{BuyerId: buyer, OrderItemIds: items})
		if err != nil {
			return false, errors.Join(errs.Degraded("shipment_aftersale"), err)
		}
		for _, sale := range sales.GetItems() {
			if !refundOnly || sale.GetType() == "refund_only" {
				switch sale.GetStatus() {
				case "refunded", "rejected", "closed", "cancelled":
				default:
					return true, nil
				}
			}
		}
	}
	return false, nil
}

// cg_order 使用与通知相同的持久化事件重试物流 RPC，物流按相同订单与运单去重。
func (s *Service) sendShipmentToLogistics(ctx context.Context, data json.RawMessage) error {
	var req logistics.CreateShipmentReq
	if err := json.Unmarshal(data, &req); err != nil {
		return fmt.Errorf("%w: 发货事件载荷: %w", mq.ErrPermanent, err)
	}
	if req.Carrier == "" && req.WaybillNo == "" {
		return nil // 兼容旧的、不带运单的发货事件。
	}
	if req.OrderNo == "" || req.Carrier == "" || req.WaybillNo == "" {
		return fmt.Errorf("%w: 发货事件缺少运单字段", mq.ErrPermanent)
	}
	_, err := s.CreateLogisticsShipment(ctx, &req)
	if e, ok := errs.As(err); ok && !e.Retryable && e.Status < 500 {
		return fmt.Errorf("%w: %w", mq.ErrPermanent, err)
	}
	return err
}
