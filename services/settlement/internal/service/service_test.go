package service

import (
	"context"
	"database/sql"
	"strconv"
	"testing"

	settlement "github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/google/uuid"
)

type fixture struct {
	s  *Service
	db interface {
		ExecContext(context.Context, string, ...any) (interface{ RowsAffected() (int64, error) }, error)
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testkit.MySQL(t, "../../migrations")
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{s: New(db, ids)}
}

func balance(t *testing.T, f *fixture, ownerType string, ownerID int64, typ string) int64 {
	t.Helper()
	a, err := f.s.GetAccount(context.Background(), &settlement.GetAccountReq{OwnerType: ownerType, OwnerId: ownerID, Type: typ})
	if err != nil {
		return 0
	}
	return a.GetBalanceCents()
}

func TestRecordPaymentAndIdempotency(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// payment.succeeded：通道清算 → 平台收款清算。
	resp, err := f.s.RecordPaymentReceived(ctx, &settlement.PaidReq{BizNo: "pay1", AmountCents: 10000})
	if err != nil || !resp.GetApplied() {
		t.Fatalf("received = %+v, %v", resp, err)
	}
	resp2, err := f.s.RecordPaymentReceived(ctx, &settlement.PaidReq{BizNo: "pay1", AmountCents: 10000})
	if err != nil || resp2.GetApplied() {
		t.Fatalf("duplicate = %+v, %v", resp2, err)
	}
	if got := balance(t, f, ownerPlatform, 0, accPaidClearing); got != 10000 {
		t.Fatalf("收款清算 = %d, want 10000", got)
	}
	// 同一 biz_no 金额不同 → 载荷冲突。
	_, err = f.s.RecordPaymentReceived(ctx, &settlement.PaidReq{BizNo: "pay1", AmountCents: 9999})
	e, ok := errs.As(err)
	if !ok || e.Code != "PAYLOAD_MISMATCH" {
		t.Fatalf("payload mismatch = %v", err)
	}
	// 通用入口不得 debit 通道往来账户造钱。
	_, err = f.s.PostEntries(ctx, &settlement.PostEntriesReq{BizType: "evil", BizNo: "e1", Entries: []*settlement.EntryInput{
		{DebitOwnerType: ownerPlatform, DebitOwnerId: 0, DebitType: accChannelClearing,
			CreditOwnerType: ownerMerchant, CreditOwnerId: 1, CreditType: accMerchantAvail, AmountCents: 100},
	}})
	if err == nil {
		t.Fatal("通用入口 debit 通道往来应被拒绝")
	}
}

func TestPostEntriesRejectsWithdrawalAccountsAndTypes(t *testing.T) {
	in := &settlement.EntryInput{DebitOwnerType: ownerPlatform, DebitType: accPaidClearing,
		CreditOwnerType: ownerMerchant, CreditOwnerId: 5, CreditType: accMerchantPending, AmountCents: 100}
	req := &settlement.PostEntriesReq{BizNo: "target-payout", Entries: []*settlement.EntryInput{in}}
	s := &Service{}
	for _, typ := range []string{"withdrawal", "withdrawal_reject", "payout", "payout_return", "settlement", cycleJournalType, "order_completed", "aftersale_freeze", "aftersale_refund"} {
		req.BizType = typ
		if _, err := s.PostEntries(t.Context(), req); !errs.Is(err, errs.PermissionDenied) {
			t.Fatalf("提现专用业务类型应拒绝通用记账：%s / %v", typ, err)
		}
	}
	req.BizType = "manual"
	in.CreditOwnerType, in.CreditOwnerId, in.CreditType = ownerPlatform, 0, accPayoutClearing
	if _, err := s.PostEntries(t.Context(), req); !errs.Is(err, errs.PermissionDenied) {
		t.Fatalf("打款清算不得由通用入口资金变动：%v", err)
	}
	in.CreditOwnerType, in.CreditOwnerId, in.CreditType = ownerMerchant, 5, accMerchantFrozen
	if _, err := s.PostEntries(t.Context(), req); !errs.Is(err, errs.PermissionDenied) {
		t.Fatalf("提现冻结资金不得由通用入口变动：%v", err)
	}
	req.BizType = "payment_received"
	in.CreditOwnerType, in.CreditOwnerId, in.CreditType = ownerPlatform, 0, accPlatformComm
	if _, err := s.PostEntries(t.Context(), req); !errs.Is(err, errs.PermissionDenied) {
		t.Fatalf("通用记账不得占用支付到账的原业务号：%v", err)
	}
}

// 提现和退款回归从既有可提现资金开始，构造升级前的合法流水，不启用旧 RPC。
func seedLegacyRelease(ctx context.Context, s *Service, req settlement.MoveToAvailableReq) (*settlement.PostEntriesResp, error) {
	return s.post(ctx, "settlement", req.BizNo, []entry{{
		debit:  accountRef{ownerMerchant, req.ShopId, accMerchantPending},
		credit: accountRef{ownerMerchant, req.ShopId, accMerchantAvail},
		amount: req.AmountCents,
	}})
}

func TestInsufficientBalance(t *testing.T) {
	f := newFixture(t)
	// 空账户尝试扣款应失败，且不产生分录。
	_, err := f.s.PostEntries(context.Background(), &settlement.PostEntriesReq{BizType: "x", BizNo: "x1", Entries: []*settlement.EntryInput{
		{
			DebitOwnerType: ownerPlatform, DebitOwnerId: 0, DebitType: accPaidClearing,
			CreditOwnerType: ownerPlatform, CreditOwnerId: 0, CreditType: accPlatformComm, AmountCents: 100,
		},
	}})
	e, ok := errs.As(err)
	if !ok || e.Code != "INSUFFICIENT_BALANCE" {
		t.Fatalf("err = %v", err)
	}
	//  biz 未落地，重试同样失败（没有半条分录）。
	_, err = f.s.PostEntries(context.Background(), &settlement.PostEntriesReq{BizType: "x", BizNo: "x1", Entries: []*settlement.EntryInput{
		{
			DebitOwnerType: ownerPlatform, DebitOwnerId: 0, DebitType: accPaidClearing,
			CreditOwnerType: ownerPlatform, CreditOwnerId: 0, CreditType: accPlatformComm, AmountCents: 100,
		},
	}})
	e, ok = errs.As(err)
	if !ok || e.Code != "INSUFFICIENT_BALANCE" {
		t.Fatalf("retry err = %v", err)
	}
}

func TestSettleOrderAndWithdraw(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// 通道入账 10000 到收款清算；平台补贴账户不预充。
	f.s.RecordPaymentReceived(ctx, &settlement.PaidReq{BizNo: "pay-order", AmountCents: 10000})
	// 订单完成：实付 10000，佣金 1000，平台补贴 2000 → 商家待结算 = 9000+2000 = 11000，平台补贴记 −2000（平台承担的券成本）。
	resp, err := f.s.SettleOrder(ctx, &settlement.SettleOrderReq{
		OrderNo: "O1", ShopId: 5, PayCents: 10000, PlatformSubsidyCents: 2000, CommissionCents: 1000,
	})
	if err != nil || !resp.GetApplied() {
		t.Fatalf("settle = %+v, %v", resp, err)
	}
	if got := balance(t, f, ownerMerchant, 5, accMerchantPending); got != 11000 {
		t.Fatalf("商家待结算 = %d, want 11000", got)
	}
	if got := balance(t, f, ownerPlatform, 0, accPlatformComm); got != 1000 {
		t.Fatalf("平台佣金账户 = %d, want 1000", got)
	}
	if got := balance(t, f, ownerPlatform, 0, accPlatformSubsidy); got != -2000 {
		t.Fatalf("平台补贴 = %d, want -2000", got)
	}
	// 重复结算幂等。
	resp, _ = f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O1", ShopId: 5, PayCents: 10000, PlatformSubsidyCents: 2000, CommissionCents: 1000})
	if resp.GetApplied() {
		t.Fatal("重复结算不应再次入账")
	}
	// 待结算 → 可提现 11000。
	seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: 5, BizNo: "batch1", AmountCents: 11000})
	if got := balance(t, f, ownerMerchant, 5, accMerchantPending); got != 0 {
		t.Fatalf("待结算余额 = %d, want 0", got)
	}
	// 提现 5000：可提现 → 冻结。
	applyWithdrawalShopEvent(t, f, 5, 1, "merchant.approved")
	resp, err = f.s.Withdraw(ctx, &settlement.WithdrawReq{BizNo: "w1", ShopId: 5, AmountCents: 5000})
	if err != nil || !resp.GetApplied() {
		t.Fatalf("withdraw = %+v, %v", resp, err)
	}
	if got := balance(t, f, ownerMerchant, 5, accMerchantFrozen); got != 5000 {
		t.Fatalf("冻结 = %d, want 5000", got)
	}
	// 重复提现幂等。
	resp, err = f.s.Withdraw(ctx, &settlement.WithdrawReq{BizNo: "w1", ShopId: 5, AmountCents: 5000})
	if err != nil || resp.GetApplied() {
		t.Fatalf("重复提现不应再次冻结：%v，%v", resp, err)
	}
}

