package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	notify "github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

type orderEvent struct {
	TradeNo  string `json:"trade_no"`
	OrderNo  string `json:"order_no"`
	ShopID   string `json:"shop_id"`
	BuyerID  string `json:"buyer_id"`
	PayCents int64  `json:"pay_cents"`
	Orders   []struct {
		OrderNo string `json:"order_no"`
		ShopID  string `json:"shop_id"`
	} `json:"orders"`
}

// HandleEvent 供 cg_notify 消费订单事件，生成买家与商家站内信。商家收件人是店铺 ID，同店铺员工共享。
// 每位收件人用事件 ID 作幂等键，重投或部分失败后重试不会重复发信。
func (s *Service) HandleEvent(ctx context.Context, event mq.Envelope) error {
	var data orderEvent
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return fmt.Errorf("%w: 通知事件载荷: %v", mq.ErrPermanent, err)
	}
	buyer, err := strconv.ParseInt(data.BuyerID, 10, 64)
	if err != nil || buyer <= 0 {
		return fmt.Errorf("%w: 买家 ID 不合法", mq.ErrPermanent)
	}
	var messages []*notify.SendReq
	switch event.EventType {
	case "order.paid":
		if len(data.Orders) == 0 || data.PayCents <= 0 {
			return fmt.Errorf("%w: 支付事件缺少店铺单或金额", mq.ErrPermanent)
		}
		link := "/orders"
		if len(data.Orders) == 1 {
			link = "/orders/" + data.Orders[0].OrderNo
		}
		messages = append(messages, &notify.SendReq{UserType: "buyer", UserId: buyer, Type: "trade", Title: "支付成功",
			Body: fmt.Sprintf("订单已支付 ¥%d.%02d，商家会尽快发货。", data.PayCents/100, data.PayCents%100), Link: &link})
		for _, o := range data.Orders {
			shop, err := strconv.ParseInt(o.ShopID, 10, 64)
			if err != nil || shop <= 0 || o.OrderNo == "" {
				return fmt.Errorf("%w: 店铺单不合法", mq.ErrPermanent)
			}
			shopLink := "/orders/" + o.OrderNo
			messages = append(messages, &notify.SendReq{UserType: "merchant", UserId: shop, Type: "order", Title: "新订单待发货",
				Body: fmt.Sprintf("订单 %s 已支付，请在 48 小时内发货。", o.OrderNo), Link: &shopLink})
		}
	case "order.shipped":
		if data.OrderNo == "" {
			return fmt.Errorf("%w: 发货事件缺少店铺单号", mq.ErrPermanent)
		}
		link := "/orders/" + data.OrderNo
		messages = append(messages, &notify.SendReq{UserType: "buyer", UserId: buyer, Type: "trade", Title: "你的包裹已发出",
			Body: fmt.Sprintf("订单 %s 已发货，可在订单详情查看物流。", data.OrderNo), Link: &link})
	case "order.remind_ship":
		shop, err := strconv.ParseInt(data.ShopID, 10, 64)
		if err != nil || shop <= 0 || data.OrderNo == "" {
			return fmt.Errorf("%w: 催发货事件缺少店铺或单号", mq.ErrPermanent)
		}
		link := "/orders/" + data.OrderNo
		messages = append(messages, &notify.SendReq{UserType: "merchant", UserId: shop, Type: "order", Title: "买家催发货",
			Body: fmt.Sprintf("订单 %s 的买家在等发货，请尽快处理。", data.OrderNo), Link: &link})
	default:
		return fmt.Errorf("%w: 不支持的通知事件 %s", mq.ErrPermanent, event.EventType)
	}
	for _, m := range messages {
		m.IdempotencyKey = event.EventID
		if _, err := s.Send(ctx, m); err != nil {
			if errs.Is(err, errs.Invalid("")) || errs.Is(err, errs.IdempotencyReused) {
				return fmt.Errorf("%w: %w", mq.ErrPermanent, err)
			}
			return err
		}
	}
	return nil
}
