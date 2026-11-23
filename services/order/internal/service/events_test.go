package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func TestPaymentAndTimeoutEvents(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	svc, db, router := newService(t, stock)
	ctx := context.Background()
	created, err := svc.CreateTrade(ctx, createReq("events"))
	if err != nil {
		t.Fatal(err)
	}
	tradeNo := created.GetTrade().GetTradeNo()
	orderNo := created.GetTrade().GetOrderNos()[0]
	data, err := json.Marshal(map[string]any{"trade_no": tradeNo, "payment_no": "P-1", "amount_cents": created.GetTrade().GetPayCents() - 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.HandleEvent(ctx, mq.Envelope{EventType: "payment.succeeded", OccurredAt: time.Now().UTC(), Data: data}); !errors.Is(err, mq.ErrPermanent) || !strings.Contains(err.Error(), "支付金额与交易单不一致") {
		t.Fatalf("金额不符应隔离: %v", err)
	}
	assertStatus(t, svc, orderNo, statusPending)
	confirmedAt := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Millisecond)
	data, err = json.Marshal(map[string]any{"trade_no": tradeNo, "payment_no": "P-1", "amount_cents": created.GetTrade().GetPayCents(), "paid_at_ms": confirmedAt.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.HandleEvent(ctx, mq.Envelope{EventType: "order.close_timeout", Data: data}); err == nil {
		t.Fatal("提前关单必须等待截止时间")
	}
	for range 2 {
		if err := svc.HandleEvent(ctx, mq.Envelope{EventType: "payment.succeeded", OccurredAt: confirmedAt.Add(time.Second), Data: data}); err != nil {
			t.Fatal(err)
		}
	}
	assertStatus(t, svc, orderNo, statusPaid)
	var paidAt time.Time
	if err := db.QueryRow("SELECT paid_at FROM "+router.ByBuyer(buyer).Table("shop_order")+" WHERE order_no=?", orderNo).Scan(&paidAt); err != nil || !paidAt.Equal(confirmedAt) {
		t.Fatalf("订单应保留支付成功时间，实际 %v，预期 %v：%v", paidAt, confirmedAt, err)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox WHERE tag='paid'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("重复支付产生 %d 个 paid 事件", count)
	}
	legacy, err := svc.CreateTrade(ctx, createReq("legacy-payment-event"))
	if err != nil {
		t.Fatal(err)
	}
	legacyTrade := legacy.GetTrade()
	legacyAt := confirmedAt.Add(time.Minute)
	legacyEvent := mq.Envelope{EventType: "payment.succeeded", OccurredAt: legacyAt,
		Data: json.RawMessage(fmt.Sprintf(`{"trade_no":%q,"payment_no":"P-legacy","amount_cents":%d}`, legacyTrade.GetTradeNo(), legacyTrade.GetPayCents()))}
	for range 2 {
		if err := svc.HandleEvent(ctx, legacyEvent); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.QueryRow("SELECT paid_at FROM "+router.ByBuyer(buyer).Table("shop_order")+" WHERE order_no=?", legacyTrade.GetOrderNos()[0]).Scan(&paidAt); err != nil || !paidAt.Equal(legacyAt) {
		t.Fatalf("旧支付消息应使用信封时间：%v / %v", paidAt, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE tag='paid' AND sharding_key=?`, legacyTrade.GetTradeNo()).Scan(&count); err != nil || count != 1 {
		t.Fatalf("旧支付消息重放只能记一次：%d / %v", count, err)
	}
	other, err := svc.CreateTrade(ctx, createReq("expired-events"))
	if err != nil {
		t.Fatal(err)
	}
	tradeNo = other.GetTrade().GetTradeNo()
	if _, err := db.ExecContext(ctx, "UPDATE "+router.ByBuyer(buyer).Table("trade")+" SET pay_deadline=UTC_TIMESTAMP(3)-INTERVAL 1 MINUTE WHERE trade_no=?", tradeNo); err != nil {
		t.Fatal(err)
	}
	data, err = json.Marshal(map[string]any{"trade_no": tradeNo, "payment_no": "P-2", "amount_cents": other.GetTrade().GetPayCents()})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.HandleEvent(ctx, mq.Envelope{EventType: "order.close_timeout", Data: data}); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, svc, other.GetTrade().GetOrderNos()[0], statusClosed)
	if err := svc.HandleEvent(ctx, mq.Envelope{EventType: "payment.succeeded", OccurredAt: time.Now().UTC(), Data: data}); !errors.Is(err, mq.ErrPermanent) {
		t.Fatalf("关单后到账不能静默丢弃: %v", err)
	}
}

// 售后事件：opened/closed 维护进行中计数，refunded 累加订单行已退金额（按售后单号去重），店铺单售后标记随之重算。
func TestAftersaleEvents(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	svc, db, router := newService(t, stock)
	ctx := context.Background()
	created, err := svc.CreateTrade(ctx, createReq("aftersale-events"))
	if err != nil {
		t.Fatal(err)
	}
	trade := created.GetTrade()
	orderNo := trade.GetOrderNos()[0]
	if err := svc.markPaid(ctx, trade.GetTradeNo(), "P-1", trade.GetPayCents(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	shard := router.ByBuyer(buyer)
	var items []int64
	pay := map[int64]int64{}
	rows, err := db.QueryContext(ctx, "SELECT id, pay_cents FROM "+shard.Table("order_item")+" WHERE order_no=? ORDER BY id", orderNo)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, cents int64
		if err := rows.Scan(&id, &cents); err != nil {
			t.Fatal(err)
		}
		items = append(items, id)
		pay[id] = cents
	}
	if err := rows.Close(); err != nil || len(items) != 2 {
		t.Fatalf("订单行 = %v, %v", items, err)
	}
	send := func(eventID, eventType, asNo string, item, amount int64) error {
		t.Helper()
		data, err := json.Marshal(map[string]any{"as_no": asNo, "order_no": orderNo, "order_item_id": fmt.Sprint(item), "shop_id": "10", "buyer_id": "7", "amount_cents": amount})
		if err != nil {
			t.Fatal(err)
		}
		return svc.HandleEvent(ctx, mq.Envelope{EventID: eventID, EventType: eventType, Data: data})
	}
	check := func(wantStatus string, wantActive int, wantRefunded ...int64) {
		t.Helper()
		var status string
		var active int
		if err := db.QueryRowContext(ctx, "SELECT aftersale_status, aftersale_active FROM "+shard.Table("shop_order")+" WHERE order_no=?", orderNo).Scan(&status, &active); err != nil {
			t.Fatal(err)
		}
		if status != wantStatus || active != wantActive {
			t.Fatalf("售后标记 = %s/%d, want %s/%d", status, active, wantStatus, wantActive)
		}
		for i, id := range items {
			var refunded int64
			if err := db.QueryRowContext(ctx, "SELECT refunded_cents FROM "+shard.Table("order_item")+" WHERE id=?", id).Scan(&refunded); err != nil {
				t.Fatal(err)
			}
			if refunded != wantRefunded[i] {
				t.Fatalf("订单行 %d 已退 %d, want %d", id, refunded, wantRefunded[i])
			}
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(send("e1", "aftersale.opened", "A1", items[0], 10000))
	must(send("e1", "aftersale.opened", "A1", items[0], 10000)) // 重复投递
	check("in_progress", 1, 0, 0)
	must(send("e2", "aftersale.refunded", "A1", items[0], 10000))
	must(send("e3", "aftersale.refunded", "A1", items[0], 10000)) // 同一售后单换了事件 ID 也只累加一次
	check("partially_refunded", 0, 10000, 0)
	// 拒绝后申请介入：同一售后单 opened → closed → opened，最终撤销关闭。
	must(send("e4", "aftersale.opened", "A2", items[1], 5000))
	must(send("e5", "aftersale.closed", "A2", items[1], 5000))
	must(send("e6", "aftersale.opened", "A2", items[1], 5000))
	check("in_progress", 1, 10000, 0)
	must(send("e7", "aftersale.closed", "A2", items[1], 5000))
	check("partially_refunded", 0, 10000, 0)
	// 退满两行后为全部退款。
	must(send("e8", "aftersale.opened", "A3", items[0], pay[items[0]]-10000))
	must(send("e9", "aftersale.refunded", "A3", items[0], pay[items[0]]-10000))
	must(send("e10", "aftersale.opened", "A4", items[1], pay[items[1]]))
	must(send("e11", "aftersale.refunded", "A4", items[1], pay[items[1]]))
	check("refunded", 0, pay[items[0]], pay[items[1]])

	// 不一致的事件转死信，不改动数据：未 opened 就 closed、超额退款、载荷缺字段、未知事件。
	for _, bad := range []func() error{
		func() error { return send("e12", "aftersale.closed", "A5", items[0], 1) },
		func() error {
			return errors.Join(send("e13", "aftersale.opened", "A6", items[0], 1), send("e14", "aftersale.refunded", "A6", items[0], 1))
		},
		func() error { return send("e15", "aftersale.opened", "", items[0], 1) },
		func() error { return send("e16", "aftersale.approved", "A7", items[0], 1) },
	} {
		if err := bad(); !errors.Is(err, mq.ErrPermanent) {
			t.Fatalf("不一致事件应转死信: %v", err)
		}
	}
	check("in_progress", 1, pay[items[0]], pay[items[1]])
	var consumed int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM consumed_message WHERE consumer_group='cg_order'").Scan(&consumed); err != nil {
		t.Fatal(err)
	}
	// e1、e2、e4–e11、e13 共 11 条；失败事件的登记随事务回滚。
	if consumed != 11 {
		t.Fatalf("消费登记 %d 条, want 11", consumed)
	}
}
