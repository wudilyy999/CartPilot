package service

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/google/uuid"
)

var testCutoff = time.Date(2025, 1, 15, 3, 0, 0, 0, shanghai)

// fixture 的读锁允许并发审核；写锁模拟权威侧场景之间的状态变化。没有生产适配。
type cycleFactsFixture struct {
	mu     sync.RWMutex
	byShop map[int64]map[string]CycleOrderFacts
}

func (f *cycleFactsFixture) set(shop int64, no string, completed time.Time, aftersale CycleAftersale) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.byShop == nil {
		f.byShop = make(map[int64]map[string]CycleOrderFacts)
	}
	if f.byShop[shop] == nil {
		f.byShop[shop] = make(map[string]CycleOrderFacts)
	}
	f.byShop[shop][no] = CycleOrderFacts{CompletedAt: completed, Aftersale: aftersale}
}

func (f *cycleFactsFixture) guard(_ context.Context, shop int64, run func(CycleLookup) error) error {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return run(func(_ context.Context, nos []string) (map[string]CycleOrderFacts, error) {
		out := make(map[string]CycleOrderFacts)
		for _, no := range nos {
			if facts, ok := f.byShop[shop][no]; ok {
				out[no] = facts
			}
		}
		return out, nil
	})
}

type CycleAuthority func(context.Context, int64, func(CycleLookup) error) error

func (s *Service) GenerateCycle(ctx context.Context, authority CycleAuthority, shop int64, cutoff time.Time) (CycleBatch, error) {
	return s.generateCycle(ctx, s.fixtureCycleTx(ctx, authority, shop), shop, cutoff)
}

func (s *Service) ReviewCycle(ctx context.Context, authority CycleAuthority, req CycleReview) (CycleBatch, error) {
	return s.reviewCycle(ctx, s.fixtureCycleTx(ctx, authority, req.ShopID), req)
}

func (s *Service) fixtureCycleTx(ctx context.Context, authority CycleAuthority, shop int64) cycleTx {
	if authority == nil {
		return nil
	}
	return func(run func(*sql.Tx, CycleLookup) error) error {
		return authority(ctx, shop, func(lookup CycleLookup) error {
			return s.ledgerTx(ctx, func(tx *sql.Tx) error { return run(tx, lookup) })
		})
	}
}

func cycleOrderCredit(t *testing.T, f *fixture, shop int64, no string, pay, subsidy, commission int64) {
	t.Helper()
	paid(t, f, no+"-pay", pay)
	resp, err := f.s.SettleOrder(t.Context(), &settlement.SettleOrderReq{
		OrderNo: no, ShopId: shop, PayCents: pay, PlatformSubsidyCents: subsidy, CommissionCents: commission,
	})
	mustApplied(t, resp, err, true, "完成入账")
}

func requireCycleBalances(t *testing.T, f *fixture, shop, pending, available int64) {
	t.Helper()
	for typ, want := range map[string]int64{accMerchantPending: pending, accMerchantAvail: available} {
		a, err := f.s.GetAccount(t.Context(), &settlement.GetAccountReq{OwnerType: ownerMerchant, OwnerId: shop, Type: typ})
		if err != nil || a.GetBalanceCents() != want {
			t.Fatalf("店铺 %d %s = %v, %v；预期 %d", shop, typ, a, err, want)
		}
	}
	t.Logf("店铺 %d 对账：待结算 %d 分，可提现 %d 分", shop, pending, available)
}

func requireCyclePosting(t *testing.T, f *fixture, reviewID string, wantCount, wantAmount int64) {
	t.Helper()
	var journals, entries, amount int64
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM journal_batch WHERE biz_type=? AND biz_no=?`, cycleJournalType, reviewID).Scan(&journals); err != nil {
		t.Fatal(err)
	}
	if err := f.s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(amount_cents), 0) FROM journal_entry WHERE biz_type=? AND biz_no=?`,
		cycleJournalType, reviewID).Scan(&entries, &amount); err != nil {
		t.Fatal(err)
	}
	if journals != wantCount || entries != wantCount || amount != wantAmount {
		t.Fatalf("审核 %s: journal_batch=%d journal_entry=%d amount=%d；预期 %d/%d/%d", reviewID, journals, entries, amount, wantCount, wantCount, wantAmount)
	}
	t.Logf("原审核号 %s：批次分录 %d 条、金额 %d 分", reviewID, entries, amount)
}

