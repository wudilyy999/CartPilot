package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func TestOnlyFullTradeRefundReturnsLiveCoupons(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	for i, paidFirst := range []bool{true, false} {
		buyer := int64(i + 1)
		trade := fmt.Sprintf("T%d", i)
		var templates []int64
		for range 2 {
			tpl := f.template(t, 2, 1)
			templates = append(templates, tpl)
			if _, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: buyer, TemplateId: tpl}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := f.s.Lock(ctx, &marketing.LockReq{UserId: buyer, TradeNo: trade, TemplateIds: templates}); err != nil {
			t.Fatal(err)
		}
		paid := event(t, fmt.Sprintf("paid-%d", i), "order.paid", orderEvent{TradeNo: trade})
		if paidFirst {
			if err := f.s.HandleEvent(ctx, paid); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := f.s.db.Exec("UPDATE user_coupon SET expires_at=UTC_TIMESTAMP(3) WHERE template_id=?", templates[1]); err != nil {
			t.Fatal(err)
		}
		total := func(n int) error {
			return f.s.HandleEvent(ctx, mq.Envelope{SchemaVersion: 1, EventID: fmt.Sprintf("refund-%d-%d", i, n), EventType: "aftersale.refund_total", Data: json.RawMessage(fmt.Sprintf(`{"buyer_id":"%d","trade_no":%q,"refunded_cents":%d}`, buyer, trade, n))})
		}
		f.s.ReadTrade = func(context.Context, *order.GetTradeReq) (*order.TradeView, error) {
			return nil, errors.New("订单服务超时")
		}
		if err := total(150); err == nil || errors.Is(err, mq.ErrPermanent) {
			t.Fatalf("查单暂时失败应重试: %v", err)
		}
		f.s.ReadTrade = func(_ context.Context, req *order.GetTradeReq) (*order.TradeView, error) {
			if req.BuyerId != buyer || req.TradeNo != trade {
				t.Fatal(req)
			}
			return &order.TradeView{TradeNo: trade, PayCents: 150}, nil
		}
		if err := total(100); err != nil {
			t.Fatal(err)
		}
		assertStatusCount(t, f, buyer, "unused", 0)
		if err := total(151); !errors.Is(err, mq.ErrPermanent) {
			t.Fatalf("超实付 %v", err)
		}
		if err := total(150); err != nil {
			t.Fatal(err)
		}
		assertStatusCount(t, f, buyer, "unused", 1)
		if _, err := f.s.Lock(ctx, &marketing.LockReq{UserId: buyer, TradeNo: "new-" + trade, TemplateIds: templates[:1]}); err != nil {
			t.Fatal(err)
		}
		if err := total(150); err != nil {
			t.Fatal(err)
		}
		if err := total(100); err != nil {
			t.Fatal(err)
		}
		if err := f.s.HandleEvent(ctx, paid); err != nil {
			t.Fatal(err)
		}
		assertStatusCount(t, f, buyer, "used", 1)
		assertStatusCount(t, f, buyer, "locked", 1)
	}
}
