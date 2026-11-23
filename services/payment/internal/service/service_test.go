package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	payment "github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
)

const trade = "T2026010100000000000000000001"

type fixture struct {
	s   *Service
	pub ed25519.PublicKey
	prv ed25519.PrivateKey
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testkit.MySQL(t, "../../migrations")
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	pub, prv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{s: New(db, ids, pub, func(no string) string { return "http://pay/" + no }), pub: pub, prv: prv}
}

func (f *fixture) sign(no string, amount int64, txn string, ts int64) string {
	sig := ed25519.Sign(f.prv, mockchannel.NotifyMessage(&payment.NotifyReq{PaymentNo: no, AmountCents: amount, ChannelTxnNo: txn, TimestampMs: ts}))
	return hex.EncodeToString(sig)
}

func createReq() *payment.CreatePaymentReq {
	return &payment.CreatePaymentReq{TradeNo: trade, BuyerId: 7, AmountCents: 100000, Channel: "mockpay_wallet"}
}

func TestCreatePaymentSingleActive(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	first, err := f.s.CreatePayment(ctx, createReq())
	if err != nil || first.GetPaymentNo() == "" || first.GetRedirectUrl() == "" {
		t.Fatalf("first = %+v, %v", first, err)
	}
	// 同 trade 再建，返回原支付中单。
	second, err := f.s.CreatePayment(ctx, createReq())
	if err != nil || second.GetPaymentNo() != first.GetPaymentNo() {
		t.Fatalf("second = %+v, %v", second, err)
	}
	// 不同渠道也一样（换渠道需先关原单）。
	other := createReq()
	other.Channel = "mockpay_card"
	third, err := f.s.CreatePayment(ctx, other)
	if err != nil || third.GetPaymentNo() != first.GetPaymentNo() {
		t.Fatalf("third = %+v, %v", third, err)
	}
	if _, err := f.s.CreatePayment(ctx, &payment.CreatePaymentReq{TradeNo: trade, BuyerId: 7, AmountCents: 1, Channel: "bad"}); err == nil {
		t.Fatal("非法渠道应报错")
	}
}

func TestNotifyVerifyAndIdempotency(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	created, err := f.s.CreatePayment(ctx, createReq())
	if err != nil {
		t.Fatal(err)
	}
	no := created.GetPaymentNo()
	ts := time.Now().UnixMilli()
	// 错误签名被拒。
	bad := &payment.NotifyReq{PaymentNo: no, AmountCents: 100000, ChannelTxnNo: "txn1", TimestampMs: ts, Signature: "00"}
	res, err := f.s.Notify(ctx, bad)
	if err != nil || res.GetAccepted() {
		t.Fatalf("bad sig = %+v, %v", res, err)
	}
	// 合法长度但伪造的签名（另一把私钥）同样被拒。
	_, otherPrv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	forged := &payment.NotifyReq{PaymentNo: no, AmountCents: 100000, ChannelTxnNo: "txn1", TimestampMs: ts}
	forged.Signature = hex.EncodeToString(ed25519.Sign(otherPrv, mockchannel.NotifyMessage(forged)))
	res, err = f.s.Notify(ctx, forged)
	if err != nil || res.GetAccepted() {
		t.Fatalf("forged sig = %+v, %v", res, err)
	}
	// 金额不符：验签通过、记异常、不改状态，但对外确认，避免通道无限重试。
	mismatch := &payment.NotifyReq{PaymentNo: no, AmountCents: 1, ChannelTxnNo: "txn1", TimestampMs: ts}
	mismatch.Signature = f.sign(no, 1, "txn1", ts)
	res, err = f.s.Notify(ctx, mismatch)
	if err != nil || !res.GetAccepted() {
		t.Fatalf("mismatch = %+v, %v", res, err)
	}
	assertStatus(t, f, no, "paying")
	assertAnomaly(t, f, no, "amount_mismatch")
	// 正确回调成功，且重复回调幂等。
	good := &payment.NotifyReq{PaymentNo: no, AmountCents: 100000, ChannelTxnNo: "txn1", TimestampMs: ts}
	good.Signature = f.sign(no, 100000, "txn1", ts)
	for range 2 {
		res, err = f.s.Notify(ctx, good)
		if err != nil || !res.GetAccepted() {
			t.Fatalf("good = %+v, %v", res, err)
		}
	}
	assertStatus(t, f, no, "succeeded")
	// 过期时间戳被拒。
	old := &payment.NotifyReq{PaymentNo: no, AmountCents: 100000, ChannelTxnNo: "txn2", TimestampMs: time.Now().Add(-10 * time.Minute).UnixMilli()}
	old.Signature = f.sign(no, 100000, "txn2", old.TimestampMs)
	res, err = f.s.Notify(ctx, old)
	if err != nil || res.GetAccepted() {
		t.Fatalf("expired = %+v, %v", res, err)
	}
}

