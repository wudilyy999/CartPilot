package service

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockpayout"
	"github.com/google/uuid"
)

// 同一个临时 MySQL 中使用独立的商家、结算和通道库，经实际 HTTP 端点和签名协议验收。
func TestWithdrawalPayoutMySQL(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	db := testkit.MySQL(t, "../../../../cmd/paymock/migrations")
	merchant := testkit.MySQL(t)
	if _, err := merchant.ExecContext(ctx, `CREATE TABLE shop (id BIGINT PRIMARY KEY, status VARCHAR(16), state_version BIGINT);
INSERT INTO shop VALUES (5,'active',1),(6,'active',1)`); err != nil {
		t.Fatal(err)
	}
	public, signer, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := []byte(strings.Repeat("p", 32))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ch := &mockpayout.Channel{DB: db, MerchantSchema: dbName(t, merchant), Key: key, Signer: signer, DeclineShop: 6, Log: log}
	mux := http.NewServeMux()
	for _, method := range []string{"GET", "POST"} {
		mux.Handle(method+" "+mockpayout.Path+"{id}", ch)
	}
	var submits atomic.Int32
	var failLookup atomic.Bool
	channelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && failLookup.Load() {
			w.WriteHeader(503)
			return
		}
		if r.Method == "POST" {
			submits.Add(1)
		}
		mux.ServeHTTP(w, r)
	}))
	defer channelHTTP.Close()
	p := Payouts{Settlement: f.s, Log: log, Channel: &mockpayout.Client{Base: channelHTTP.URL, Public: public, Key: key}}
	var drop atomic.Bool
	notifyHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if drop.Load() {
			w.WriteHeader(503)
			return
		}
		p.Notify(w, r)
	}))
	defer notifyHTTP.Close()
	ch.CallbackURL = notifyHTTP.URL + mockpayout.NotifyPath
	var decisions []*settlement.WithdrawalDecisionReq
	for _, shop := range []int64{5, 6} {
		applyWithdrawalShopEvent(t, f, shop, 1, "merchant.approved")
		biz := fmt.Sprint("payout-", shop)
		cycleOrderCredit(t, f, shop, biz, 5000, 0, 0)
		resp, err := seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: shop, BizNo: biz, AmountCents: 5000})
		mustApplied(t, resp, err, true, "释放余额")
		req := &settlement.WithdrawReq{ShopId: shop, BizNo: biz, AmountCents: 700}
		resp, err = f.s.Withdraw(ctx, req)
		mustApplied(t, resp, err, true, "申请提现")
		row, err := f.s.GetWithdrawalByRequest(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		decision := &settlement.WithdrawalDecisionReq{ShopId: shop, Id: row.Id, Decision: "approve", ReviewerId: 9, ReviewRequestId: uuid.NewString()}
		if _, err := f.s.DecideWithdrawal(ctx, decision); err != nil {
			t.Fatal(err)
		}
		decisions = append(decisions, decision)
	}
	id := decisions[0].Id
	applyWithdrawalShopEvent(t, f, 5, 2, "merchant.frozen")
	if err := p.dispatch(ctx, id); err == nil || submits.Load() != 0 {
		t.Fatalf("冻结店铺不应首次发款: %v", err)
	}
	applyWithdrawalShopEvent(t, f, 5, 3, "merchant.unfrozen")
	failLookup.Store(true)
	if err := p.dispatch(ctx, id); err == nil {
		t.Fatal("首次查单应失败")
	}
	applyWithdrawalShopEvent(t, f, 5, 4, "merchant.frozen")
	failLookup.Store(false)
	if err := p.dispatch(ctx, id); err == nil || submits.Load() != 0 {
		t.Fatalf("恢复查无流水、店铺已冻结，仍提交了打款：%v", err)
	}
	fresh, err := p.Channel.Lookup(ctx, id)
	if err != nil || fresh != nil {
		t.Fatalf("不应有通道流水：%v / %v", fresh, err)
	}
	applyWithdrawalShopEvent(t, f, 5, 5, "merchant.unfrozen")
	drop.Store(true)
	// 用未提交的同号行暂停首次 INSERT，观测冻结事务确实在等商家行锁后才放行。
	blocker, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.ExecContext(ctx, `INSERT INTO payout VALUES (?,5,700,?,'paid',UTC_TIMESTAMP(3))`, id, decisions[0].ReviewRequestId); err != nil {
		t.Fatal(err)
	}
	dispatched := make(chan error, 1)
	go func() { dispatched <- p.dispatch(ctx, id) }()
	waitForSettlementLockWaits(t, db, "payout", 1)
	freeze := make(chan error, 1)
	go func() {
		_, err := merchant.ExecContext(ctx, "UPDATE shop SET status='frozen',state_version=2 WHERE id=5")
		freeze <- err
	}()
	waitForSettlementLockWaits(t, merchant, "shop", 1)
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-freeze; err != nil {
		t.Fatal(err)
	}
	if err := <-dispatched; err == nil {
		t.Fatal("通道已落库但回调不可达，应返回待查")
	}
	fact, err := p.Channel.Lookup(ctx, id)
	if err != nil || fact == nil || fact.Status != "paid" {
		t.Fatalf("通道原单 %v / %v", fact, err)
	}
	checkReview := func(decision *settlement.WithdrawalDecisionReq, status string) {
		t.Helper()
		result, err := f.s.DecideWithdrawal(ctx, decision)
		if err != nil || result.Status != status {
			t.Fatalf("原审核重放 %s: %v / %v", status, result, err)
		}
	}
	checkReview(decisions[0], "paying")
	if balance(t, f, ownerMerchant, 5, accMerchantFrozen) != 700 {
		t.Fatal("确认前应保持冻结")
	}
	drop.Store(false)
	callback := func(fact mockpayout.Fact, valid bool) int {
		t.Helper()
		body, err := json.Marshal(fact)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", mockpayout.NotifyPath, bytes.NewReader(body))
		if valid {
			r.Header.Set(mockchannel.SignatureHeader, hex.EncodeToString(ed25519.Sign(signer, mockpayout.NotifyMessage(body))))
		}
		out := httptest.NewRecorder()
		p.Notify(out, r)
		return out.Code
	}
	if code := callback(*fact, false); code != 403 {
		t.Fatalf("无签名回执 %d", code)
	}
	for _, change := range []func(*mockpayout.Fact){
		func(f *mockpayout.Fact) { f.Amount++ },
		func(f *mockpayout.Fact) { f.Status = "failed" },
		func(f *mockpayout.Fact) { f.Shop++ },
		func(f *mockpayout.Fact) { f.Review = uuid.NewString() },
	} {
		changed := *fact
		change(&changed)
		if code := callback(changed, true); code != 409 {
			t.Fatalf("已签名但与通道原单冲突 %d", code)
		}
	}
	// 即使通道确有流水，也必须与本地审核原单逐字段相符。
	if _, err := db.ExecContext(ctx, "UPDATE payout SET amount_cents=amount_cents+1 WHERE withdrawal_id=?", id); err != nil {
		t.Fatal(err)
	}
	wrong := *fact
	wrong.Amount++
	if code := callback(wrong, true); code != 409 {
		t.Fatalf("通道与本地原单金额冲突 %d", code)
	}
	if _, err := db.ExecContext(ctx, "UPDATE payout SET amount_cents=? WHERE withdrawal_id=?", fact.Amount, id); err != nil {
		t.Fatal(err)
	}
	changed := fact.Order
	changed.Amount++
	if err := p.Channel.Submit(ctx, changed); err == nil {
		t.Fatal("拒绝同号异额指令")
	}
	other := *p.Channel
	other.Key = []byte("invalid")
	if err := other.Submit(ctx, fact.Order); err == nil {
		t.Fatal("拒绝非打款密钥")
	}
	applyWithdrawalShopEvent(t, f, 5, 6, "merchant.frozen")
	// 制造结算事务末端的错误，确认已经执行的账户更新和分录也一起回滚。
	if _, err := f.s.db.ExecContext(ctx, `CREATE TRIGGER reject_terminal BEFORE UPDATE ON withdrawal FOR EACH ROW
	BEGIN IF NEW.status='paid' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test terminal failure'; END IF; END`); err != nil {
		t.Fatal(err)
	}
	if code := callback(*fact, true); code == 204 {
		t.Fatal("本地事务失败不能确认回执")
	}
	checkReview(decisions[0], "paying")
	var journalCount int
	if err := f.s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM journal_batch WHERE biz_type='payout' AND biz_no=?", fmt.Sprint(id)).Scan(&journalCount); err != nil || journalCount != 0 {
		t.Fatalf("分录批次应回滚 %d / %v", journalCount, err)
	}
	if balance(t, f, ownerMerchant, 5, accMerchantFrozen) != 700 {
		t.Fatal("回滚应保留冻结余额")
	}
	if _, err := f.s.db.ExecContext(ctx, "DROP TRIGGER reject_terminal"); err != nil {
		t.Fatal(err)
	}
	before := submits.Load()
	if err := p.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if submits.Load() != before+1 {
		t.Fatal("恢复只需查询已打款单，第二家店单独发起一次")
	}
	checkReview(decisions[0], "paid")
	checkReview(decisions[1], "failed")
	t.Log("回调中断及本地事务末端失败均保持冻结，恢复首单未再发款")
	results := make(chan int, 4)
	for range 4 {
		go func() { results <- callback(*fact, true) }()
	}
	for range 4 {
		if code := <-results; code != 204 {
			t.Fatalf("重复回执 %d", code)
		}
	}
	if err := p.Channel.Submit(ctx, fact.Order); err != nil {
		t.Fatalf("原指令重投 %v", err)
	}
	if err := p.Run(ctx); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		shop   int64
		status string
		avail  int64
	}{{5, "paid", 4300}, {6, "failed", 5000}} {
		rows, err := f.s.ListShopWithdrawals(ctx, &settlement.ShopWithdrawalsReq{ShopId: item.shop, Page: 1, PageSize: 10})
		if err != nil || len(rows.Items) != 1 || rows.Items[0].Status != item.status {
			t.Fatalf("商家提现终态 %v / %v", rows, err)
		}
		rowsOps, err := f.s.ListOpsWithdrawals(ctx, &settlement.OpsWithdrawalsReq{Status: &item.status, Page: 1, PageSize: 10})
		if err != nil || len(rowsOps.Items) != 1 || rowsOps.Items[0].ShopId != item.shop {
			t.Fatalf("运营终态筛选 %v / %v", rowsOps, err)
		}
		if balance(t, f, ownerMerchant, item.shop, accMerchantFrozen) != 0 || balance(t, f, ownerMerchant, item.shop, accMerchantAvail) != item.avail {
			t.Fatal("商家最终余额不符")
		}
	}
	if balance(t, f, ownerPlatform, 0, accPayoutClearing) != 700 {
		t.Fatal("打款清算余额错误")
	}
	source, err := os.ReadFile("../../../../scripts/ops/reconcile_payouts.sql")
	if err != nil {
		t.Fatal(err)
	}
	query := strings.NewReplacer("paymock_db", dbName(t, db), "settlement_db", dbName(t, f.s.db)).Replace(string(source))
	reconcile := func(want ...string) {
		t.Helper()
		rows, err := f.s.db.QueryContext(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var issue, ref string
			if err := rows.Scan(&issue, &ref); err != nil {
				t.Fatal(err)
			}
			got = append(got, issue)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("对账差异 %v, want %v", got, want)
		}
	}
	reconcile()
	// 即使第 0 条仍完全匹配，也应找到多余分录；无提现原单的冻结也须报告。
	for seq, no := range []string{"payout-5", "orphan-freeze"} {
		_, err := f.s.db.ExecContext(ctx, `INSERT INTO journal_entry SELECT ?,biz_type,?,?,debit_account,credit_account,amount_cents,created_at
 FROM journal_entry WHERE biz_type='withdrawal' AND biz_no='payout-5' AND entry_seq=0`, -1-seq, no, 1-seq)
		if err != nil {
			t.Fatal(err)
		}
	}
	reconcile("unexpected_freeze_posting", "unexpected_freeze_posting", "account_balance_mismatch", "account_balance_mismatch")
	if _, err := f.s.db.ExecContext(ctx, "DELETE FROM journal_entry WHERE id IN (-1,-2)"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(ctx, "UPDATE journal_entry SET debit_account=credit_account, amount_cents=1 WHERE biz_type='withdrawal' AND biz_no='payout-5'"); err != nil {
		t.Fatal(err)
	}
	reconcile("freeze_posting_mismatch", "account_balance_mismatch", "account_balance_mismatch")
	if _, err := f.s.db.ExecContext(ctx, `UPDATE journal_entry SET debit_account=(SELECT id FROM account WHERE type='merchant_available' AND owner_id=5),amount_cents=700 WHERE biz_type='withdrawal' AND biz_no='payout-5'`); err != nil {
		t.Fatal(err)
	}
	reconcile()
	t.Log("两笔各 700 分：成功单冻结清零、清算增加 700；失败单冻结清零、可提现恢复 5000。跨库对账 0 条差异。")
	if _, err := db.ExecContext(ctx, "UPDATE payout SET amount_cents=amount_cents+1 WHERE withdrawal_id=?", id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(ctx, "UPDATE account SET balance_cents=balance_cents+1 WHERE type='payout_clearing'"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(ctx, "UPDATE journal_entry SET biz_type='unclassified' WHERE biz_type='payout'"); err != nil {
		t.Fatal(err)
	}
	reconcile("account_balance_mismatch", "channel_or_receipt_mismatch", "missing_posting")
}

// 隔离库中暂停一条已完整收取的 HTTP 打款指令，直到调用方先失联、商家冻结提交。
// 此时投递同一指令不能产生首笔通道流水，已有流水的冻结后对账由上一测试覆盖。
func TestDelayedFirstPayoutAfterFreeze(t *testing.T) {
	f := newFixture(t)
	db := testkit.MySQL(t, "../../../../cmd/paymock/migrations")
	merchant := testkit.MySQL(t)
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	if _, err := merchant.Exec("CREATE TABLE shop (id BIGINT PRIMARY KEY, status VARCHAR(16), state_version BIGINT); INSERT INTO shop VALUES (5,'active',1)"); err != nil {
		t.Fatal(err)
	}
	f.s.cycleSources = &cycleSchemas{merchant: dbName(t, merchant)}
	applyWithdrawalShopEvent(t, f, 5, 1, "merchant.approved")
	cycleOrderCredit(t, f, 5, "delay", 5000, 0, 0)
	resp, err := seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: 5, BizNo: "delay", AmountCents: 5000})
	mustApplied(t, resp, err, true, "释放余额")
	req := &settlement.WithdrawReq{ShopId: 5, BizNo: "delay", AmountCents: 700}
	resp, err = f.s.Withdraw(ctx, req)
	mustApplied(t, resp, err, true, "申请提现")
	row, err := f.s.GetWithdrawalByRequest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DecideWithdrawal(ctx, &settlement.WithdrawalDecisionReq{ShopId: 5, Id: row.Id, Decision: "approve", ReviewerId: 9, ReviewRequestId: uuid.NewString()}); err != nil {
		t.Fatal(err)
	}

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	key := []byte(strings.Repeat("p", 32))
	p := Payouts{Settlement: f.s, Log: log, Channel: &mockpayout.Client{Key: key, Public: pub}}
	var callbacks atomic.Int32
	callback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callbacks.Add(1)
		p.Notify(w, r)
	}))
	defer callback.Close()
	channel := &mockpayout.Channel{DB: db, MerchantSchema: dbName(t, merchant), Key: key, Signer: priv, Log: log, CallbackURL: callback.URL}
	mux := http.NewServeMux()
	mux.Handle(mockpayout.Path+"{id}", channel)
	received, deliver := make(chan struct{}), make(chan struct{})
	handled := make(chan int, 1)
	var delayed atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && delayed.CompareAndSwap(false, true) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("读取已发指令: %v", err)
				return
			}
			r = r.Clone(ctx) // 中间层已经收齐指令，客户端断开后仍可送达。
			r.Body = io.NopCloser(bytes.NewReader(body))
			close(received)
			select {
			case <-deliver:
			case <-ctx.Done():
				return
			}
			out := httptest.NewRecorder()
			mux.ServeHTTP(out, r)
			handled <- out.Code
			w.WriteHeader(out.Code)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer proxy.Close()
	defer stop() // 失败提前退出时也要释放等待中的代理。
	p.Channel.Base = proxy.URL
	sender, disconnect := context.WithCancel(ctx)
	defer disconnect()
	done := make(chan error, 1)
	go func() { done <- p.dispatch(sender, row.Id) }()
	select {
	case <-received:
	case err := <-done:
		t.Fatalf("首次提交前退出: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	disconnect()
	if err := <-done; err == nil {
		t.Fatal("调用方应收到不确定结果")
	}
	if _, err := merchant.ExecContext(ctx, "UPDATE shop SET status='frozen',state_version=2 WHERE id=5"); err != nil {
		t.Fatal(err)
	}
	close(deliver)
	select {
	case status := <-handled:
		if status != http.StatusConflict {
			t.Fatalf("冻结先提交，通道应拒绝首次受理，HTTP %d", status)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	fact, err := p.Channel.Lookup(ctx, row.Id)
	if err != nil {
		t.Fatal(err)
	}
	if fact != nil {
		t.Fatalf("冻结提交后产生了首笔通道流水: status=%s amount=%d", fact.Status, fact.Amount)
	}
	if callbacks.Load() != 0 {
		t.Fatalf("通道拒绝首次受理却发送 %d 次回调", callbacks.Load())
	}
	row, err = f.s.GetWithdrawalByRequest(ctx, req)
	if err != nil || row.Status != "paying" {
		t.Fatalf("首次受理被阻止后，原申请应保持待核对: %v / %v", row, err)
	}
	if frozen := balance(t, f, ownerMerchant, 5, accMerchantFrozen); frozen != 700 {
		t.Fatalf("原申请应保留冻结 700 分，实际 %d", frozen)
	}

	if _, err := merchant.ExecContext(ctx, "UPDATE shop SET status='active',state_version=3 WHERE id=5"); err != nil {
		t.Fatal(err)
	}
	if err := p.dispatch(ctx, row.Id); err != nil {
		t.Fatal(err)
	}
	fact, err = p.Channel.Lookup(ctx, row.Id)
	if err != nil || fact == nil || fact.ID != row.Id || fact.Amount != 700 || fact.Status != "paid" {
		t.Fatalf("解冻后原单重试应产生签名流水: %v / %v", fact, err)
	}
	if callbacks.Load() != 1 || balance(t, f, ownerMerchant, 5, accMerchantFrozen) != 0 || balance(t, f, ownerPlatform, 0, accPayoutClearing) != 700 {
		t.Fatal("解冻后的原单应只入账一次")
	}
}