func TestSettlementCycleMixedPoolMySQL(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	source := &cycleFactsFixture{}
	const shop, other = 71, 72
	at := testCutoff.Add(-cycleWindow - time.Millisecond)
	applyWithdrawalShopEvent(t, f, shop, 1, "merchant.approved")
	applyWithdrawalShopEvent(t, f, other, 1, "merchant.approved")

	paid(t, f, "pay-mature", 10000)
	before := &settlement.AftersaleRefundReq{AsNo: "as-before", OrderNo: "mature", ShopId: shop, AmountCents: 2000}
	resp, err := f.s.FreezeAftersaleRefund(ctx, before)
	mustApplied(t, resp, err, true, "入账前退款冻结")
	resp, err = f.s.PostAftersaleRefund(ctx, before)
	mustApplied(t, resp, err, true, "入账前退款出账")
	resp, err = f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "mature", ShopId: shop, PayCents: 10000,
		PlatformSubsidyCents: 2000, CommissionCents: 1000})
	mustApplied(t, resp, err, true, "完成入账：8600")
	after := &settlement.AftersaleRefundReq{AsNo: "as-after", OrderNo: "mature", ShopId: shop, AmountCents: 1000}
	resp, err = f.s.FreezeAftersaleRefund(ctx, after)
	mustApplied(t, resp, err, true, "入账后退款与补贴冲回：1200")
	resp, err = f.s.PostAftersaleRefund(ctx, after)
	mustApplied(t, resp, err, true, "入账后出账不重复扣费")
	source.set(shop, "mature", at, CycleAftersaleClear) // 已超过申请截止时刻 1ms。
	cycleOrderCredit(t, f, shop, "active", 900, 0, 0)
	source.set(shop, "active", at.Add(-time.Hour), CycleAftersaleActive)
	cycleOrderCredit(t, f, shop, "young", 650, 0, 0)
	source.set(shop, "young", at.Add(time.Millisecond), CycleAftersaleClear) // 截止时刻仍可申请。
	cycleOrderCredit(t, f, shop, "no-completion", 700, 0, 0)
	cycleOrderCredit(t, f, shop, "no-aftersale-proof", 100, 0, 0)
	source.set(shop, "no-aftersale-proof", at, CycleAftersaleUnknown)
	cycleOrderCredit(t, f, shop, "no-ledger", 800, 0, 0)
	if _, err := f.s.db.Exec(`DELETE FROM order_ledger WHERE order_no='no-ledger'`); err != nil {
		t.Fatal(err)
	}
	source.set(shop, "no-ledger", at, CycleAftersaleClear)
	cycleOrderCredit(t, f, other, "other-shop", 500, 0, 0)
	source.set(other, "other-shop", at, CycleAftersaleClear)

	requireCycleBalances(t, f, shop, 10550, 0)
	if _, err := f.s.GenerateCycle(ctx, nil, shop, testCutoff); !errs.Is(err, cycleUnavailable) {
		t.Fatalf("无权威检查不能生成：%v", err)
	}
	var wg sync.WaitGroup
	var candidates [4]CycleBatch
	var failures [4]error
	for i := range candidates {
		wg.Go(func() { candidates[i], failures[i] = f.s.GenerateCycle(ctx, source.guard, shop, testCutoff) })
	}
	wg.Wait()
	batch := candidates[0]
	for i, got := range candidates {
		if failures[i] != nil || got.ID != batch.ID || got.Status != cyclePending || got.AmountCents != 7400 {
			t.Fatalf("并发触发：%+v / %v", got, failures[i])
		}
	}
	t.Logf("四次并发生成共享批次 %d，审核金额 7400 分", batch.ID)
	wantItems := []CycleItem{
		{"active", 900, "active_aftersale"}, {"mature", 7400, ""}, {"no-aftersale-proof", 100, "unverified_aftersale"},
		{"no-completion", 700, "unverified_completion"},
		{"no-ledger", 800, "unverified_order_ledger"},
	}
	if !slices.Equal(batch.Items, wantItems) {
		t.Fatalf("入选和待核明细：%+v", batch.Items)
	}
	next, err := f.s.GenerateCycle(ctx, source.guard, shop, testCutoff.Add(24*time.Hour))
	if err != nil || next.Status != cyclePending || next.AmountCents != 650 {
		t.Fatalf("下一窗口的新成熟订单正常生成，旧批次占用的订单不重复：%+v / %v", next, err)
	}
	if _, err := f.s.GenerateCycle(ctx, source.guard, shop, testCutoff.Add(time.Minute)); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("非窗口应拒绝：%v", err)
	}
	requireCycleBalances(t, f, shop, 10550, 0)

	req := CycleReview{ID: batch.ID, ShopID: other, ReviewerID: 2, RequestID: uuid.NewString(), Approve: true}
	if _, err := f.s.ReviewCycle(ctx, source.guard, req); !errs.Is(err, errs.NotFound) {
		t.Fatalf("不能跨店审批：%v", err)
	}
	req.ShopID = shop
	if _, err := f.s.ReviewCycle(ctx, nil, req); !errs.Is(err, cycleUnavailable) {
		t.Fatalf("无权威检查不能写分录：%v", err)
	}
	applyWithdrawalShopEvent(t, f, shop, 2, "merchant.frozen")
	if _, err := f.s.ReviewCycle(ctx, source.guard, req); !errs.Is(err, errs.Business("SHOP_FROZEN", "")) {
		t.Fatalf("审核时拒绝冻结店铺：%v", err)
	}
	requireCyclePosting(t, f, req.RequestID, 0, 0)
	applyWithdrawalShopEvent(t, f, shop, 3, "merchant.unfrozen")
	for i := range candidates {
		wg.Go(func() { candidates[i], failures[i] = f.s.ReviewCycle(ctx, source.guard, req) })
	}
	wg.Wait()
	for i, got := range candidates {
		if failures[i] != nil || got.Status != cycleApproved || got.ReviewRequestID.String != req.RequestID {
			t.Fatalf("并发审批：%+v / %v", got, failures[i])
		}
	}
	requireCyclePosting(t, f, req.RequestID, 1, 7400)
	requireCycleBalances(t, f, shop, 3150, 7400)
	requireCycleBalances(t, f, other, 500, 0)

	if replay, err := f.s.ReviewCycle(ctx, nil, req); err != nil || replay.Status != cycleApproved {
		t.Fatalf("按原号核对已提交审批：%+v / %v", replay, err)
	}
	reused := req
	reused.ReviewerID++
	if _, err := f.s.ReviewCycle(ctx, source.guard, reused); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("原号不能换审核人：%v", err)
	}
	reused.RequestID = uuid.NewString()
	if _, err := f.s.ReviewCycle(ctx, source.guard, reused); !errs.Is(err, errs.Conflict(cycleApproved)) {
		t.Fatalf("不同审核号不能重复转款：%v", err)
	}

	if retry, err := f.s.GenerateCycle(ctx, source.guard, shop, next.Cutoff); err != nil || retry.ID != next.ID || retry.AmountCents != 650 {
		t.Fatalf("重跑下一窗口仍按原快照：%+v / %v", retry, err)
	}
	third, err := f.s.GenerateCycle(ctx, source.guard, shop, testCutoff.Add(48*time.Hour))
	if err != nil || third.Status != cycleEmpty || third.AmountCents != 0 {
		t.Fatalf("已批准和仍待批的订单均不重复进入新批次：%+v / %v", third, err)
	}
	if retry, err := f.s.GenerateCycle(ctx, source.guard, shop, testCutoff); err != nil || retry.ID != batch.ID || retry.Status != cycleApproved {
		t.Fatalf("新窗口出现后重放旧窗口：%+v / %v", retry, err)
	}
	otherBatch, err := f.s.GenerateCycle(ctx, source.guard, other, testCutoff)
	if err != nil || otherBatch.AmountCents != 500 {
		t.Fatalf("另一店铺独立批次：%+v / %v", otherBatch, err)
	}
	reused = CycleReview{ID: otherBatch.ID, ShopID: other, ReviewerID: req.ReviewerID, RequestID: req.RequestID, Approve: true}
	if _, err := f.s.ReviewCycle(ctx, source.guard, reused); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("原审核号不得绑定到另一店铺的批次：%v", err)
	}
	requireCycleBalances(t, f, other, 500, 0)
}