func assertStatus(t *testing.T, f *fixture, no, want string) {
	t.Helper()
	p, err := f.s.GetPayment(context.Background(), &payment.ByNoReq{No: no})
	if err != nil {
		t.Fatal(err)
	}
	if p.GetStatus() != want {
		t.Fatalf("status = %s, want %s", p.GetStatus(), want)
	}
}

// 第二个不同 trade 必须能创建支付单：验证 channel_txn_no 空值不互相冲突。
func TestCreatePaymentDifferentTrades(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	first, err := f.s.CreatePayment(ctx, createReq())
	if err != nil {
		t.Fatal(err)
	}
	other := createReq()
	other.TradeNo = "T2026010100000000000000000002"
	second, err := f.s.CreatePayment(ctx, other)
	if err != nil {
		t.Fatalf("第二笔支付单创建失败: %v", err)
	}
	if second.GetPaymentNo() == "" || second.GetPaymentNo() == first.GetPaymentNo() {
		t.Fatalf("second = %+v, first = %+v", second, first)
	}
	// 边界校验。
	zero := createReq()
	zero.AmountCents = 0
	if _, err := f.s.CreatePayment(ctx, zero); err == nil {
		t.Fatal("金额非正应报错")
	}
	noTrade := createReq()
	noTrade.TradeNo = ""
	if _, err := f.s.CreatePayment(ctx, noTrade); err == nil {
		t.Fatal("空交易单号应报错")
	}
}

// 支付成功须同事务产出 payment.succeeded，且关单释放活跃唯一键。
func TestNotifyEmitsEventAndClose(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	created, err := f.s.CreatePayment(ctx, createReq())
	if err != nil {
		t.Fatal(err)
	}
	no := created.GetPaymentNo()
	ts := time.Now().UnixMilli()
	req := &payment.NotifyReq{PaymentNo: no, AmountCents: 100000, ChannelTxnNo: "txn-ok", TimestampMs: ts}
	req.Signature = f.sign(no, 100000, "txn-ok", ts)
	res, err := f.s.Notify(ctx, req)
	if err != nil || !res.GetAccepted() {
		t.Fatalf("notify = %+v, %v", res, err)
	}
	assertOutboxEvent(t, f, "payment.succeeded")
	var paidAt time.Time
	var eventTimeMS int64
	if err := f.s.db.QueryRow(`SELECT p.paid_at, JSON_EXTRACT(o.payload, '$.data.paid_at_ms')
FROM payment p JOIN outbox o ON o.sharding_key=p.trade_no AND o.tag='succeeded' WHERE p.payment_no=?`, no).Scan(&paidAt, &eventTimeMS); err != nil || eventTimeMS != paidAt.UnixMilli() {
		t.Fatalf("事件必须携带同事务的支付确认时间：%v / %d / %v", paidAt, eventTimeMS, err)
	}
	// 成功后再次不同扣款：记异常，仍对外确认。
	req2 := &payment.NotifyReq{PaymentNo: no, AmountCents: 100000, ChannelTxnNo: "txn-double", TimestampMs: ts}
	req2.Signature = f.sign(no, 100000, "txn-double", ts)
	res, err = f.s.Notify(ctx, req2)
	if err != nil || !res.GetAccepted() {
		t.Fatalf("duplicate charge = %+v, %v", res, err)
	}
	assertAnomaly(t, f, no, "duplicate_charge")
	// 交易已有成功支付：不能再发起新的支付单。
	if _, err := f.s.CreatePayment(ctx, createReq()); !errs.Is(err, errs.Business("TRADE_ALREADY_PAID", "")) {
		t.Fatalf("已支付交易再次发起支付应拒绝: %v", err)
	}

	// 新交易关单后，可重新创建支付单。
	closedTrade := createReq()
	closedTrade.TradeNo = "T2026010100000000000000000003"
	cp, err := f.s.CreatePayment(ctx, closedTrade)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ClosePayment(ctx, &payment.ByNoReq{No: cp.GetPaymentNo()}); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, f, cp.GetPaymentNo(), "closed")
	again, err := f.s.CreatePayment(ctx, closedTrade)
	if err != nil {
		t.Fatalf("关单后重建支付单: %v", err)
	}
	if again.GetPaymentNo() == cp.GetPaymentNo() {
		t.Fatal("关单后应生成新支付单")
	}
	// 关单后到账：记 late_credit，状态不变。
	late := &payment.NotifyReq{PaymentNo: cp.GetPaymentNo(), AmountCents: 100000, ChannelTxnNo: "txn-late", TimestampMs: ts}
	late.Signature = f.sign(cp.GetPaymentNo(), 100000, "txn-late", ts)
	res, err = f.s.Notify(ctx, late)
	if err != nil || !res.GetAccepted() {
		t.Fatalf("late = %+v, %v", res, err)
	}
	assertAnomaly(t, f, cp.GetPaymentNo(), "late_credit")
}

