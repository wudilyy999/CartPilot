package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

func TestJournalBusinessKeyConcurrentMySQL(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	paid(t, f, "concurrent-funding", 3000)
	a := &settlement.EntryInput{
		DebitOwnerType: ownerPlatform, DebitType: accPaidClearing,
		CreditOwnerType: ownerPlatform, CreditType: accPlatformComm, AmountCents: 200,
	}
	b := &settlement.EntryInput{
		DebitOwnerType: ownerBuyer, DebitOwnerId: 701, DebitType: accRefundClearing,
		CreditOwnerType: ownerBuyer, CreditOwnerId: 701, CreditType: accPlatformComm, AmountCents: 200,
	}
	resp, err := f.s.PostEntries(ctx, &settlement.PostEntriesReq{
		BizType: "manual", BizNo: "fund-other-account",
		Entries: []*settlement.EntryInput{{DebitOwnerType: a.DebitOwnerType, DebitType: a.DebitType,
			CreditOwnerType: b.DebitOwnerType, CreditOwnerId: b.DebitOwnerId, CreditType: b.DebitType, AmountCents: 1000}},
	})
	mustApplied(t, resp, err, true, "给独立账户入金")

	holdA := func() *sql.Tx {
		t.Helper()
		tx, err := f.s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
				t.Error(err)
			}
		})
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM account
WHERE owner_type=? AND owner_id=? AND type=? FOR UPDATE`, a.DebitOwnerType, a.DebitOwnerId, a.DebitType).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return tx
	}
	type result struct {
		resp *settlement.PostEntriesResp
		err  error
	}
	start := func(biz string, list ...*settlement.EntryInput) <-chan result {
		out := make(chan result, 1)
		go func() {
			resp, err := f.s.PostEntries(ctx, &settlement.PostEntriesReq{BizType: "manual", BizNo: biz, Entries: list})
			out <- result{resp, err}
		}()
		return out
	}
	const contended = "contended-journal"
	block := holdA()
	first := start(contended, a)
	waitForSettlementLockWaits(t, f.s.db, "account", 1)
	replay1, replay2 := start(contended, a), start(contended, a)
	conflict := start(contended, b)
	// 同载荷和无共同账户的异载荷都必须等待同一个期刊批次唯一键。
	waitForSettlementLockWaits(t, f.s.db, "journal_batch", 3)
	if err := block.Commit(); err != nil {
		t.Fatal(err)
	}
	got := <-first
	mustApplied(t, got.resp, got.err, true, "原业务入账")
	for _, replay := range []<-chan result{replay1, replay2} {
		got := <-replay
		mustApplied(t, got.resp, got.err, false, "并行重放")
	}
	if got := <-conflict; !errs.Is(got.err, errs.Business("PAYLOAD_MISMATCH", "")) {
		t.Fatalf("无共同账户的异载荷应冲突：%v", got.err)
	}
	var count, amount int64
	if err := f.s.db.QueryRowContext(ctx, `SELECT COUNT(*), SUM(amount_cents) FROM journal_entry
