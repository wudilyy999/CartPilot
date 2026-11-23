package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func dbName(t *testing.T, db *sql.DB) string {
	t.Helper()
	var name string
	if err := db.QueryRowContext(t.Context(), "SELECT DATABASE()").Scan(&name); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestCycleMySQLAuthority(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	merchant := testkit.MySQL(t, "../../../merchant/migrations")
	order := testkit.MySQL(t, "../../../order/migrations")
	aftersale := testkit.MySQL(t, "../../../aftersale/migrations")
	payment := testkit.MySQL(t, "../../../payment/migrations")
	sources := cycleSchemas{dbName(t, merchant), dbName(t, order), dbName(t, aftersale), dbName(t, payment)}

	const shop = 71
	cutoff, err := f.s.settlementCutoff(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.GenerateSettlementCycle(ctx, &settlement.CycleShopReq{ShopId: shop}); !errs.Is(err, cycleUnavailable) {
		t.Fatalf("未启用时生成：%v", err)
	}
	if err := f.s.enableSettlementCycles(ctx, sources); err != nil {
		t.Fatal(err)
	}
	applyWithdrawalShopEvent(t, f, shop, 1, "merchant.approved")
	if _, err := merchant.ExecContext(ctx, `INSERT INTO shop (id,application_id,name,status,state_version,created_at,updated_at)
VALUES (71,71,'fixture','frozen',2,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.GenerateSettlementCycle(ctx, &settlement.CycleShopReq{ShopId: shop}); !errs.Is(err, errs.Business("SHOP_FROZEN", "")) {
		t.Fatalf("本地投影仍营业、主库已冻结时生成：%v", err)
	}
	if _, err := merchant.ExecContext(ctx, "UPDATE shop SET status='active', state_version=3 WHERE id=71"); err != nil {
		t.Fatal(err)
	}
	addOrder := func(at time.Time) (string, string, string) {
		t.Helper()
		id, err := f.s.ids.Next()
		if err != nil {
			t.Fatal(err)
		}
		no, trade, pay := idgen.BizNo('O', id, 0), idgen.BizNo('T', id, 0), idgen.BizNo('P', id, 0)
		if _, err := order.ExecContext(ctx, `INSERT INTO shop_order_00
(order_no,trade_no,buyer_id,shop_id,status,item_cents,pay_cents,receiver,completed_at,created_at) VALUES (?,?,64,?,'completed',1000,1000,JSON_OBJECT(),?,?)`, no, trade, shop, at, at); err != nil {
			t.Fatal(err)
		}
		if _, err := payment.ExecContext(ctx, `INSERT INTO payment
(payment_no,trade_no,buyer_id,channel,amount_cents,status,channel_txn_no,paid_at,created_at,updated_at)
VALUES (?, ?, 64, 'mock', 1000, 'succeeded', ?, ?, ?, ?)`, pay, trade, "txn-"+pay, at, at, at); err != nil {
			t.Fatal(err)
		}
		cycleOrderCredit(t, f, shop, no, 1000, 0, 0)
		return no, trade, pay
	}
	mature := cutoff.Add(-cycleWindow - time.Millisecond)
	withoutAS, firstTrade, firstPay := addOrder(mature)
	reopened, reopenedTrade, _ := addOrder(mature)
	active, activeTrade, _ := addOrder(mature)
	orphan, orphanTrade, orphanPay := addOrder(mature)
	refunded, refundedTrade, refundedPay := addOrder(mature)
	appealable, appealableTrade, _ := addOrder(mature)
	young, _, _ := addOrder(cutoff.Add(-8 * 24 * time.Hour))

	const createCase = `INSERT INTO %s.aftersale
(as_no,order_no,trade_no,order_item_id,buyer_id,shop_id,type,status,quantity,amount_cents,active_slot,deadline_at,created_at,updated_at)
VALUES (?,?,?,?,64,71,'refund_only',?,1,200,1,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))`
	asQuery := fmt.Sprintf(createCase, sources.aftersale)
	for _, row := range [][]any{
		{"fixture-active", active, activeTrade, 2, "requested"},
		{"fixture-refunded", refunded, refundedTrade, 3, "refunded"},
		{"fixture-appealable", appealable, appealableTrade, 5, "rejected"},
	} {
		if _, err := f.s.db.ExecContext(ctx, asQuery, row...); err != nil {
			t.Fatal(err)
		}
	}
	const createRefund = `INSERT INTO %s.refund
(refund_no,payment_no,trade_no,aftersale_no,amount_cents,status,channel_refund_no,created_at)
VALUES (?,?,?,?,200,'succeeded','fixture',UTC_TIMESTAMP(3))`
	refundQuery := fmt.Sprintf(createRefund, sources.payment)
	for _, row := range [][]any{
		{"RFunknown", orphanPay, orphanTrade, "unknown"},
		{"RFfixture-refunded", refundedPay, refundedTrade, "fixture-refunded"},
	} {
		if _, err := f.s.db.ExecContext(ctx, refundQuery, row...); err != nil {
			t.Fatal(err)
		}
	}
	refund := &settlement.AftersaleRefundReq{AsNo: "fixture-refunded", OrderNo: refunded, ShopId: shop, AmountCents: 200}
	if _, err := f.s.FreezeAftersaleRefund(ctx, refund); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.PostAftersaleRefund(ctx, refund); err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for range 2 {
		if err := f.s.RunSettlementCycles(ctx, logger); err != nil {
			t.Fatal(err)
		}
	}
	batch, err := f.s.GenerateSettlementCycle(ctx, &settlement.CycleShopReq{ShopId: shop})
	if err != nil || batch.GetStatus() != cyclePending || batch.GetAmountCents() != 2800 {
		t.Fatalf("成熟批次：%v, %v", batch, err)
	}
	list, err := f.s.ListSettlementCycles(ctx, &settlement.SettlementCyclesReq{Page: 1, PageSize: 10, ShopId: new(int64(shop))})
	if err != nil || list.GetTotal() != 1 || len(list.GetItems()) != 1 || list.GetItems()[0].GetId() != batch.GetId() {
		t.Fatalf("调度、重跑与手工生成应只有一个批次：%v, %v", list, err)
	}
	req := &settlement.CycleDetailReq{Id: batch.GetId(), ShopId: shop, PageSize: 2}
	held := make(map[string]string)
	for {
		page, err := f.s.GetSettlementCycle(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.GetItems() {
			held[item.GetOrderNo()] = item.GetHoldReason()
		}
		req.AfterOrderNo = page.NextOrderNo
		if req.AfterOrderNo == nil {
			break
		}
	}
	if len(held) != 6 || held[active] != "active_aftersale" || held[orphan] != "unverified_aftersale" ||
		held[appealable] != "appealable_aftersale" {
		t.Fatalf("售后、退款及分页：%v", held)
	}
	if _, found := held[young]; found {
		t.Fatal("订单已完成 8 天，仍在买家申请期内")
	}
	req.ShopId++
	if _, err := f.s.GetSettlementCycle(ctx, req); !errs.Is(err, errs.NotFound) {
		t.Fatalf("跨店读取批次：%v", err)
	}
	if _, err := f.s.db.ExecContext(ctx, asQuery, "fixture-reopened", reopened, reopenedTrade, 1, "rejected"); err != nil {
		t.Fatal(err)
	}
	review := &settlement.CycleDecisionReq{Id: batch.GetId(), ShopId: shop, Decision: "approve", ReviewRequestId: uuid.NewString(), ReviewerId: 7}
	if _, err := f.s.DecideSettlementCycle(ctx, review); !errs.Is(err, errs.Business("CYCLE_SNAPSHOT_CHANGED", "")) {
		t.Fatalf("生成后存在可介入的拒绝单：%v", err)
	}
	if _, err := aftersale.ExecContext(ctx, "UPDATE aftersale SET status='escalated' WHERE as_no='fixture-reopened'"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DecideSettlementCycle(ctx, review); !errs.Is(err, errs.Business("CYCLE_SNAPSHOT_CHANGED", "")) {
		t.Fatalf("生成后重新激活：%v", err)
	}
	requireCyclePosting(t, f, review.ReviewRequestId, 0, 0)
	if _, err := aftersale.ExecContext(ctx, "UPDATE aftersale SET status='closed' WHERE as_no='fixture-reopened'"); err != nil {
		t.Fatal(err)
	}

	f.s.cyclesPaused = true
	if _, err := f.s.GenerateSettlementCycle(ctx, &settlement.CycleShopReq{ShopId: shop}); !errs.Is(err, cyclePaused) {
		t.Fatalf("暂停时手工生成：%v", err)
	}
	if err := f.s.RunSettlementCycles(ctx, logger); !errs.Is(err, cyclePaused) {
		t.Fatalf("暂停时调度：%v", err)
	}
	if _, err := f.s.DecideSettlementCycle(ctx, review); !errs.Is(err, cyclePaused) {
		t.Fatalf("暂停时新审批：%v", err)
	}
	requireCyclePosting(t, f, review.ReviewRequestId, 0, 0)
	f.s.cyclesPaused = false

	locked, release := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	base := f.s.cycleWriter(ctx, shop)
	paused := func(run func(*sql.Tx, CycleLookup) error) error {
		return base(func(tx *sql.Tx, lookup CycleLookup) error {
			return run(tx, func(ctx context.Context, nos []string) (map[string]CycleOrderFacts, error) {
				facts, err := lookup(ctx, nos)
				close(locked)
				<-release
				return facts, err
			})
		})
	}
	result := make(chan error, 1)
	go func() {
		_, err := f.s.reviewCycle(ctx, paused, CycleReview{ID: review.Id, ShopID: shop, ReviewerID: 7, RequestID: review.ReviewRequestId, Approve: true})
		result <- err
	}()
	select {
	case <-locked:
	case err := <-result:
		t.Fatalf("未取得权威锁：%v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("取得权威锁超时")
	}
	conn, err := f.s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "SET SESSION innodb_lock_wait_timeout=1"); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []struct {
		name, query string
		args        []any
	}{
		{"店铺冻结", "UPDATE " + sources.merchant + ".shop SET status='frozen' WHERE id=71", nil},
		{"首张售后", asQuery, []any{"fixture-new", withoutAS, firstTrade, 4, "requested"}},
		{"已纳入审批的售后行写入", "UPDATE " + sources.aftersale + ".aftersale SET status='escalated' WHERE as_no='fixture-reopened'", nil},
		{"新退款", refundQuery, []any{"RFnew", firstPay, firstTrade, "new"}},
	} {
		_, err := conn.ExecContext(ctx, statement.query, statement.args...)
		var dbErr *mysql.MySQLError
		if !errors.As(err, &dbErr) || dbErr.Number != 1205 {
			t.Fatalf("%s 应被结算事务锁住：%v", statement.name, err)
		}
		t.Logf("%s：并发写入等待超时（1205）", statement.name)
	}
	finish()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	requireCycleBalances(t, f, shop, 4000, 2800)
	requireCyclePosting(t, f, review.ReviewRequestId, 1, 2800)
	if _, err := merchant.ExecContext(ctx, "UPDATE shop SET status='frozen',state_version=4 WHERE id=71"); err != nil {
		t.Fatal(err)
	}
	f.s.cyclesPaused = true
	got, err := f.s.DecideSettlementCycle(ctx, review)
	if err != nil || got.GetStatus() != cycleApproved {
		t.Fatalf("暂停期间、店铺冻结后仍可按原号取回审批：%v, %v", got, err)
	}
	refund = &settlement.AftersaleRefundReq{AsNo: "fixture-new", OrderNo: withoutAS, ShopId: shop, AmountCents: 200}
	if _, err := f.s.db.ExecContext(ctx, asQuery, "fixture-new", withoutAS, firstTrade, 4, "refunding"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.FreezeAftersaleRefund(ctx, refund); err != nil {
		t.Fatal(err)
	}
	requireCycleBalances(t, f, shop, 4000, 2600)
	got, err = f.s.GetSettlementCycleByReview(ctx, &settlement.CycleReviewReq{ReviewRequestId: review.ReviewRequestId})
	if err != nil || got.GetId() != review.Id {
		t.Fatalf("按审核原请求查询：%v, %v", got, err)
	}

	// 另一个店铺的旧流水导致该店在当前窗口生成失败，调度须报告失败且留待下轮。
	f.s.cyclesPaused = false
	applyWithdrawalShopEvent(t, f, 72, 1, "merchant.approved")
	if _, err := merchant.ExecContext(ctx, `INSERT INTO shop (id,application_id,name,status,state_version,created_at,updated_at)
VALUES (72,72,'legacy','active',1,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))`); err != nil {
		t.Fatal(err)
	}
	cycleOrderCredit(t, f, 72, "legacy", 100, 0, 0)
	if _, err := seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: 72, BizNo: "legacy", AmountCents: 100}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.RunSettlementCycles(ctx, logger); err == nil || !strings.Contains(err.Error(), "生成 0 家，失败 1 家") {
		t.Fatalf("调度应报告失败店铺：%v", err)
	}
}

func TestCurrentCycleCutoff(t *testing.T) {
	at := time.Date(2026, 11, 18, 3, 0, 0, 0, shanghai)
	for _, tc := range []struct{ now, want time.Time }{
		{at.Add(-time.Millisecond), at.AddDate(0, 0, -1)},
		{at, at},
		{at.Add(time.Millisecond), at},
	} {
		if got := currentCycleCutoff(tc.now); !got.Equal(tc.want) {
			t.Fatalf("结算窗口 %v：%v，预期 %v", tc.now, got, tc.want)
		}
	}
}