func assertAnomaly(t *testing.T, f *fixture, no, kind string) {
	t.Helper()
	var n int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM payment_anomaly WHERE payment_no=? AND kind=?`, no, kind).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatalf("未记录异常 %s", kind)
	}
}

func assertOutboxEvent(t *testing.T, f *fixture, eventType string) {
	t.Helper()
	var n int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE JSON_EXTRACT(payload, '$.event_type')=?`, eventType).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("outbox %s 数量 = %d, want 1", eventType, n)
	}
}

// 订单关单事件关闭支付中的单：之后到达的回调记“关单后到账”，不会产出 payment.succeeded。
func TestOrderClosedClosesPayingPayment(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	created, err := f.s.CreatePayment(ctx, createReq())
	if err != nil {
		t.Fatal(err)
	}
	closed := mq.Envelope{EventType: "order.closed", Data: json.RawMessage(`{"trade_no":"` + trade + `"}`)}
	for range 2 {
		if err := f.s.HandleEvent(ctx, closed); err != nil {
			t.Fatal(err)
		}
	}
	assertStatus(t, f, created.GetPaymentNo(), "closed")
	ts := time.Now().UnixMilli()
	late := &payment.NotifyReq{PaymentNo: created.GetPaymentNo(), AmountCents: 100000, ChannelTxnNo: "txn-after-close", TimestampMs: ts}
	late.Signature = f.sign(created.GetPaymentNo(), 100000, "txn-after-close", ts)
	if res, err := f.s.Notify(ctx, late); err != nil || !res.GetAccepted() {
		t.Fatalf("late = %+v, %v", res, err)
	}
	assertAnomaly(t, f, created.GetPaymentNo(), "late_credit")
	var n int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE JSON_EXTRACT(payload, '$.event_type')='payment.succeeded'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("关单后到账不能产出支付成功事件: %d", n)
	}
	if err := f.s.HandleEvent(ctx, mq.Envelope{EventType: "order.closed", Data: json.RawMessage(`{}`)}); !errors.Is(err, mq.ErrPermanent) {
		t.Fatalf("缺交易号应转死信: %v", err)
	}
}

