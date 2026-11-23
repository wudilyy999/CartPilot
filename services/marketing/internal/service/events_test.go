package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

type orderStateStub struct {
	state string
	err   error
}

func (o orderStateStub) TradeState(context.Context, string) (string, error) { return o.state, o.err }

func TestCouponReclaimRequiresTerminalOrder(t *testing.T) {
	for _, state := range []string{"pending_payment", "paid", "closed", "unknown", "error", "missing"} {
		t.Run(state, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			tpl := f.template(t, 2, 1)
			if _, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "reclaim", TemplateIds: []int64{tpl}}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.db.ExecContext(ctx, `UPDATE user_coupon SET lock_expires_at=UTC_TIMESTAMP(3)-INTERVAL 1 MINUTE WHERE lock_trade_no='reclaim'`); err != nil {
				t.Fatal(err)
			}
			if state != "missing" {
				f.s.Orders = orderStateStub{state: state}
			}
			if state == "error" {
				f.s.Orders = orderStateStub{err: errors.New("order unavailable")}
			}
			n, err := f.s.ReclaimExpiredLocks(ctx)
			want := "locked"
			switch state {
			case "paid":
				want = "used"
			case "closed":
				want = "unused"
			case "unknown", "error", "missing":
				if err == nil {
					t.Fatal("未确认订单应返回错误")
				}
			}
			if state == "paid" || state == "closed" {
				if err != nil || n != 1 {
					t.Fatalf("reclaim=%d %v", n, err)
				}
			}
			assertStatusCount(t, f, 7, want, 1)
		})
	}
}

func event(t *testing.T, id, typ string, data orderEvent) mq.Envelope {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return mq.Envelope{EventID: id, EventType: typ, SchemaVersion: 1, Data: raw, Producer: "order"}
}

func TestCouponEventsAreTransactionalAndIdempotent(t *testing.T) {
	for _, typ := range []string{"order.paid", "order.closed"} {
		t.Run(typ, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			tpl := f.template(t, 2, 1)
			if _, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "event-trade", TemplateIds: []int64{tpl}}); err != nil {
				t.Fatal(err)
			}
			for i := range 3 {
				if err := f.s.HandleEvent(ctx, event(t, fmt.Sprint(i), typ, orderEvent{TradeNo: "event-trade"})); err != nil {
					t.Fatal(err)
				}
			}
			want := "unused"
			if typ == "order.paid" {
				want = "used"
			}
			assertStatusCount(t, f, 7, want, 1)
			if err := f.s.HandleEvent(ctx, event(t, "0", typ, orderEvent{TradeNo: "event-trade"})); err != nil {
				t.Fatal(err)
			}
			other := "order.paid"
			if typ == "order.paid" {
				other = "order.closed"
			}
			if err := f.s.HandleEvent(ctx, event(t, "conflict", other, orderEvent{TradeNo: "event-trade"})); err == nil {
				t.Fatal("矛盾终态应冲突")
			}
			var count int
			if err := f.s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM consumed_message WHERE message_key='conflict'`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 0 {
				t.Fatal("失败事件不能提交去重标记")
			}
		})
	}
}

func TestEventFailuresAreClassifiedForDeadLetter(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.s.HandleEvent(ctx, event(t, "paid", "order.paid", orderEvent{TradeNo: "classified"})); err != nil {
		t.Fatal(err)
	}
	bad := event(t, "broken", "order.paid", orderEvent{})
	bad.Data = []byte("{")
	for name, e := range map[string]mq.Envelope{
		"payload":  bad,
		"trade":    event(t, "empty", "order.paid", orderEvent{}),
		"type":     event(t, "unknown", "order.shipped", orderEvent{TradeNo: "classified"}),
		"conflict": event(t, "closed", "order.closed", orderEvent{TradeNo: "classified"}),
	} {
		if err := f.s.HandleEvent(ctx, e); !errors.Is(err, mq.ErrPermanent) {
			t.Fatalf("%s 应转入死信: %v", name, err)
		}
	}
	f.s.Flash = nil
	if err := f.s.HandleEvent(ctx, event(t, "degraded", "flashsale.failed", orderEvent{ReservationID: strings.Repeat("a", 64)})); err == nil || errors.Is(err, mq.ErrPermanent) {
		t.Fatalf("秒杀未启用应等待重投而不是丢弃: %v", err)
	}
}

// 每个订单 paid/closed 事件都按交易号查秒杀预约，必须走唯一索引 uk_trade，不能全表扫描。
func TestFlashByTradeQueryUsesIndex(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for i := range 50 {
		trade := ""
		if i%2 == 0 {
			trade = fmt.Sprintf("T%027d", i)
		}
		if _, err := f.s.db.ExecContext(ctx, `INSERT INTO flash_reservation (reservation_id,act_sku_id,user_id,address_id,qty,status,trade_no) VALUES (?,1,?,1,1,'created',?)`, fmt.Sprintf("%064x", i), i+1, trade); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := f.s.db.QueryContext(ctx, "EXPLAIN "+flashByTradeQuery, fmt.Sprintf("T%027d", 10))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		t.Fatal("EXPLAIN 没有输出")
	}
	values := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range values {
		ptrs[i] = &values[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		t.Fatal(err)
	}
	plan := map[string]sql.NullString{}
	for i, c := range cols {
		plan[c] = values[i]
	}
	if !plan["key"].Valid || plan["key"].String != "uk_trade" {
		t.Fatalf("按交易号查预约未走索引: key=%v type=%v rows=%v", plan["key"], plan["type"], plan["rows"])
	}
	// 走索引后语义不变：有交易号的命中，空交易号不会匹配任何预约。
	var rid string
	if err := f.s.db.QueryRowContext(ctx, flashByTradeQuery, fmt.Sprintf("T%027d", 10)).Scan(new(int64), &rid); err != nil || rid != fmt.Sprintf("%064x", 10) {
		t.Fatalf("命中预约 = %s, %v", rid, err)
	}
	if err := f.s.db.QueryRowContext(ctx, flashByTradeQuery, "").Scan(new(int64), &rid); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("空交易号不应命中: %v", err)
	}
}