// 审阅反例：100 元商品用 98 元平台券，实付 2 元、平台补贴 98 元，佣金按 100 元的 5% 为 5 元，大于实付。
// 佣金先从收款清算付 2 元，不足的 3 元由平台补贴转入，补贴剩余 95 元进商家待结算 = 2 + 98 − 5；平台补贴不预充，记 −98 元。
func TestSettleOrderCommissionAbovePay(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.s.RecordPaymentReceived(ctx, &settlement.PaidReq{BizNo: "pay-small", AmountCents: 200}); err != nil {
		t.Fatal(err)
	}
	// 佣金超过实付 + 补贴：拒绝。
	if _, err := f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O-big", ShopId: 5, PayCents: 200, PlatformSubsidyCents: 9800, CommissionCents: 10001}); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("佣金过大 = %v", err)
	}
	req := &settlement.SettleOrderReq{OrderNo: "O-small", ShopId: 5, PayCents: 200, PlatformSubsidyCents: 9800, CommissionCents: 500}
	resp, err := f.s.SettleOrder(ctx, req)
	if err != nil || !resp.GetApplied() {
		t.Fatalf("settle = %+v, %v", resp, err)
	}
	for _, c := range []struct {
		owner string
		id    int64
		typ   string
		want  int64
	}{
		{ownerMerchant, 5, accMerchantPending, 9500},
		{ownerPlatform, 0, accPlatformComm, 500},
		{ownerPlatform, 0, accPaidClearing, 0},
		{ownerPlatform, 0, accPlatformSubsidy, -9800},
	} {
		if got := balance(t, f, c.owner, c.id, c.typ); got != c.want {
			t.Fatalf("%s/%s = %d, want %d", c.owner, c.typ, got, c.want)
		}
	}
	// 分录：清算→佣金 200、补贴→佣金 300、补贴→商家 9500，借贷各自平衡。
	var entries, amount int64
	if err := f.s.db.QueryRowContext(ctx, `SELECT COUNT(*), SUM(amount_cents) FROM journal_entry WHERE biz_type='order_completed' AND biz_no='O-small'`).Scan(&entries, &amount); err != nil {
		t.Fatal(err)
	}
	if entries != 3 || amount != 10000 {
		t.Fatalf("分录 = %d 条 %d 分", entries, amount)
	}
	// 同内容重复幂等；同单号不同佣金为载荷冲突。
	if resp, err := f.s.SettleOrder(ctx, req); err != nil || resp.GetApplied() {
		t.Fatalf("重复 = %+v, %v", resp, err)
	}
	req.CommissionCents = 400
	if _, err := f.s.SettleOrder(ctx, req); !errs.Is(err, errs.Business("PAYLOAD_MISMATCH", "")) {
		t.Fatalf("载荷冲突 = %v", err)
	}
	if got := balance(t, f, ownerMerchant, 5, accMerchantPending); got != 9500 {
		t.Fatalf("重复后商家待结算 = %d", got)
	}
}

