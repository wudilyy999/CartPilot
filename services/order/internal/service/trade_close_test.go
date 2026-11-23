package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

// 只让 payment 知道钱已到账，不向 order 投递 payment.succeeded。
func TestCloseTradeRecoversPaidWithoutEvent(t *testing.T) {
	for _, trigger := range []string{"rpc", "timeout", "scan", "buyer"} {
		t.Run(trigger, func(t *testing.T) {
			ctx := context.Background()
			stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
			s, db, router := newService(t, stock)
			created, err := s.CreateTrade(ctx, createReq(trigger))
			if err != nil {
				t.Fatal(err)
			}
			trade := created.GetTrade()
			no, orderNo, payNo := trade.GetTradeNo(), trade.GetOrderNos()[0], "P-authoritative"
			paidMS := time.Now().Add(-5 * time.Minute).UnixMilli()
			s.fence = func(_ context.Context, req *payment.ByNoReq) (*payment.TradeCloseResult_, error) {
				if req.GetNo() != no {
					t.Fatalf("关单的交易号 = %q, want %q", req.GetNo(), no)
				}
				return &payment.TradeCloseResult_{PaidPayment: &payment.PaymentView{
					PaymentNo: payNo, TradeNo: no, Status: "succeeded", AmountCents: trade.GetPayCents(), PaidAtMs: &paidMS,
				}}, nil
			}
			table := router.ByBuyer(buyer).Table("trade")
			if trigger == "timeout" || trigger == "scan" {
				if _, err := db.Exec("UPDATE "+table+" SET pay_deadline=UTC_TIMESTAMP(3)-INTERVAL 3 MINUTE WHERE trade_no=?", no); err != nil {
					t.Fatal(err)
				}
			}
			switch trigger {
			case "rpc":
				_, err = s.CloseTrade(ctx, &order.TradeRefReq{TradeNo: no})
			case "timeout":
				err = s.HandleEvent(ctx, mq.Envelope{EventType: "order.close_timeout", Data: json.RawMessage(fmt.Sprintf(`{"trade_no":%q}`, no))})
			case "scan":
				n, scanErr := s.CloseOverdue(ctx, 1)
				if n != 0 {
					t.Fatalf("补记付款不能算作关单: %d", n)
				}
				err = scanErr
			case "buyer":
				_, cancelErr := s.CancelByBuyer(ctx, &order.CancelReq{BuyerId: buyer, OrderNo: orderNo})
				if e, ok := errs.As(cancelErr); !ok || e.Status != 409 || e.Details["current_status"] != statusPaid {
					t.Fatalf("买家取消应返回已付款冲突: %v", cancelErr)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			assertStatus(t, s, orderNo, statusPaid)
			var paidBy string
			if err := db.QueryRow("SELECT paid_payment_no FROM "+table+" WHERE trade_no=?", no).Scan(&paidBy); err != nil || paidBy != payNo {
				t.Fatalf("paid_payment_no = %q, %v", paidBy, err)
			}
			if stock.released[no] {
				t.Fatal("不得释放已付款交易的库存")
			}
			assertEvent(t, db, "order.closed", 0)
			if err := s.HandleEvent(ctx, mq.Envelope{EventType: "payment.succeeded", OccurredAt: time.Now().UTC(), Data: json.RawMessage(fmt.Sprintf(
				`{"trade_no":%q,"payment_no":%q,"amount_cents":%d}`, no, payNo, trade.GetPayCents()))}); err != nil {
				t.Fatalf("原支付事件晚到时应幂等: %v", err)
			}
			var recorded time.Time
			if err := db.QueryRow("SELECT paid_at FROM "+router.ByBuyer(buyer).Table("shop_order")+" WHERE order_no=?", orderNo).Scan(&recorded); err != nil || recorded.UnixMilli() != paidMS {
				t.Fatalf("同步查询与晚到消息后必须保留支付确认时间：%v, %v", recorded, err)
			}
			assertEvent(t, db, "order.paid", 1)
		})
	}
}

func TestCloseOverdueRetriesUnconfirmedFence(t *testing.T) {
	ctx := context.Background()
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, db, router := newService(t, stock)
	old, err := s.CreateTrade(ctx, createReq("old"))
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.CreateTrade(ctx, createReq("next"))
	if err != nil {
		t.Fatal(err)
	}
	oldNo, oldOrder := old.GetTrade().GetTradeNo(), old.GetTrade().GetOrderNos()[0]
	nextNo := next.GetTrade().GetTradeNo()
	table := router.ByBuyer(buyer).Table("trade")
	if _, err := db.Exec("UPDATE "+table+" SET pay_deadline=CASE WHEN trade_no=? THEN UTC_TIMESTAMP(3)-INTERVAL 4 MINUTE ELSE UTC_TIMESTAMP(3)-INTERVAL 3 MINUTE END WHERE trade_no IN (?,?)", oldNo, oldNo, nextNo); err != nil {
		t.Fatal(err)
	}
	unavailable := true
	s.fence = func(_ context.Context, req *payment.ByNoReq) (*payment.TradeCloseResult_, error) {
		if req.GetNo() == oldNo && unavailable {
			return nil, context.DeadlineExceeded
		}
		return &payment.TradeCloseResult_{}, nil
	}

	if _, err := s.CancelByBuyer(ctx, &order.CancelReq{BuyerId: buyer, OrderNo: oldOrder}); !errs.Is(err, errs.OutcomeUnknown) {
		t.Fatalf("payment 不可用时，取消不能成功: %v", err)
	}
	assertEvent(t, db, "order.closed", 0)
	if n, err := s.CloseOverdue(ctx, 1); n != 1 || !errs.Is(err, errs.OutcomeUnknown) {
		t.Fatalf("旧单失败不能挡住下一页: n=%d, err=%v", n, err)
	}
	assertStatus(t, s, oldOrder, statusPending)
	assertStatus(t, s, next.GetTrade().GetOrderNos()[0], statusClosed)
	if stock.released[oldNo] || !stock.released[nextNo] {
		t.Fatalf("库存释放状态不正确: %v", stock.released)
	}

	unavailable = false
	if n, err := s.CloseOverdue(ctx, 1); n != 1 || err != nil {
		t.Fatalf("payment 恢复后重试应关掉旧单: n=%d, err=%v", n, err)
	}
	assertStatus(t, s, oldOrder, statusClosed)
	if !stock.released[oldNo] {
		t.Fatal("重试成功后应释放库存")
	}
	assertEvent(t, db, "order.closed", 2)
}
