package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	notify "github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func orderEnvelope(t *testing.T, id, typ string, data any) mq.Envelope {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return mq.Envelope{EventID: id, EventType: typ, SchemaVersion: 1, Data: raw}
}

func TestOrderEventsNotifyBuyerAndShopsOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	paid := orderEnvelope(t, "evt-paid", "order.paid", map[string]any{
		"trade_no": "T1", "buyer_id": "7", "pay_cents": 87310,
		"orders": []map[string]string{{"order_no": "O1", "shop_id": "10"}, {"order_no": "O2", "shop_id": "11"}},
	})
	for range 3 {
		if err := f.s.HandleEvent(ctx, paid); err != nil {
			t.Fatal(err)
		}
	}
	shipped := orderEnvelope(t, "evt-shipped", "order.shipped", map[string]any{"order_no": "O1", "trade_no": "T1", "buyer_id": "7", "shop_id": "10", "pay_cents": 50000})
	if err := f.s.HandleEvent(ctx, shipped); err != nil {
		t.Fatal(err)
	}
	buyer, err := f.s.List(ctx, &notify.ListReq{UserType: "buyer", UserId: 7, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(buyer.Items) != 2 || buyer.Items[1].Title != "支付成功" || buyer.Items[1].Body != "订单已支付 ¥873.10，商家会尽快发货。" || buyer.Items[1].GetLink() != "/orders" || buyer.Items[0].GetLink() != "/orders/O1" {
		t.Fatalf("买家站内信=%+v", buyer.Items)
	}
	for shop, order := range map[int64]string{10: "O1", 11: "O2"} {
		got, err := f.s.List(ctx, &notify.ListReq{UserType: "merchant", UserId: shop, Limit: 50})
		if err != nil || len(got.Items) != 1 || got.Items[0].Type != "order" || got.Items[0].GetLink() != "/orders/"+order {
			t.Fatalf("店铺 %d 站内信=%+v %v", shop, got, err)
		}
	}
	// 买家催发货：只通知对应店铺，重投不重复。
	remind := orderEnvelope(t, "evt-remind", "order.remind_ship", map[string]any{"order_no": "O2", "trade_no": "T1", "buyer_id": "7", "shop_id": "11"})
	for range 2 {
		if err := f.s.HandleEvent(ctx, remind); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.s.List(ctx, &notify.ListReq{UserType: "merchant", UserId: 11, Limit: 50})
	if err != nil || len(got.Items) != 2 || got.Items[0].Title != "买家催发货" || got.Items[0].GetLink() != "/orders/O2" {
		t.Fatalf("催发货站内信=%+v %v", got, err)
	}
}

func TestBadOrderEventsGoToDeadLetter(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	broken := orderEnvelope(t, "broken", "order.paid", nil)
	broken.Data = []byte("{")
	for name, e := range map[string]mq.Envelope{
		"payload":    broken,
		"buyer":      orderEnvelope(t, "buyer", "order.shipped", map[string]any{"order_no": "O1", "buyer_id": "0"}),
		"no_orders":  orderEnvelope(t, "orders", "order.paid", map[string]any{"buyer_id": "7", "pay_cents": 100}),
		"bad_shop":   orderEnvelope(t, "shop", "order.paid", map[string]any{"buyer_id": "7", "pay_cents": 100, "orders": []map[string]string{{"order_no": "O1", "shop_id": "x"}}}),
		"no_order":   orderEnvelope(t, "order", "order.shipped", map[string]any{"buyer_id": "7"}),
		"event_type": orderEnvelope(t, "type", "order.closed", map[string]any{"buyer_id": "7"}),
		"remind":     orderEnvelope(t, "remind", "order.remind_ship", map[string]any{"buyer_id": "7", "order_no": "O1"}),
	} {
		if err := f.s.HandleEvent(ctx, e); !errors.Is(err, mq.ErrPermanent) {
			t.Fatalf("%s 应转入死信: %v", name, err)
		}
	}
	n, err := f.s.UnreadCount(ctx, &notify.CountReq{UserType: "buyer", UserId: 7})
	if err != nil || n.GetUnread() != 0 {
		t.Fatalf("非法事件不应发信: %+v %v", n, err)
	}
}
