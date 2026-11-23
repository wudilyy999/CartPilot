package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/google/uuid"
)

func applyWithdrawalShopEvent(t *testing.T, f *fixture, shop, version int64, eventType string) {
	t.Helper()
	data := json.RawMessage(fmt.Sprintf(`{"shop_id":"%d","state_version":%d}`, shop, version))
	if err := f.s.HandleEvent(context.Background(), mq.Envelope{EventType: eventType, Data: data}); err != nil {
		t.Fatal(err)
	}
}

func TestWithdrawalLookupKeepsOriginalRequestAndAmount(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.s.RecordPaymentReceived(ctx, &settlement.PaidReq{BizNo: "withdraw-fixture-payment", AmountCents: 9000}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "withdraw-fixture-order", ShopId: 5, PayCents: 9000}); err != nil {
		t.Fatal(err)
	}
	if _, err := seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: 5, BizNo: "withdraw-fixture-settle", AmountCents: 9000}); err != nil {
		t.Fatal(err)
	}
	original := &settlement.WithdrawReq{ShopId: 5, BizNo: "original", AmountCents: 1000}
	newer := &settlement.WithdrawReq{ShopId: 5, BizNo: "newer", AmountCents: 2000}
	if _, err := f.s.Withdraw(ctx, original); !errs.Is(err, errs.Degraded("shop_state")) {
		t.Fatalf("缺失店铺投影的新提现：%v", err)
	}
	applyWithdrawalShopEvent(t, f, 5, 1, "merchant.approved")
	type result struct {
		applied bool
		err     error
	}
	start, results := make(chan struct{}), make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			resp, err := f.s.Withdraw(ctx, original)
			results <- result{resp.GetApplied(), err}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.applied == b.applied {
		t.Fatalf("两个并发同键请求只能应用一次：%+v，%+v", a, b)
	}
	if resp, err := f.s.Withdraw(ctx, newer); err != nil || !resp.GetApplied() {
		t.Fatalf("新提现：%v，%v", resp, err)
	}
	first, err := f.s.GetWithdrawalByRequest(ctx, original)
	if err != nil || first.GetAmountCents() != 1000 {
		t.Fatalf("原请求查得：%v，%v", first, err)
	}
	items, err := f.s.ListShopWithdrawals(ctx, &settlement.ShopWithdrawalsReq{ShopId: 5, Page: 1, PageSize: 1})
	if err != nil || items.GetTotal() != 2 || items.GetItems()[0].GetId() == first.GetId() ||
		!items.IsSetPendingReviewCount() || items.GetPendingReviewCount() != 2 {
		t.Fatalf("最新一笔应与原请求不同：%v，%v", items, err)
	}
	if _, err := f.s.GetWithdrawalByRequest(ctx, &settlement.WithdrawReq{ShopId: 6, BizNo: original.BizNo, AmountCents: original.AmountCents}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店查询：%v", err)
	}
	mismatch := &settlement.WithdrawReq{ShopId: 5, BizNo: original.BizNo, AmountCents: newer.AmountCents}
	if _, err := f.s.GetWithdrawalByRequest(ctx, mismatch); !errs.Is(err, errs.Business("PAYLOAD_MISMATCH", "")) {
		t.Fatalf("不同金额的核对：%v", err)
	}
	if _, err := f.s.Withdraw(ctx, mismatch); !errs.Is(err, errs.Business("PAYLOAD_MISMATCH", "")) {
		t.Fatalf("不同金额的提现：%v", err)
	}
	if _, err := f.s.db.ExecContext(ctx, "UPDATE shop_status SET status='terminated' WHERE shop_id=?", original.ShopId); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Withdraw(ctx, &settlement.WithdrawReq{ShopId: 5, BizNo: "terminated-new", AmountCents: 500}); !errs.Is(err, errs.Business("SHOP_NOT_ACTIVE", "")) {
		t.Fatalf("非营业店铺的新提现：%v", err)
	}
	if _, err := f.s.db.ExecContext(ctx, "DELETE FROM shop_status WHERE shop_id=?", original.ShopId); err != nil {
		t.Fatal(err)
	}
	replay, err := f.s.Withdraw(ctx, original)
	if err != nil || replay.GetApplied() {
		t.Fatalf("投影缺失时重放原单：%v，%v", replay, err)
	}
	got, err := f.s.GetWithdrawalByRequest(ctx, original)
	if err != nil || got.GetId() != first.GetId() {
		t.Fatalf("投影缺失时核对原单：%v，%v", got, err)
	}
	if got := balance(t, f, ownerMerchant, 5, accMerchantFrozen); got != 3000 {
		t.Fatalf("提现冻结 = %d，预期 3000", got)
	}
}

