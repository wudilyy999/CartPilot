package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment/paymentservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

func TestFenceTradeCloseOverRPC(t *testing.T) {
	f := newFixture(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	svr := paymentservice.NewServer(f.s, rpc.ServerOptions(ln)...)
	ran := make(chan error, 1)
	go func() { ran <- svr.Run() }()
	t.Cleanup(func() {
		if err := errors.Join(svr.Stop(), <-ran); err != nil {
			t.Error(err)
		}
	})
	client := paymentservice.MustNewClient("payment", rpc.ClientOptions(ln.Addr().String(), 3*time.Second)...)
	ctx := context.Background()

	for _, state := range []string{"paid", "paying", "no-payment"} {
		t.Run(state, func(t *testing.T) {
			req := createReq()
			req.TradeNo = "T-" + state
			ref := &payment.ByNoReq{No: req.GetTradeNo()}
			var no string
			if state != "no-payment" {
				created, err := f.s.CreatePayment(ctx, req)
				if err != nil {
					t.Fatal(err)
				}
				no = created.GetPaymentNo()
			}
			if state == "paid" {
				notify := &payment.NotifyReq{PaymentNo: no, AmountCents: req.GetAmountCents(), ChannelTxnNo: "txn-paid", TimestampMs: time.Now().UnixMilli()}
				notify.Signature = f.sign(no, notify.AmountCents, notify.ChannelTxnNo, notify.TimestampMs)
				if res, err := f.s.Notify(ctx, notify); err != nil || !res.GetAccepted() {
					t.Fatalf("notify = %+v, %v", res, err)
				}
			}
			for range 2 {
				res, err := client.FenceTradeClose(ctx, ref)
				if err != nil {
					t.Fatal(err)
				}
				if state == "paid" {
					got := res.GetPaidPayment()
					if got == nil || got.GetPaymentNo() != no || got.GetAmountCents() != req.GetAmountCents() {
						t.Fatalf("关单应返回已成功支付: %+v", got)
					}
				} else if res.GetPaidPayment() != nil {
					t.Fatalf("未支付不应返回成功的支付单: %+v", res)
				}
			}
			if state == "paid" {
				if _, err := f.s.CreatePayment(ctx, req); !errs.Is(err, errs.Business("TRADE_ALREADY_PAID", "")) {
					t.Fatalf("已付款交易不能写关单标记: %v", err)
				}
				assertStatus(t, f, no, "succeeded")
				return
			}
			if _, err := f.s.CreatePayment(ctx, req); !errs.Is(err, errs.Business("TRADE_CLOSED", "")) {
				t.Fatalf("关单后应拒绝创建新支付: %v", err)
			}
			if state == "paying" {
				assertStatus(t, f, no, "closed")
				late := &payment.NotifyReq{PaymentNo: no, AmountCents: req.GetAmountCents(), ChannelTxnNo: "txn-late", TimestampMs: time.Now().UnixMilli()}
				late.Signature = f.sign(no, late.AmountCents, late.ChannelTxnNo, late.TimestampMs)
				if res, err := f.s.Notify(ctx, late); err != nil || !res.GetAccepted() {
					t.Fatalf("late = %+v, %v", res, err)
				}
				assertAnomaly(t, f, no, "late_credit")
			}
		})
	}
	assertPaymentEvents(t, f, 1)
}

func TestFenceTradeCloseConcurrentCreateAndNotify(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	paid := 0
	for _, op := range []string{"create", "notify"} {
		t.Run(op, func(t *testing.T) {
			for i := range 20 {
				req := createReq()
				req.TradeNo = fmt.Sprintf("T-%s-%d", op, i)
				ref := &payment.ByNoReq{No: req.GetTradeNo()}
				var no string
				if op == "notify" {
					p, err := f.s.CreatePayment(ctx, req)
					if err != nil {
						t.Fatal(err)
					}
					no = p.GetPaymentNo()
				}
				start, done := make(chan struct{}), make(chan error, 1)
				go func() {
					<-start
					if op == "create" {
						p, err := f.s.CreatePayment(ctx, req)
						if err == nil {
							no = p.GetPaymentNo()
						}
						done <- err
						return
					}
					notify := &payment.NotifyReq{PaymentNo: no, AmountCents: req.GetAmountCents(), ChannelTxnNo: req.GetTradeNo(), TimestampMs: time.Now().UnixMilli()}
					notify.Signature = f.sign(no, notify.AmountCents, notify.ChannelTxnNo, notify.TimestampMs)
					res, err := f.s.Notify(ctx, notify)
					if err == nil && !res.GetAccepted() {
						err = fmt.Errorf("回调未接受: %+v", res)
					}
					done <- err
				}()
				close(start)
				fence, fenceErr := f.s.FenceTradeClose(ctx, ref)
				opErr := <-done
				if fenceErr != nil {
					t.Fatal(fenceErr)
				}
				if op == "create" {
					if opErr != nil && !errs.Is(opErr, errs.Business("TRADE_CLOSED", "")) {
						t.Fatal(opErr)
					}
					if fence.GetPaidPayment() != nil {
						t.Fatalf("未回调的支付被当成成功: %+v", fence)
					}
					if opErr == nil {
						assertStatus(t, f, no, "closed")
					}
				} else {
					if opErr != nil {
						t.Fatal(opErr)
					}
					if winner := fence.GetPaidPayment(); winner != nil {
						if winner.GetPaymentNo() != no {
							t.Fatalf("关单返回了别的支付单: %+v", winner)
						}
						assertStatus(t, f, no, "succeeded")
						paid++
					} else {
						assertStatus(t, f, no, "closed")
						assertAnomaly(t, f, no, "late_credit")
					}
				}
			}
		})
	}
	assertPaymentEvents(t, f, paid)
	t.Logf("40 轮竞争：20 轮创建/关单，20 轮回调/关单（回调先提交 %d 轮）", paid)
}

func assertPaymentEvents(t *testing.T, f *fixture, want int) {
	t.Helper()
	var n int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE JSON_EXTRACT(payload, '$.event_type')='payment.succeeded'`).Scan(&n); err != nil || n != want {
		t.Fatalf("payment.succeeded 数量 = %d, want %d, err=%v", n, want, err)
	}
}