func TestInvalidParams(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.PostEntries(context.Background(), &settlement.PostEntriesReq{}); err == nil {
		t.Fatal("空记账参数应报错")
	}
	if _, err := f.s.GetOrCreateAccount(context.Background(), &settlement.GetAccountReq{OwnerType: "bad", Type: accPaidClearing}); err == nil {
		t.Fatal("非法账户应报错")
	}
}

func TestWithdrawalApprovalKeepsFundsFrozen(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.s.RecordPaymentReceived(ctx, &settlement.PaidReq{BizNo: "pay-w", AmountCents: 5000})
	f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "Ow", ShopId: 5, PayCents: 5000})
	seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: 5, BizNo: "bw", AmountCents: 5000})
	applyWithdrawalShopEvent(t, f, 5, 1, "merchant.approved")
	if _, err := f.s.Withdraw(ctx, &settlement.WithdrawReq{BizNo: "ww", ShopId: 5, AmountCents: 5000}); err != nil {
		t.Fatal(err)
	}
	// 找到 withdrawal id。
	var wid int64
	if err := f.s.db.QueryRow(`SELECT id FROM withdrawal WHERE shop_id=5`).Scan(&wid); err != nil {
		t.Fatal(err)
	}
	req := &settlement.WithdrawalDecisionReq{Id: wid, ShopId: 5, Decision: "approve", ReviewRequestId: uuid.NewString(), ReviewerId: 7}
	if _, err := f.s.DecideWithdrawal(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := balance(t, f, ownerMerchant, 5, accMerchantFrozen); got != 5000 {
		t.Fatalf("冻结余额 = %d, want 5000", got)
	}
	if got := balance(t, f, ownerPlatform, 0, accPayoutClearing); got != 0 {
		t.Fatalf("打款清算 = %d, want 0", got)
	}
	seedHistoricalPayout(t, f, wid, 5, 5000)
	row, err := f.s.DecideWithdrawal(ctx, req)
	if err != nil || row.GetStatus() != "paid" || row.GetReviewRequestId() != req.ReviewRequestId {
		t.Fatalf("历史打款单仍可按原请求重放审核：%v，%v", row, err)
	}
}

func seedHistoricalPayout(t *testing.T, f *fixture, id, shop, amount int64) {
	t.Helper()
	ctx := t.Context()
	err := f.s.ledgerTx(ctx, func(tx *sql.Tx) error {
		list := []entry{{debit: accountRef{ownerMerchant, shop, accMerchantFrozen}, credit: accountRef{ownerPlatform, platformOwnerID, accPayoutClearing}, amount: amount}}
		if _, err := f.s.applyInTx(ctx, tx, "payout", strconv.FormatInt(id, 10), entriesFingerprint(list), list); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE withdrawal SET status='paid' WHERE id=?", id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