func TestOpsWithdrawalReviewMySQL(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	var originals []*settlement.WithdrawReq
	var ids []int64
	for _, shop := range []int64{5, 6} {
		biz := fmt.Sprint("review-fixture-", shop)
		paid(t, f, biz+"-pay", 5000)
		resp, err := f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: biz + "-order", ShopId: shop, PayCents: 5000})
		mustApplied(t, resp, err, true, "入账")
		resp, err = seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: shop, BizNo: biz + "-settle", AmountCents: 5000})
		mustApplied(t, resp, err, true, "转可提现")
		applyWithdrawalShopEvent(t, f, shop, 1, "merchant.approved")
		req := &settlement.WithdrawReq{ShopId: shop, BizNo: biz, AmountCents: shop * 100}
		resp, err = f.s.Withdraw(ctx, req)
		mustApplied(t, resp, err, true, "提现")
		row, err := f.s.GetWithdrawalByRequest(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		originals, ids = append(originals, req), append(ids, row.Id)
	}
	frozen := "frozen"
	for i := 0; i < 2; i++ {
		list, err := f.s.ListOpsWithdrawals(ctx, &settlement.OpsWithdrawalsReq{Page: int32(i + 1), PageSize: 1, Status: &frozen})
		if err != nil || list.GetTotal() != 2 || len(list.GetItems()) != 1 || list.Items[0].Id != ids[1-i] ||
			list.Items[0].ShopId != originals[1-i].ShopId || list.Items[0].IsSetReviewRequestId() {
			t.Fatalf("第 %d 页：%v，%v", i+1, list, err)
		}
	}

	// 已受理但未审批的单在冻结时暂停。解冻后可通过，通过后仍保留冻结资金。
	applyWithdrawalShopEvent(t, f, 6, 2, "merchant.frozen")
	approve := &settlement.WithdrawalDecisionReq{Id: ids[1], ShopId: 6, Decision: "approve", ReviewRequestId: uuid.NewString(), ReviewerId: 17}
	if _, err := f.s.DecideWithdrawal(ctx, approve); !errs.Is(err, errs.Business("SHOP_FROZEN", "")) {
		t.Fatalf("冻结店铺的新审批：%v", err)
	}
	applyWithdrawalShopEvent(t, f, 6, 3, "merchant.unfrozen")
	row, err := f.s.DecideWithdrawal(ctx, approve)
	if err != nil || row.GetStatus() != "approved" || row.GetReviewedAtMs() <= 0 ||
		balance(t, f, ownerMerchant, 6, accMerchantFrozen) != 600 || balance(t, f, ownerMerchant, 6, accMerchantAvail) != 4400 {
		t.Fatalf("通过后仍须保留冻结：%v，%v", row, err)
	}
	for shop, want := range map[int64]int64{5: 1, 6: 0} {
		got, err := f.s.ListShopWithdrawals(ctx, &settlement.ShopWithdrawalsReq{ShopId: shop, Page: 1, PageSize: 1})
		if err != nil || got.GetTotal() != 1 || !got.IsSetPendingReviewCount() || got.GetPendingReviewCount() != want {
			t.Fatalf("待审核只统计本店尚未审核的单据：店铺 %d，期望 %d，实际 %+v / %v", shop, want, got, err)
		}
	}

	why := "需先核对退款"
	reject := &settlement.WithdrawalDecisionReq{Id: ids[0], ShopId: 6, Decision: "reject", ReviewRequestId: approve.ReviewRequestId, ReviewerId: 17, RejectReason: &why}
	if _, err := f.s.DecideWithdrawal(ctx, reject); !errs.Is(err, errs.NotFound) {
		t.Fatalf("不能审核其他店铺的单：%v", err)
	}
	reject.ShopId = 5
	// 强制在退回分录后遇到唯一索引冲突，确认整个事务回滚。
	if _, err := f.s.DecideWithdrawal(ctx, reject); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("不能在另一单复用原请求号：%v", err)
	}
	rowBefore, err := f.s.GetWithdrawalByRequest(ctx, originals[0])
	if err != nil || rowBefore.GetStatus() != "frozen" ||
		balance(t, f, ownerMerchant, 5, accMerchantFrozen) != 500 || balance(t, f, ownerMerchant, 5, accMerchantAvail) != 4500 {
		t.Fatalf("审核写入失败后账务应回滚：%v，%v", rowBefore, err)
	}
	reject.ReviewRequestId = uuid.NewString()
	type decisionResult struct {
		row *settlement.OpsWithdrawal
		err error
	}
	start, results := make(chan struct{}), make(chan decisionResult, 2)
	for range 2 {
		go func() {
			<-start
			row, err := f.s.DecideWithdrawal(ctx, reject)
			results <- decisionResult{row, err}
		}()
	}
	close(start)
	for range 2 {
		result := <-results
		if result.err != nil || result.row.GetStatus() != "rejected" || result.row.GetReviewRequestId() != reject.ReviewRequestId ||
			result.row.GetReviewerId() != 17 || result.row.GetRejectReason() != why {
			t.Fatalf("并发同请求驳回：%v，%v", result.row, result.err)
		}
	}
	var count int
	if err := f.s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM journal_entry WHERE biz_type='withdrawal_reject' AND biz_no=?", fmt.Sprint(ids[0])).Scan(&count); err != nil || count != 1 {
		t.Fatalf("退回只记一条分录：%d，%v", count, err)
	}
	if balance(t, f, ownerMerchant, 5, accMerchantFrozen) != 0 || balance(t, f, ownerMerchant, 5, accMerchantAvail) != 5000 ||
		balance(t, f, ownerMerchant, 6, accMerchantFrozen) != 600 {
		t.Fatal("驳回未精确退回原店资金，或影响了另一笔冻结")
	}

	changedReason := "其他原因"
	reused := *reject
	reused.RejectReason = &changedReason
	if _, err := f.s.DecideWithdrawal(ctx, &reused); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("原请求不同载荷：%v", err)
	}
	if _, err := f.s.DecideWithdrawal(ctx, &settlement.WithdrawalDecisionReq{
		Id: ids[0], ShopId: 5, Decision: "approve", ReviewRequestId: uuid.NewString(), ReviewerId: 18,
	}); !errs.Is(err, errs.Conflict("rejected")) {
		t.Fatalf("已驳回单不得再通过：%v", err)
	}

	operation, err := f.s.GetWithdrawalByReview(ctx, &settlement.WithdrawalReviewReq{ReviewRequestId: reject.ReviewRequestId})
	if err != nil || operation.GetId() != ids[0] || operation.GetShopId() != 5 || operation.GetStatus() != "rejected" {
		t.Fatalf("按原审计请求号核对：%v，%v", operation, err)
	}
	if _, err := f.s.GetWithdrawalByReview(ctx, &settlement.WithdrawalReviewReq{ReviewRequestId: uuid.NewString()}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("无关请求不应查到审核结果：%v", err)
	}
	rowAfter, err := f.s.GetWithdrawalByRequest(ctx, originals[0])
	if err != nil || rowAfter.GetId() != ids[0] || rowAfter.GetStatus() != "rejected" || rowAfter.GetAmountCents() != 500 {
		t.Fatalf("仍可核对商家原请求：%v，%v", rowAfter, err)
	}
	resp, err := f.s.Withdraw(ctx, originals[0])
	mustApplied(t, resp, err, false, "商家原请求重放")
	approved := "approved"
	shop := int64(6)
	filtered, err := f.s.ListOpsWithdrawals(ctx, &settlement.OpsWithdrawalsReq{Page: 1, PageSize: 1, Status: &approved, ShopId: &shop})
	if err != nil || filtered.GetTotal() != 1 || len(filtered.GetItems()) != 1 || filtered.Items[0].Id != ids[1] {
		t.Fatalf("待打款状态和店铺筛选：%v，%v", filtered, err)
	}
	shop = 5
	filtered, err = f.s.ListOpsWithdrawals(ctx, &settlement.OpsWithdrawalsReq{Page: 1, PageSize: 1, Status: &approved, ShopId: &shop})
	if err != nil || filtered.GetTotal() != 0 || len(filtered.GetItems()) != 0 {
		t.Fatalf("别店待打款不得出现在列表里：%v，%v", filtered, err)
	}
}

