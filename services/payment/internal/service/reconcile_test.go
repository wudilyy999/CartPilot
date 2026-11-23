package service

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
)

func TestMockReconcileAndSignedRecovery(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	day := mockchannel.Today(time.Now()).AddDate(0, 0, -2)
	at := day.UnixMilli()
	create := func(trade string) string {
		req := createReq()
		req.TradeNo = trade
		p, err := f.s.CreatePayment(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return p.PaymentNo
	}
	active, late, mismatch, short, polled := create("T-active"), create("T-late"), create("T-mismatch"), create("T-short"), create("T-poll")
	for _, trade := range []string{"T-late", "T-mismatch"} {
		if _, err := f.s.FenceTradeClose(ctx, &payment.ByNoReq{No: trade}); err != nil {
			t.Fatal(err)
		}
	}
	byRead, byFence := create("T-read"), create("T-fence")
	if _, err := f.s.db.Exec(`UPDATE payment SET created_at=UTC_TIMESTAMP(3)-INTERVAL 11 SECOND WHERE payment_no=?`, byRead); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(`UPDATE payment SET status='succeeded', channel_txn_no='legacy-short', paid_at=? WHERE payment_no=?`,
		time.UnixMilli(at), short); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(`UPDATE payment SET created_at=UTC_TIMESTAMP(3)-INTERVAL 2 MINUTE WHERE payment_no=?`, polled); err != nil {
		t.Fatal(err)
	}
	key := []byte(strings.Repeat("x", 32))
	var tampered atomic.Bool
	tampered.Store(true)
	reversalKey := []byte(strings.Repeat("r", 32))
	var attempts atomic.Int32
	var reversed atomic.Bool
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wantKey := key
		if r.Method == http.MethodPost {
			wantKey = reversalKey
		}
		if !mockchannel.Authorized(r, wantKey) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body []byte
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/"+late):
			var input mockchannel.Fact
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.PaymentNo != late || input.AmountCents != 100000 || input.PaidAtMS != at {
				t.Errorf("冲正必须核对原始金额、单号和时间: %+v, %v", input, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			reversed.Store(true)
			if attempts.Add(1) == 1 {
				// 冲正已提交但响应丢失，平台要在新进程中重试确认。
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			input.Reversed = true
			body, _ = json.Marshal(input)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/internal/paymock/charges/"):
			no := strings.TrimPrefix(r.URL.Path, "/internal/paymock/charges/")
			switch no {
			case polled, byRead, byFence:
				body, _ = json.Marshal(mockchannel.Fact{PaymentNo: no, Transaction: "mock-" + no, AmountCents: 100000, PaidAtMS: time.Now().UnixMilli()})
			default:
				t.Errorf("意外的查单 %s", no)
				w.WriteHeader(http.StatusNotFound)
				return
			}
		case r.URL.Path == "/internal/paymock/bills/"+day.Format(time.DateOnly):
			body = fmt.Appendf(nil, "%s\n%s,mock-%s,100000,%d,false\n%s,mock-%s,100000,%d,%t\n%s,mock-%s,1,%d,false\nP-missing,mock-P-missing,10,%d,false\n",
				mockchannel.BillHeader, active, active, at, late, late, at, reversed.Load(), mismatch, mismatch, at, at)
		default:
			t.Errorf("意外通道请求 %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		signature := ed25519.Sign(f.prv, mockchannel.ReplyMessage(r.URL.Path, r.Header.Get(mockchannel.NonceHeader), body))
		w.Header().Set(mockchannel.SignatureHeader, hex.EncodeToString(signature))
		if tampered.Load() {
			body = append(body, ' ')
		}
		if _, err := w.Write(body); err != nil {
			t.Error(err)
		}
	}))
	defer mock.Close()
	if _, err := f.s.ConfigureMockChannel(mock.URL, key, key); err == nil {
		t.Fatal("相同的读取和冲正密钥必须拒绝")
	}
	if _, err := f.s.ConfigureMockChannel(mock.URL, key, reversalKey); err != nil {
		t.Fatal(err)
	}
	date := day.Format(time.DateOnly)
	if _, err := f.s.db.Exec(`UPDATE mock_reconcile_cursor SET next_day=? WHERE id=1`, date); err != nil {
		t.Fatal(err)
	}
	if got, _, err := f.s.ReconcileNextMockDay(ctx, day.AddDate(0, 0, 1).Add(2*time.Hour)); err != nil || got != "" {
		t.Fatalf("出账前不推进游标: %q, %v", got, err)
	}
	if _, _, err := f.s.ReconcileNextMockDay(ctx, time.Now()); err == nil {
		t.Fatal("账单篡改必须拒绝并保留日期")
	}
	assertStatus(t, f, active, "paying")
	tampered.Store(false)
	got, report, err := f.s.ReconcileNextMockDay(ctx, time.Now())
	if err != nil || got != date || len(report) != 5 || report["recovered"] != 1 || report["late_credit_pending"] != 1 ||
		report["amount_mismatch"] != 1 || report["platform_only"] != 1 || report["payment_missing"] != 1 {
		t.Fatalf("跨日补账 %q %v, %v", got, report, err)
	}
	var next string
	if err := f.s.db.QueryRow(`SELECT DATE_FORMAT(next_day, '%Y-%m-%d') FROM mock_reconcile_cursor WHERE id=1`).Scan(&next); err != nil ||
		next != day.AddDate(0, 0, 1).Format(time.DateOnly) {
		t.Fatalf("对账成功应持久化下一日: %q, %v", next, err)
	}
	if err := f.s.RetryMockReversals(ctx); err == nil || attempts.Load() != 1 {
		t.Fatalf("首次冲正响应失败，需保留任务: %d, %v", attempts.Load(), err)
	}
	if err := f.s.RetryMockReversals(ctx); err != nil || attempts.Load() != 1 {
		t.Fatalf("退避期间不应立即重试: %d, %v", attempts.Load(), err)
	}
	if _, err := f.s.db.Exec(`UPDATE mock_reversal SET next_attempt_at=UTC_TIMESTAMP(3)-INTERVAL 1 DAY WHERE payment_no=?`, late); err != nil {
		t.Fatal(err)
	}
	restored := New(f.s.db, f.s.ids, f.pub, f.s.payURL)
	if _, err := restored.ConfigureMockChannel(mock.URL, key, reversalKey); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := restored.RetryMockReversals(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if attempts.Load() != 2 {
		t.Fatalf("只允许一次失败后的幂等重试，实际 %d", attempts.Load())
	}
	report, err = restored.ReconcileMockDay(ctx, day)
	if err != nil || len(report) != 5 || report["matched"] != 1 || report["late_credit_reversed"] != 1 ||
		report["amount_mismatch"] != 1 || report["platform_only"] != 1 || report["payment_missing"] != 1 {
		t.Fatalf("手动重复对账 %v, %v", report, err)
	}

	assertOutboxEvent(t, f, "payment.succeeded")
	assertStatus(t, f, late, "closed")
	assertStatus(t, f, mismatch, "closed")
	p, err := f.s.GetPayment(ctx, &payment.ByNoReq{No: active})
	if err != nil || p.GetPaidAtMs() != at {
		t.Fatalf("补单须保留通道发生时间 %v, %v", p, err)
	}
	var anomalies int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM payment_anomaly`).Scan(&anomalies); err != nil || anomalies != 4 {
		t.Fatalf("同差异重复对账应只记一次: %d, %v", anomalies, err)
	}
	if err := f.s.PollMockCharges(ctx); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, f, polled, "succeeded")
	read, err := f.s.GetActiveByTrade(ctx, &payment.ByNoReq{No: "T-read"})
	if err != nil || read.GetStatus() != "succeeded" || read.GetPaymentNo() != byRead {
		t.Fatalf("支付状态查询未补单: %+v，%v", read, err)
	}
	fenced, err := f.s.FenceTradeClose(ctx, &payment.ByNoReq{No: "T-fence"})
	if err != nil || fenced.GetPaidPayment().GetPaymentNo() != byFence {
		t.Fatalf("关单裁决未识别已扣款的通道流水: %+v，%v", fenced, err)
	}
}

func TestPaymentPayloadAndRefundOverflow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	no := paidTrade(t, f)
	changed := createReq()
	changed.BuyerId++
	if _, err := f.s.CreatePayment(ctx, changed); !errs.Is(err, errs.Business("PAYLOAD_MISMATCH", "")) {
		t.Fatal(err)
	}
	at := time.Now().UnixMilli()
	req := &payment.NotifyReq{PaymentNo: no, AmountCents: 1, ChannelTxnNo: "txn-refund", TimestampMs: at}
	req.Signature = f.sign(no, 1, req.ChannelTxnNo, at)
	for range 2 {
		if res, err := f.s.Notify(ctx, req); err != nil || !res.GetAccepted() {
			t.Fatalf("成功后同流水号异额仍需登记: %v, %v", res, err)
		}
	}
	assertAnomaly(t, f, no, "amount_mismatch")
	for _, refund := range []*payment.RefundReq{
		{TradeNo: trade, RefundNo: "RF-paid", AftersaleNo: "A1", AmountCents: 1},
		{TradeNo: trade, RefundNo: "RF-overflow", AftersaleNo: "A2", AmountCents: math.MaxInt64},
	} {
		if _, err := f.s.Refund(ctx, refund); refund.AmountCents == 1 && err != nil || refund.AmountCents > 1 && !errs.Is(err, errs.Business("REFUND_EXCEEDED", "")) {
			t.Fatalf("退款 %s: %v", refund.RefundNo, err)
		}
	}
}

func TestClosedChargeNotifyPersistsOneReversal(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, err := f.s.CreatePayment(ctx, createReq())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.FenceTradeClose(ctx, &payment.ByNoReq{No: trade}); err != nil {
		t.Fatal(err)
	}
	now, paidAt := time.Now().UnixMilli(), time.Now().Add(-25*time.Hour).UnixMilli()
	req := &payment.NotifyReq{PaymentNo: p.PaymentNo, ChannelTxnNo: "mock-" + p.PaymentNo, TimestampMs: now, PaidAtMs: &paidAt}
	for _, amount := range []int64{1, 100000, 100000} {
		req.AmountCents = amount
		req.Signature = hex.EncodeToString(ed25519.Sign(f.prv, mockchannel.NotifyMessage(req)))
		if result, err := f.s.Notify(ctx, req); err != nil || !result.GetAccepted() {
			t.Fatalf("登记回调: %v, %v", result, err)
		}
	}
	assertStatus(t, f, p.PaymentNo, "closed")
	assertAnomaly(t, f, p.PaymentNo, "late_credit")
	assertAnomaly(t, f, p.PaymentNo, "amount_mismatch")
	var count int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM mock_reversal WHERE payment_no=? AND amount_cents=100000 AND paid_at_ms=? AND reversed_at IS NULL`, p.PaymentNo, paidAt).Scan(&count); err != nil || count != 1 {
		t.Fatalf("有效回调仅登记一笔原始流水: %d, %v", count, err)
	}
	assertPaymentEvents(t, f, 0)
}
