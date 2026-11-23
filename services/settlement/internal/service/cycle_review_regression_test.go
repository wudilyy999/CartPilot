package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

// 用 InnoDB 的真实等待关系同步并发测试，每个夹具只观察自己的库。
func waitForSettlementLockWaits(t *testing.T, db *sql.DB, table string, want int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		var count int
		err := db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT w.REQUESTING_THREAD_ID)
FROM performance_schema.data_lock_waits w
JOIN performance_schema.data_locks l
  ON l.ENGINE=w.ENGINE AND l.ENGINE_LOCK_ID=w.REQUESTING_ENGINE_LOCK_ID
WHERE l.OBJECT_SCHEMA=DATABASE() AND l.OBJECT_NAME=?`, table).Scan(&count)
		if err != nil {
			t.Fatal(err)
		}
		if count >= want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s 只有 %d 个锁等待者，需要 %d 个", table, count, want)
		case <-tick.C:
		}
	}
}

func TestSettlementCycleReleasedRefundAndDownMySQL(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	const shop = 101
	applyWithdrawalShopEvent(t, f, shop, 1, "merchant.approved")
	cycleOrderCredit(t, f, shop, "released-A", 1000, 0, 0)
	cycleOrderCredit(t, f, shop, "pending-B", 1000, 0, 0)
	source := &cycleFactsFixture{}
	source.set(shop, "released-A", testCutoff.Add(-cycleWindow-time.Millisecond), CycleAftersaleClear)
	source.set(shop, "pending-B", testCutoff.Add(-cycleWindow+time.Hour), CycleAftersaleClear)

	down, err := os.ReadFile("../../migrations/0008_settlement_cycle.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	// 无条件拒绝，在空批次表和已有账务时错误都相同。
	_, err = f.s.db.ExecContext(ctx, string(down))
	var myErr *mysql.MySQLError
	if !errors.As(err, &myErr) || string(myErr.SQLState[:]) != "45000" {
		t.Fatalf("空表降迁应明确拒绝：%v", err)
	}
	batch, err := f.s.GenerateCycle(ctx, source.guard, shop, testCutoff)
	if err != nil || batch.AmountCents != 1000 {
		t.Fatalf("A 批次 = %+v, %v", batch, err)
	}
	req := CycleReview{ID: batch.ID, ShopID: shop, ReviewerID: 3, RequestID: uuid.NewString(), Approve: true}

	// 审核先取到账户锁。退款已进入且等待同一锁，拿到余额锁之后必须看见刚提交的批准明细。
	reviewHoldingAccounts := make(chan struct{})
	hold, release := context.WithCancel(ctx)
	defer release()
	authority := CycleAuthority(func(ctx context.Context, shop int64, run func(CycleLookup) error) error {
		return source.guard(ctx, shop, func(lookup CycleLookup) error {
			return run(func(ctx context.Context, nos []string) (map[string]CycleOrderFacts, error) {
				close(reviewHoldingAccounts)
				<-hold.Done()
				return lookup(ctx, nos)
			})
		})
	})
	reviewed := make(chan error, 1)
	go func() {
		out, err := f.s.ReviewCycle(ctx, authority, req)
		if err == nil && out.Status != cycleApproved {
			err = errors.New("A 没有批准")
		}
		reviewed <- err
	}()
	select {
	case <-reviewHoldingAccounts:
	case err := <-reviewed:
		t.Fatalf("A 未到达审核持锁点：%v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	refund := &settlement.AftersaleRefundReq{AsNo: "released-refund", OrderNo: "released-A", ShopId: shop, AmountCents: 300}
	frozen := make(chan error, 1)
	go func() {
		resp, err := f.s.FreezeAftersaleRefund(ctx, refund)
		if err == nil && !resp.GetApplied() {
			err = errors.New("A 退款没有冻结")
		}
		frozen <- err
	}()
	waitForSettlementLockWaits(t, f.s.db, "account", 1)
	release()
	if err := <-reviewed; err != nil {
		t.Fatal(err)
	}
	if err := <-frozen; err != nil {
		t.Fatal(err)
	}
	resp, err := f.s.PostAftersaleRefund(ctx, refund)
	mustApplied(t, resp, err, true, "A 退款出账")
	resp, err = f.s.FreezeAftersaleRefund(ctx, refund)
	mustApplied(t, resp, err, false, "原售后号重放")
	requireCyclePosting(t, f, req.RequestID, 1, 1000)
	requireCycleBalances(t, f, shop, 1000, 700)
	var debited string
	if err := f.s.db.QueryRowContext(ctx, `SELECT a.type FROM journal_entry e JOIN account a ON a.id=e.debit_account