WHERE biz_type='manual' AND biz_no=?`, contended).Scan(&count, &amount); err != nil || count != 1 || amount != 200 {
		t.Fatalf("原业务分录 = %d 条 %d 分，错误 %v", count, amount, err)
	}
	t.Log("两个同内容重放均 Applied=false，无共同账户的异载荷返回 PAYLOAD_MISMATCH，只记一笔 200 分")

	// 原事务先写第一条借贷，第二条余额不足。等待者接管同一个业务号，原借贷和占位一并回滚。
	const aborted = "aborted-journal"
	block = holdA()
	empty := &settlement.EntryInput{
		DebitOwnerType: ownerBuyer, DebitOwnerId: 702, DebitType: accRefundClearing,
		CreditOwnerType: ownerBuyer, CreditOwnerId: 702, CreditType: accPlatformComm, AmountCents: 200,
	}
	first = start(aborted, a, empty)
	waitForSettlementLockWaits(t, f.s.db, "account", 1)
	const deadlockCount = `SELECT COUNT FROM information_schema.innodb_metrics WHERE NAME='lock_deadlocks'`
	var deadlocksBefore int64
	if err := f.s.db.QueryRowContext(ctx, deadlockCount).Scan(&deadlocksBefore); err != nil {
		t.Fatal(err)
	}
	waiters := []<-chan result{start(aborted, b), start(aborted, b), start(aborted, b)}
	waitForSettlementLockWaits(t, f.s.db, "journal_batch", len(waiters))
	if err := block.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := <-first; !errs.Is(got.err, errs.Business("INSUFFICIENT_BALANCE", "")) {
		t.Fatalf("第一笔事务应回滚：%v", got.err)
	}
	var applied, deadlocksAfter int64
	for _, waiter := range waiters {
		got := <-waiter
		if got.err != nil {
			t.Fatalf("回滚后等待者应得到已提交结果：%v", got.err)
		}
		if got.resp.GetApplied() {
			applied++
		}
	}
	if applied != 1 {
		t.Fatalf("三位等待者中应只有一位入账，实际 %d", applied)
	}
	if err := f.s.db.QueryRowContext(ctx, deadlockCount).Scan(&deadlocksAfter); err != nil || deadlocksAfter <= deadlocksBefore {
		t.Fatalf("MySQL 未记录真实死锁：前 %d，后 %d，错误 %v", deadlocksBefore, deadlocksAfter, err)
	}
	var fingerprint string
	if err := f.s.db.QueryRowContext(ctx, `SELECT fingerprint FROM journal_batch WHERE biz_type='manual' AND biz_no=?`,
		aborted).Scan(&fingerprint); err != nil {
		t.Fatal(err)
	}
	if want := entriesFingerprint([]entry{{
		debit: accountRef{ownerBuyer, 701, accRefundClearing}, credit: accountRef{ownerBuyer, 701, accPlatformComm}, amount: 200,
	}}); fingerprint != want {
		t.Fatalf("等待者的指纹没有覆盖回滚占位：%s", fingerprint)
	}
	if pay, comm, other := balance(t, f, ownerPlatform, 0, accPaidClearing), balance(t, f, ownerPlatform, 0, accPlatformComm),
		balance(t, f, ownerBuyer, 701, accRefundClearing); pay != 1800 || comm != 200 || other != 800 {
		t.Fatalf("并发回滚后余额：平台收款 %d，佣金 %d，另一资金账户 %d", pay, comm, other)
	}
	if err := f.s.db.QueryRowContext(ctx, `SELECT COUNT(*), SUM(amount_cents) FROM journal_entry
WHERE biz_type='manual' AND biz_no=?`, aborted).Scan(&count, &amount); err != nil || count != 1 || amount != 200 {
		t.Fatalf("回滚重放后的分录 = %d 条 %d 分，错误 %v", count, amount, err)
	}
	t.Logf("原事务回滚，InnoDB 记录 %d 次死锁，三个等待者中一次入账、两次幂等，共一笔 200 分", deadlocksAfter-deadlocksBefore)

	// 造一个来自另一业务号的主键冲突，确认数据库的唯一键错误会原样传出。
	var batchID int64
	if err := f.s.db.QueryRowContext(ctx, `SELECT id FROM journal_batch WHERE biz_type='manual' AND biz_no=?`, contended).Scan(&batchID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(ctx, fmt.Sprintf(`CREATE TRIGGER journal_test_duplicate BEFORE INSERT ON journal_batch
FOR EACH ROW SET NEW.id=%d`, batchID)); err != nil {
		t.Fatal(err)
	}
	if got := <-start("another-business-no", a); !store.IsDuplicate(got.err) || !errors.Is(got.err, sql.ErrNoRows) {
		t.Fatalf("不同业务号的主键冲突必须保留唯一键错误：%v", got.err)
	}
	t.Log("不同业务号的主键冲突保留 MySQL 1062")
}

func TestLedgerTxDeadlockExhaustionIsKnownRollback(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	attempts := 0
	err := f.s.ledgerTx(ctx, func(tx *sql.Tx) error {
		attempts++
		if _, err := tx.ExecContext(ctx, `INSERT INTO order_ledger (order_no,shop_id,created_at,updated_at)
VALUES ('rollback-probe',73,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `SIGNAL SQLSTATE '40001' SET MYSQL_ERRNO=1213, MESSAGE_TEXT='test deadlock'`)
		return err
	})
	if attempts != 4 || !errs.Is(err, errs.AccountingBusy) {
		t.Fatalf("四次确认回滚应可原键重试：尝试 %d，错误 %v", attempts, err)
	}
	var count int
	if err := f.s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM order_ledger WHERE order_no='rollback-probe'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("已回滚的写入不能在库中可见：%d，%v", count, err)
	}
}