// 关单与发起支付并发时可能留下支付中单：关单标记已提交，回调按关单后到账处理，不产出支付成功事件。
func TestNotifyAfterTradeClosedMarker(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	created, err := f.s.CreatePayment(ctx, createReq())
	if err != nil {
		t.Fatal(err)
	}
	// 模拟并发窗口：关单事务关闭支付中单时该支付单尚未提交，只留下关单标记。
	if _, err := f.s.db.Exec(`INSERT INTO trade_closed (trade_no, closed_at) VALUES (?, UTC_TIMESTAMP(3))`, trade); err != nil {
		t.Fatal(err)
	}
	no := created.GetPaymentNo()
	ts := time.Now().UnixMilli()
	req := &payment.NotifyReq{PaymentNo: no, AmountCents: 100000, ChannelTxnNo: "txn-race", TimestampMs: ts}
	req.Signature = f.sign(no, 100000, "txn-race", ts)
	if res, err := f.s.Notify(ctx, req); err != nil || !res.GetAccepted() {
		t.Fatalf("notify = %+v, %v", res, err)
	}
	assertStatus(t, f, no, "closed")
	assertAnomaly(t, f, no, "late_credit")
	var n int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE JSON_EXTRACT(payload, '$.event_type')='payment.succeeded'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("关单后到账不能产出支付成功事件: %d", n)
	}
}

// 关单后发起支付返回 422 TRADE_CLOSED。
func TestCreatePaymentAfterTradeClosed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	closed := mq.Envelope{EventType: "order.closed", Data: json.RawMessage(`{"trade_no":"` + trade + `"}`)}
	if err := f.s.HandleEvent(ctx, closed); err != nil {
		t.Fatal(err)
	}
	_, err := f.s.CreatePayment(ctx, createReq())
	if e, ok := errs.As(err); !ok || e.Code != "TRADE_CLOSED" || e.Status != 422 {
		t.Fatalf("关单后发起支付应返回 TRADE_CLOSED: %v", err)
	}
}