WHERE e.biz_type='aftersale_freeze' AND e.biz_no=? AND e.entry_seq=0`, refund.GetAsNo()).Scan(&debited); err != nil || debited != accMerchantAvail {
		t.Fatalf("A 退款借方 = %q, %v", debited, err)
	}

	wantB := []CycleItem{{OrderNo: "pending-B", AmountCents: 1000}}
	next, err := f.s.GenerateCycle(ctx, source.guard, shop, testCutoff.Add(24*time.Hour))
	if err != nil || next.AmountCents != 1000 || !slices.Equal(next.Items, wantB) {
		t.Fatalf("B 批次 = %+v, %v", next, err)
	}
	bReview := CycleReview{ID: next.ID, ShopID: shop, ReviewerID: 3, RequestID: uuid.NewString(), Approve: true}
	if _, err := f.s.ReviewCycle(ctx, source.guard, bReview); err != nil {
		t.Fatal(err)
	}
	myErr = nil
	_, err = f.s.db.ExecContext(ctx, string(down))
	if !errors.As(err, &myErr) || string(myErr.SQLState[:]) != "45000" {
		t.Fatalf("已记账时降迁应明确拒绝：%v", err)
	}
	t.Logf("0008 down 拒绝删除审核凭据：%v", err)
	replay, err := f.s.ReviewCycle(ctx, nil, bReview)
	if err != nil || replay.Status != cycleApproved || !slices.Equal(replay.Items, wantB) {
		t.Fatalf("降迁尝试后无法按原号核对 B：%+v, %v", replay, err)
	}
	requireCyclePosting(t, f, bReview.RequestID, 1, 1000)
	requireCycleBalances(t, f, shop, 0, 1700)
}

func TestSettlementCyclePostingLockOrderMySQL(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	const shop, other = 111, 112
	paid(t, f, "pay-regular", 1000)
	paid(t, f, "pay-partial", 1000)
	paid(t, f, "pay-other", 500)
	refund := &settlement.AftersaleRefundReq{AsNo: "pre-refund", OrderNo: "partially-refunded", ShopId: shop, AmountCents: 800}
	resp, err := f.s.FreezeAftersaleRefund(ctx, refund)
	mustApplied(t, resp, err, true, "入账前冻结，剩余实付 200")
	applyWithdrawalShopEvent(t, f, shop, 1, "merchant.approved")

	block, err := f.s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := block.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			t.Error(err)
		}
	}()
	if _, _, err := f.s.lockMerchantBalances(ctx, block, shop); err != nil {
		t.Fatal(err)
	}
	requests := []*settlement.SettleOrderReq{
		{OrderNo: "regular", ShopId: shop, PayCents: 1000},
		{OrderNo: "partially-refunded", ShopId: shop, PayCents: 1000, CommissionCents: 500},
		{OrderNo: "other", ShopId: other, PayCents: 500, PlatformSubsidyCents: 300, CommissionCents: 600},
	}
	done := make(chan error, len(requests))
	post := func(req *settlement.SettleOrderReq) {
		resp, err := f.s.SettleOrder(ctx, req)
		if err == nil && !resp.GetApplied() {
			err = errors.New("未生成订单入账分录")
		}
		done <- err
	}
	go post(requests[0])
	waitForSettlementLockWaits(t, f.s.db, "account", 1)
	// 普通入账等商家余额时不能占着共享收款账户。旧顺序会使 NOWAIT 报锁不可用。
	var id int64
	if err := block.QueryRowContext(ctx, `SELECT id FROM account
WHERE owner_type=? AND owner_id=? AND type=? FOR UPDATE NOWAIT`, ownerPlatform, platformOwnerID, accPaidClearing).Scan(&id); err != nil {
		t.Fatalf("普通入账在等待待结算前锁住了共享收款：%v", err)
	}
	go post(requests[1])
	go post(requests[2])
	waitForSettlementLockWaits(t, f.s.db, "account", 3)
	if err := block.Commit(); err != nil {
		t.Fatal(err)
	}
	for range requests {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	requireCycleBalances(t, f, shop, 700, 0)
	if got := balance(t, f, ownerMerchant, other, accMerchantPending); got != 200 {
		t.Fatalf("跨店待结算 = %d，预期 200", got)
	}
	var fingerprint string
	if err := f.s.db.QueryRowContext(ctx, `SELECT fingerprint FROM journal_batch WHERE biz_type='order_completed' AND biz_no=?`,
		requests[1].GetOrderNo()).Scan(&fingerprint); err != nil {
		t.Fatal(err)
	}
	want := `[{"d_type":"buyer_paid_clearing","d_oid":0,"d_own":"platform","c_type":"platform_commission","c_oid":0,"c_own":"platform","amount":200},{"d_type":"merchant_pending","d_oid":111,"d_own":"merchant","c_type":"platform_commission","c_oid":0,"c_own":"platform","amount":300}]`
	if fingerprint != want {
		t.Fatalf("佣金补扣的历史指纹变化：%s", fingerprint)
	}
	var seq0, seq1 int64
	if err := f.s.db.QueryRowContext(ctx, `SELECT MAX(IF(entry_seq=0,amount_cents,NULL)), MAX(IF(entry_seq=1,amount_cents,NULL))
FROM journal_entry WHERE biz_type='order_completed' AND biz_no=?`, requests[1].GetOrderNo()).Scan(&seq0, &seq1); err != nil || seq0 != 200 || seq1 != 300 {
		t.Fatalf("分录先后次序变化：%d / %d, %v", seq0, seq1, err)
	}
	t.Log("普通入账、同店佣金补扣和跨店补贴入账并发完成，分录及原指纹顺序未变")
}