func TestSettlementCycleReviewInvalidationAndRollbackMySQL(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	source := &cycleFactsFixture{}
	const shop = 81
	at := testCutoff.Add(-cycleWindow - time.Millisecond)
	applyWithdrawalShopEvent(t, f, shop, 1, "merchant.approved")
	cycleOrderCredit(t, f, shop, "old", 1000, 0, 0)
	source.set(shop, "old", at, CycleAftersaleClear)
	out, err := f.s.GenerateCycle(ctx, source.guard, shop, testCutoff)
	if err != nil || out.AmountCents != 1000 {
		t.Fatalf("生成 = %+v, %v", out, err)
	}
	req := CycleReview{ID: out.ID, ShopID: shop, ReviewerID: 2, RequestID: uuid.NewString(), Approve: true}
	// 原批次只存订单号与净额。模拟按旧七天规则落库后，审核重新读取其完成时间。
	source.set(shop, "old", testCutoff.Add(-8*24*time.Hour), CycleAftersaleClear)
	if _, err := f.s.ReviewCycle(ctx, source.guard, req); !errs.Is(err, errs.Business("CYCLE_SNAPSHOT_CHANGED", "")) {
		t.Fatalf("旧七天批次必须按原窗口核对新期限：%v", err)
	}
	requireCyclePosting(t, f, req.RequestID, 0, 0)
	source.set(shop, "old", at, CycleAftersaleActive)
	if _, err := f.s.ReviewCycle(ctx, source.guard, req); !errs.Is(err, errs.Business("CYCLE_SNAPSHOT_CHANGED", "")) {
		t.Fatalf("售后重开必须重新审阅：%v", err)
	}
	source.set(shop, "old", at, CycleAftersaleClear)
	broken := CycleAuthority(func(ctx context.Context, shop int64, run func(CycleLookup) error) error {
		return run(func(context.Context, []string) (map[string]CycleOrderFacts, error) { return nil, sql.ErrConnDone })
	})
	if _, err := f.s.ReviewCycle(ctx, broken, req); !errors.Is(err, sql.ErrConnDone) {
		t.Fatalf("权威读取错误必须上抛：%v", err)
	}
	// 借贷更新以后再故障，核验审核和借贷一起回滚。
	if _, err := f.s.db.Exec(`CREATE TRIGGER cycle_test_abort BEFORE INSERT ON journal_entry FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='cycle test abort'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReviewCycle(ctx, source.guard, req); err == nil || !strings.Contains(err.Error(), "cycle test abort") {
		t.Fatalf("应在写入分录时故障：%v", err)
	}
	requireCyclePosting(t, f, req.RequestID, 0, 0)
	requireCycleBalances(t, f, shop, 1000, 0)
	reloaded, err := f.s.GenerateCycle(ctx, source.guard, shop, testCutoff)
	if err != nil || reloaded.Status != cyclePending || reloaded.ReviewRequestID.Valid {
		t.Fatalf("回滚还原审核状态和原操作号：%+v / %v", reloaded, err)
	}
	if _, err := f.s.db.Exec(`DROP TRIGGER cycle_test_abort`); err != nil {
		t.Fatal(err)
	}

	resp, err := f.s.FreezeAftersaleRefund(ctx, &settlement.AftersaleRefundReq{AsNo: "refund-old", OrderNo: "old", ShopId: shop, AmountCents: 100})
	mustApplied(t, resp, err, true, "审核前扣退款")
	if _, err := f.s.ReviewCycle(ctx, source.guard, req); !errs.Is(err, errs.Business("CYCLE_SNAPSHOT_CHANGED", "")) {
		t.Fatalf("净额减少必须重新审阅：%v", err)
	}
	requireCyclePosting(t, f, req.RequestID, 0, 0)
	f.s.cyclesPaused = true
	rejected, err := f.s.DecideSettlementCycle(ctx, &settlement.CycleDecisionReq{
		Id: req.ID, ShopId: req.ShopID, ReviewerId: req.ReviewerID, ReviewRequestId: req.RequestID, Decision: "reject",
	})
	if err != nil || rejected.GetStatus() != cycleRejected {
		t.Fatalf("暂停期间可驳回而不动账：%+v, %v", rejected, err)
	}
	f.s.cyclesPaused = false
	requireCycleBalances(t, f, shop, 900, 0)
	if next, err := f.s.GenerateCycle(ctx, source.guard, shop, testCutoff.Add(24*time.Hour)); err != nil || next.AmountCents != 900 {
		t.Fatalf("下一窗口按真实净额再审：%+v / %v", next, err)
	}
}

func TestSettlementCycleDebtAndHistoricalTransferMySQL(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	source := &cycleFactsFixture{}
	const debtor, legacy = 91, 92
	at := testCutoff.Add(-cycleWindow - time.Millisecond)
	applyWithdrawalShopEvent(t, f, debtor, 1, "merchant.approved")
	cycleOrderCredit(t, f, debtor, "paid-out", 1000, 0, 0)
	source.set(debtor, "paid-out", at, CycleAftersaleClear)
	first, err := f.s.GenerateCycle(ctx, source.guard, debtor, testCutoff)
	if err != nil {
		t.Fatal(err)
	}
	req := CycleReview{ID: first.ID, ShopID: debtor, ReviewerID: 2, RequestID: uuid.NewString(), Approve: true}
	if _, err := f.s.ReviewCycle(ctx, source.guard, req); err != nil {
		t.Fatal(err)
	}
	resp, err := f.s.Withdraw(ctx, &settlement.WithdrawReq{ShopId: debtor, BizNo: "withdraw-paid-out", AmountCents: 1000})
	mustApplied(t, resp, err, true, "提现占用全部可提现")
	resp, err = f.s.FreezeAftersaleRefund(ctx, &settlement.AftersaleRefundReq{AsNo: "refund-after-payout", OrderNo: "paid-out", ShopId: debtor, AmountCents: 1000})
	mustApplied(t, resp, err, true, "已释放订单退款形成欠款")
	requireCycleBalances(t, f, debtor, -1000, 0)
	cycleOrderCredit(t, f, debtor, "new-mature", 1200, 0, 0)
	source.set(debtor, "new-mature", at, CycleAftersaleClear)
	cycleOrderCredit(t, f, debtor, "new-immature", 300, 0, 0)
	source.set(debtor, "new-immature", testCutoff, CycleAftersaleClear)
	requireCycleBalances(t, f, debtor, 500, 0)
	if _, err := f.s.GenerateCycle(ctx, source.guard, debtor, testCutoff.Add(24*time.Hour)); !errs.Is(err, errs.Business("CYCLE_POOL_SHORTFALL", "")) {
		t.Fatalf("正待结算不能掩盖退款欠账和未成熟准备金：%v", err)
	} else {
		t.Logf("混合资金池阻断：%v", err)
	}

	applyWithdrawalShopEvent(t, f, legacy, 1, "merchant.approved")
	cycleOrderCredit(t, f, legacy, "legacy-order", 1000, 0, 0)
	cycleOrderCredit(t, f, legacy, "new-order", 900, 0, 0)
	source.set(legacy, "legacy-order", at, CycleAftersaleClear)
	source.set(legacy, "new-order", at, CycleAftersaleClear)
	resp, err = seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: legacy, BizNo: "legacy-unallocated", AmountCents: 100})
	mustApplied(t, resp, err, true, "旧版转款没有订单归属")
	if _, err := f.s.GenerateCycle(ctx, source.guard, legacy, testCutoff); !errs.Is(err, errs.Business("CYCLE_LEDGER_REVIEW_REQUIRED", "")) {
		t.Fatalf("无法归属旧转款必须隔离全店：%v", err)
	} else {
		t.Logf("旧转款阻断：%v", err)
	}
	requireCycleBalances(t, f, legacy, 1800, 100)
}

func TestSettlementCycleRPCBypassDisabled(t *testing.T) {
	s := &Service{}
	req := &settlement.MoveToAvailableReq{ShopId: 5, BizNo: "bypass", AmountCents: 100}
	if _, err := s.MoveToAvailable(t.Context(), req); !errs.Is(err, errs.PermissionDenied) {
		t.Fatalf("旧 RPC 应禁用：%v", err)
	}
	_, err := s.PostEntries(t.Context(), &settlement.PostEntriesReq{BizType: "manual", BizNo: "bypass", Entries: []*settlement.EntryInput{
		{DebitOwnerType: ownerMerchant, DebitOwnerId: 5, DebitType: accMerchantPending,
			CreditOwnerType: ownerMerchant, CreditOwnerId: 5, CreditType: accMerchantAvail, AmountCents: 100},
	}})
	if !errs.Is(err, errs.PermissionDenied) {
		t.Fatalf("通用记账不能旁路转可提现：%v", err)
	}
}