func TestWithdrawalAuthorityWhileCyclesPausedMySQL(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	merchant := testkit.MySQL(t, "../../../merchant/migrations")
	f.s.cycleSources = &cycleSchemas{merchant: dbName(t, merchant)}
	f.s.cyclesPaused = true
	const shop = 99
	applyWithdrawalShopEvent(t, f, shop, 1, "merchant.approved")
	if _, err := merchant.ExecContext(ctx, `INSERT INTO shop (id,application_id,name,status,state_version,created_at,updated_at)
VALUES (99,99,'withdrawal','active',1,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))`); err != nil {
		t.Fatal(err)
	}
	cycleOrderCredit(t, f, shop, "withdraw-order", 5000, 0, 0)
	resp, err := seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: shop, BizNo: "withdraw-release", AmountCents: 5000})
	mustApplied(t, resp, err, true, "构造可提现余额")

	approvedReq := &settlement.WithdrawReq{ShopId: shop, BizNo: "withdraw-approved", AmountCents: 600}
	pendingReq := &settlement.WithdrawReq{ShopId: shop, BizNo: "withdraw-pending", AmountCents: 400}
	decisions := make([]*settlement.WithdrawalDecisionReq, 0, 2)
	for _, req := range []*settlement.WithdrawReq{approvedReq, pendingReq} {
		resp, err := f.s.Withdraw(ctx, req)
		mustApplied(t, resp, err, true, "暂停批次时受理营业店铺提现")
		row, err := f.s.GetWithdrawalByRequest(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		decisions = append(decisions, &settlement.WithdrawalDecisionReq{
			Id: row.GetId(), ShopId: shop, Decision: "approve", ReviewRequestId: uuid.NewString(), ReviewerId: 1,
		})
	}
	if row, err := f.s.DecideWithdrawal(ctx, decisions[0]); err != nil || row.GetStatus() != "approved" {
		t.Fatalf("营业店铺审批：%v / %v", row, err)
	}

	// 主库先冻结，结算投影故意保持 active。
	if _, err := merchant.ExecContext(ctx, "UPDATE shop SET status='frozen', state_version=2 WHERE id=?", shop); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Withdraw(ctx, &settlement.WithdrawReq{ShopId: shop, BizNo: "withdraw-blocked", AmountCents: 200}); !errs.Is(err, errs.Business("SHOP_FROZEN", "")) {
		t.Fatalf("主库冻结后不得新增提现：%v", err)
	}
	if _, err := f.s.DecideWithdrawal(ctx, decisions[1]); !errs.Is(err, errs.Business("SHOP_FROZEN", "")) {
		t.Fatalf("主库冻结后不得新增审批：%v", err)
	}
	resp, err = f.s.Withdraw(ctx, approvedReq)
	mustApplied(t, resp, err, false, "冻结后重放原提现")
	if row, err := f.s.DecideWithdrawal(ctx, decisions[0]); err != nil || row.GetStatus() != "approved" {
		t.Fatalf("冻结后重放原审批：%v / %v", row, err)
	}
	if balance(t, f, ownerMerchant, shop, accMerchantFrozen) != 1000 || balance(t, f, ownerMerchant, shop, accMerchantAvail) != 4000 {
		t.Fatal("冻结拦截及重放不得变更余额")
	}
	reject := *decisions[1]
	reject.Decision, reject.ReviewRequestId, reject.RejectReason = "reject", uuid.NewString(), new("冻结店铺待核对")
	if row, err := f.s.DecideWithdrawal(ctx, &reject); err != nil || row.GetStatus() != "rejected" {
		t.Fatalf("冻结后可驳回原单：%v / %v", row, err)
	}
	if balance(t, f, ownerMerchant, shop, accMerchantFrozen) != 600 || balance(t, f, ownerMerchant, shop, accMerchantAvail) != 4400 {
		t.Fatal("仅驳回金额应退回，已审批款项仍冻结")
	}
}