// 关单时交易已有成功支付单：记关单后到账（待退款）异常，重复的关单消息不重复记录。
func TestOrderClosedRecordsSucceededPayment(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	created, err := f.s.CreatePayment(ctx, createReq())
	if err != nil {
		t.Fatal(err)
	}
	no := created.GetPaymentNo()
	ts := time.Now().UnixMilli()
	req := &payment.NotifyReq{PaymentNo: no, AmountCents: 100000, ChannelTxnNo: "txn-before-close", TimestampMs: ts}
	req.Signature = f.sign(no, 100000, "txn-before-close", ts)
	if res, err := f.s.Notify(ctx, req); err != nil || !res.GetAccepted() {
		t.Fatalf("notify = %+v, %v", res, err)
	}
	closed := mq.Envelope{EventType: "order.closed", Data: json.RawMessage(`{"trade_no":"` + trade + `"}`)}
	for range 2 {
		if err := f.s.HandleEvent(ctx, closed); err != nil {
			t.Fatal(err)
		}
	}
	assertStatus(t, f, no, "succeeded")
	var anomalies, lateCredit int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM payment_anomaly WHERE payment_no=? AND kind='late_credit'`, no).Scan(&anomalies); err != nil {
		t.Fatal(err)
	}
	if err := f.s.db.QueryRow(`SELECT late_credit FROM payment WHERE payment_no=?`, no).Scan(&lateCredit); err != nil {
		t.Fatal(err)
	}
	if anomalies != 1 || lateCredit != 1 {
		t.Fatalf("待退款异常 = %d, late_credit = %d, want 1/1", anomalies, lateCredit)
	}
}

// paidTrade 建支付单并回调成功，返回支付单号。
func paidTrade(t *testing.T, f *fixture) string {
	t.Helper()
	ctx := context.Background()
	created, err := f.s.CreatePayment(ctx, createReq())
	if err != nil {
		t.Fatal(err)
	}
	no, ts := created.GetPaymentNo(), time.Now().UnixMilli()
	res, err := f.s.Notify(ctx, &payment.NotifyReq{PaymentNo: no, AmountCents: 100000, ChannelTxnNo: "txn-refund", TimestampMs: ts, Signature: f.sign(no, 100000, "txn-refund", ts)})
	if err != nil || !res.GetAccepted() {
		t.Fatalf("notify = %+v, %v", res, err)
	}
	return no
}

// 退款：同号重复返回原结果且只记一笔、只发一条事件；内容不一致与累计超额拒绝；未支付交易拒绝。
func TestRefundIdempotentAndCapped(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.s.Refund(ctx, &payment.RefundReq{TradeNo: trade, RefundNo: "RF1", AmountCents: 1, AftersaleNo: "A1"}); !errs.Is(err, errs.Business("TRADE_NOT_PAID", "")) {
		t.Fatalf("未支付交易退款 = %v", err)
	}
	no := paidTrade(t, f)
	first, err := f.s.Refund(ctx, &payment.RefundReq{TradeNo: trade, RefundNo: "RF1", AmountCents: 60000, AftersaleNo: "A1"})
	if err != nil || first.GetPaymentNo() != no || first.GetStatus() != "succeeded" || first.GetChannelRefundNo() == "" {
		t.Fatalf("首次退款 = %+v, %v", first, err)
	}
	again, err := f.s.Refund(ctx, &payment.RefundReq{TradeNo: trade, RefundNo: "RF1", AmountCents: 60000, AftersaleNo: "A1"})
	if err != nil || again.GetChannelRefundNo() != first.GetChannelRefundNo() || again.GetAmountCents() != 60000 {
		t.Fatalf("重复退款 = %+v, %v", again, err)
	}
	if _, err := f.s.Refund(ctx, &payment.RefundReq{TradeNo: trade, RefundNo: "RF1", AmountCents: 50000, AftersaleNo: "A1"}); !errs.Is(err, errs.Business("PAYLOAD_MISMATCH", "")) {
		t.Fatalf("同号不同金额 = %v", err)
	}
	_, err = f.s.Refund(ctx, &payment.RefundReq{TradeNo: trade, RefundNo: "RF2", AmountCents: 40001, AftersaleNo: "A2"})
	if e, ok := errs.As(err); !ok || e.Code != "REFUND_EXCEEDED" || e.Details["refundable_cents"] != int64(40000) {
		t.Fatalf("累计超额 = %v", err)
	}
	if _, err := f.s.Refund(ctx, &payment.RefundReq{TradeNo: trade, RefundNo: "RF2", AmountCents: 40000, AftersaleNo: "A2"}); err != nil {
		t.Fatalf("恰好退满 = %v", err)
	}
	var rows, events int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM refund`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE tag='refunded' AND JSON_EXTRACT(payload, '$.event_type')='payment.refunded' AND sharding_key=?`, trade).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if rows != 2 || events != 2 {
		t.Fatalf("退款单 %d 条、事件 %d 条，want 2/2", rows, events)
	}
}

// 并发退款：不同退款单号争抢同一笔实付，累计不超过实付；同一退款单号并发只记一笔。
func TestRefundConcurrent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	paidTrade(t, f)
	var wg sync.WaitGroup
	results := make([]error, 8)
	start := make(chan struct{})
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			refundNo := fmt.Sprintf("RF-%d", i)
			if i >= 4 {
				refundNo = "RF-same"
			}
			_, results[i] = f.s.Refund(ctx, &payment.RefundReq{TradeNo: trade, RefundNo: refundNo, AmountCents: 30000, AftersaleNo: "A-" + refundNo})
		}(i)
	}
	close(start)
	wg.Wait()
	for _, err := range results {
		if err != nil && !errs.Is(err, errs.Business("REFUND_EXCEEDED", "")) {
			t.Fatalf("并发退款错误 = %v", err)
		}
	}
	var rows int
	var total int64
	if err := f.s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(amount_cents),0) FROM refund`).Scan(&rows, &total); err != nil {
		t.Fatal(err)
	}
	// 5 个不同单号（4 个独立 + 1 个共享）各 300 元，实付 1000 元只能成功 3 笔。
	if rows != 3 || total != 90000 {
		t.Fatalf("并发退款 rows=%d total=%d", rows, total)
	}
}
