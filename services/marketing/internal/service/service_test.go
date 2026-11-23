package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/google/uuid"
)

type fixture struct {
	s           *Service
	serviceLogs *bytes.Buffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testkit.MySQL(t, "../../migrations")
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	return &fixture{s: New(db, ids, slog.New(slog.NewTextHandler(logs, nil))), serviceLogs: logs}
}

func (f *fixture) template(t *testing.T, total, perUser int64) int64 {
	t.Helper()
	now := time.Now().UTC()
	id, err := f.s.CreateTemplate(context.Background(), &marketing.TemplateInput{
		Issuer: "platform", Type: "full_reduction", ThresholdCents: 10000, Value: 1500,
		Total: total, PerUserLimit: int32(perUser),
		ValidFromMs: now.Add(-time.Hour).UnixMilli(), ValidToMs: now.Add(time.Hour).UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ActivateTemplate(context.Background(), &marketing.ByIdReq{Id: id}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCampaignLookupByStoredOperation(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	now := time.Now()
	couponOp, flashOp, shopOp := uuid.NewString(), uuid.NewString(), uuid.NewString()
	coupon := &marketing.TemplateInput{
		Issuer: "platform", Type: "discount", Value: 999, Total: 5, PerUserLimit: 1, OperationId: &couponOp,
		ValidFromMs: now.UnixMilli(), ValidToMs: now.Add(time.Hour).UnixMilli(),
	}
	id, err := f.s.CreateTemplate(ctx, coupon)
	if err != nil {
		t.Fatal(err)
	}
	coupon.Issuer, coupon.ShopId, coupon.OperationId = "shop", 3, &shopOp
	if _, err := f.s.CreateTemplate(ctx, coupon); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.GetPlatformTemplateByOperation(ctx, &marketing.ByOperationIdReq{OperationId: couponOp})
	if err != nil || got.GetId() != id || got.GetStatus() != "draft" || got.GetTitle() != "9.99折" || got.GetInput().GetOperationId() != couponOp {
		t.Fatalf("按操作号得到错误的券：%+v, %v", got, err)
	}
	if _, err := f.s.GetPlatformTemplateByOperation(ctx, &marketing.ByOperationIdReq{OperationId: shopOp}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("平台券核对暴露了店铺券：%v", err)
	}
	sessionID, err := f.s.CreateFlashSession(ctx, &marketing.FlashSessionInput{
		RegisterDeadlineMs: now.Add(time.Minute).UnixMilli(), StartAtMs: now.Add(time.Hour).UnixMilli(),
		EndAtMs: now.Add(2 * time.Hour).UnixMilli(), OperationId: &flashOp,
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := f.s.GetFlashSessionByOperation(ctx, &marketing.ByOperationIdReq{OperationId: flashOp})
	if err != nil || session.GetId() != sessionID || session.GetInput().GetOperationId() != flashOp {
		t.Fatalf("按操作号得到错误的场次：%+v, %v", session, err)
	}
	if _, err := f.s.GetFlashSessionByOperation(ctx, &marketing.ByOperationIdReq{OperationId: couponOp}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("券的操作号错误地关联到场次：%v", err)
	}
	secondPage, err := f.s.ListAdminFlashSessions(ctx, &marketing.AdminPage{Offset: 1, Limit: 1})
	if err != nil || secondPage.GetTotal() != 1 || len(secondPage.GetItems()) != 0 {
		t.Fatalf("场次翻页丢失总数：%+v, %v", secondPage, err)
	}
}

func TestClaimAndLimit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tpl := f.template(t, 10, 2)
	first, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
	if err != nil || first.GetUserCouponId() == 0 {
		t.Fatalf("first = %+v, %v", first, err)
	}
	if _, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl}); err != nil {
		t.Fatal(err)
	}
	_, err = f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
	if e, ok := errs.As(err); !ok || e.Code != "COUPON_LIMIT_REACHED" {
		t.Fatalf("third = %v, want COUPON_LIMIT_REACHED", err)
	}
	mine, err := f.s.ListMine(ctx, &marketing.ListMineReq{UserId: 7, Status: "unused", Limit: 24})
	if err != nil || len(mine.GetItems()) != 2 {
		t.Fatalf("mine = %+v, %v", mine, err)
	}
}

// 模板总量有限时，并发领券不能超发。
func TestClaimConcurrentNoOversell(t *testing.T) {
	f := newFixture(t)
	tpl := f.template(t, 5, 5)
	const n = 20
	var wg sync.WaitGroup
	errsCh := make(chan error, n)
	ok := make(chan bool, n)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.s.Claim(context.Background(), &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
			if err != nil {
				errsCh <- err
			} else {
				ok <- true
			}
		}()
	}
	wg.Wait()
	close(ok)
	close(errsCh)
	granted := 0
	for range ok {
		granted++
	}
	if granted != 5 {
		t.Fatalf("成功领券 = %d, want 5", granted)
	}
	for err := range errsCh {
		if e, ok := errs.As(err); !ok || e.Code != "COUPON_EXHAUSTED" {
			t.Fatalf("并发领券错误 = %v", err)
		}
	}
	got, err := f.s.GetTemplate(context.Background(), &marketing.ByIdReq{Id: tpl})
	if err != nil || got.GetClaimed() != 5 {
		t.Fatalf("claimed = %d, %v", got.GetClaimed(), err)
	}
}

func TestLockConsumeUnlock(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tpl := f.template(t, 10, 2)
	c1, _ := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
	f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})

	locked, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "trade-1", TemplateIds: []int64{tpl, tpl}})
	if err != nil || len(locked.GetLockedIds()) != 2 {
		t.Fatalf("lock = %+v, %v", locked, err)
	}
	// 该用户已无 unused 券。
	if _, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "trade-2", TemplateIds: []int64{tpl}}); err == nil {
		t.Fatal("无可用券应报错")
	}
	// 核销后 used。
	if _, err := f.s.Consume(ctx, &marketing.ByTradeReq{TradeNo: "trade-1"}); err != nil {
		t.Fatal(err)
	}
	assertStatusCount(t, f, 7, "used", 2)
	// 重复核销幂等。
	if _, err := f.s.Consume(ctx, &marketing.ByTradeReq{TradeNo: "trade-1"}); err != nil {
		t.Fatal(err)
	}
	assertStatusCount(t, f, 7, "used", 2)
	_ = c1

	// 另一批：锁定后解锁恢复 unused。
	tpl2 := f.template(t, 10, 1)
	f.s.Claim(ctx, &marketing.ClaimReq{UserId: 8, TemplateId: tpl2})
	if _, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 8, TradeNo: "trade-3", TemplateIds: []int64{tpl2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Unlock(ctx, &marketing.ByTradeReq{TradeNo: "trade-3"}); err != nil {
		t.Fatal(err)
	}
	assertStatusCount(t, f, 8, "unused", 1)
	// 重复解锁幂等。
	if _, err := f.s.Unlock(ctx, &marketing.ByTradeReq{TradeNo: "trade-3"}); err != nil {
		t.Fatal(err)
	}
	assertStatusCount(t, f, 8, "unused", 1)
}

func TestCreateTemplateInvalid(t *testing.T) {
	f := newFixture(t)
	_, err := f.s.CreateTemplate(context.Background(), &marketing.TemplateInput{Issuer: "bad"})
	if e, ok := errs.As(err); !ok || e.Code != "INVALID_ARGUMENT" {
		t.Fatalf("err = %v", err)
	}
	_, err = f.s.Claim(context.Background(), &marketing.ClaimReq{UserId: 7, TemplateId: 999})
	if e, ok := errs.As(err); !ok || e.Code != "COUPON_NOT_FOUND" {
		t.Fatalf("claim missing = %v", err)
	}
}

// assertStatusCount 核对库里的券状态（锁定、核销、解锁语义），不经过我的券的展示分组。
func assertStatusCount(t *testing.T, f *fixture, user int64, status string, want int) {
	t.Helper()
	var got int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM user_coupon WHERE user_id=? AND status=?`, user, status).Scan(&got); err != nil || got != want {
		t.Fatalf("status %s count = %d, want %d (err=%v)", status, got, want, err)
	}
}

// Claim 带幂等键：重试返回同一张券，不重复发。
func TestClaimIdempotent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tpl := f.template(t, 10, 5)
	key := "req-1"
	a, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl, IdempotencyKey: &key})
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl, IdempotencyKey: &key})
	if err != nil || b.GetUserCouponId() != a.GetUserCouponId() {
		t.Fatalf("retry = %+v, %v; first = %+v", b, err, a)
	}
	mine, _ := f.s.ListMine(ctx, &marketing.ListMineReq{UserId: 7, Status: "unused", Limit: 24})
	if len(mine.GetItems()) != 1 {
		t.Fatalf("券数 = %d, want 1", len(mine.GetItems()))
	}
}

// Lock 同 trade 重入返回同一组券；集合不一致返回幂等冲突。
func TestLockIdempotent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tpl := f.template(t, 10, 3)
	f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
	f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
	first, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "T-1", TemplateIds: []int64{tpl}})
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "T-1", TemplateIds: []int64{tpl}})
	if err != nil || len(again.GetLockedIds()) != len(first.GetLockedIds()) || again.GetLockedIds()[0] != first.GetLockedIds()[0] {
		t.Fatalf("reentry = %+v, %v; first = %+v", again, err, first)
	}
	tpl2 := f.template(t, 10, 1)
	_, err = f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "T-1", TemplateIds: []int64{tpl2}})
	if !errors.Is(err, errs.IdempotencyReused) {
		t.Fatalf("集合冲突 = %v", err)
	}
}

// 指定 coupon_ids 时锁定的就是这几张；他人的券、模板不符、已锁的券都拒绝且不留半锁。
func TestLockSpecifiedCoupons(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tpl := f.template(t, 10, 3)
	other := f.template(t, 10, 3)
	first, _ := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
	second, _ := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
	mineOther, _ := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: other})
	stranger, _ := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 8, TemplateId: tpl})

	for name, c := range map[string]struct{ templates, coupons []int64 }{
		"他人的券":  {[]int64{tpl}, []int64{stranger.GetUserCouponId()}},
		"模板不符":  {[]int64{tpl}, []int64{mineOther.GetUserCouponId()}},
		"后一张不符": {[]int64{tpl, other}, []int64{second.GetUserCouponId(), first.GetUserCouponId()}},
		"同一张两次": {[]int64{tpl, tpl}, []int64{second.GetUserCouponId(), second.GetUserCouponId()}},
	} {
		_, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "T-bad", TemplateIds: c.templates, CouponIds: c.coupons})
		if e, ok := errs.As(err); !ok || e.Code != "COUPON_UNAVAILABLE" {
			t.Fatalf("%s = %v, want COUPON_UNAVAILABLE", name, err)
		}
	}
	if _, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "T-bad", TemplateIds: []int64{tpl}, CouponIds: []int64{}}); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("数量不符 = %v", err)
	}
	assertStatusCount(t, f, 7, "unused", 3)

	locked, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "T-ok", TemplateIds: []int64{tpl, other},
		CouponIds: []int64{second.GetUserCouponId(), mineOther.GetUserCouponId()}})
	if err != nil || len(locked.GetLockedIds()) != 2 || locked.GetLockedIds()[0] != second.GetUserCouponId() || locked.GetLockedIds()[1] != mineOther.GetUserCouponId() {
		t.Fatalf("lock = %+v, %v", locked, err)
	}
	// 已被锁的券不能再被另一交易指定。
	_, err = f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "T-again", TemplateIds: []int64{tpl}, CouponIds: []int64{second.GetUserCouponId()}})
	if e, ok := errs.As(err); !ok || e.Code != "COUPON_UNAVAILABLE" {
		t.Fatalf("已锁 = %v", err)
	}
}

// 未指定 coupon_ids 时选最早过期的一张，而不是 id 最小的。
func TestLockPicksEarliestExpiry(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tpl := f.template(t, 10, 3)
	f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
	later, _ := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
	if _, err := f.s.db.Exec(`UPDATE user_coupon SET expires_at=expires_at - INTERVAL 10 MINUTE WHERE id=?`, later.GetUserCouponId()); err != nil {
		t.Fatal(err)
	}
	locked, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "T-exp", TemplateIds: []int64{tpl}})
	if err != nil || len(locked.GetLockedIds()) != 1 || locked.GetLockedIds()[0] != later.GetUserCouponId() {
		t.Fatalf("lock = %+v, %v; want %d", locked, err, later.GetUserCouponId())
	}
}

// 已核销券不可被关单解锁恢复；解锁后迟到的核销被拒绝。
func TestConsumeUnlockRaceSemantics(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tpl := f.template(t, 10, 2)
	f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
	f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "T-x", TemplateIds: []int64{tpl}})
	f.s.Consume(ctx, &marketing.ByTradeReq{TradeNo: "T-x"})
	if _, err := f.s.Unlock(ctx, &marketing.ByTradeReq{TradeNo: "T-x"}); !isConflict(err) {
		t.Fatalf("used 后 unlock = %v, want CONFLICT", err)
	}
	assertStatusCount(t, f, 7, "used", 1)

	tpl2 := f.template(t, 10, 1)
	f.s.Claim(ctx, &marketing.ClaimReq{UserId: 8, TemplateId: tpl2})
	f.s.Lock(ctx, &marketing.LockReq{UserId: 8, TradeNo: "T-y", TemplateIds: []int64{tpl2}})
	f.s.Unlock(ctx, &marketing.ByTradeReq{TradeNo: "T-y"})
	if _, err := f.s.Consume(ctx, &marketing.ByTradeReq{TradeNo: "T-y"}); !isConflict(err) {
		t.Fatalf("unlock 后 consume = %v, want CONFLICT", err)
	}
	assertStatusCount(t, f, 8, "unused", 1)
}

// 过期锁回收。
func TestReclaimExpiredLocks(t *testing.T) {
	f := newFixture(t)
	f.s.Orders = orderStateStub{state: "closed"}
	ctx := context.Background()
	tpl := f.template(t, 10, 1)
	f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
	f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "T-z", TemplateIds: []int64{tpl}})
	if _, err := f.s.db.Exec(`UPDATE user_coupon SET lock_expires_at=UTC_TIMESTAMP(3) - INTERVAL 1 MINUTE WHERE lock_trade_no='T-z'`); err != nil {
		t.Fatal(err)
	}
	n, err := f.s.ReclaimExpiredLocks(ctx)
	if err != nil || n != 1 {
		t.Fatalf("reclaim = %d, %v", n, err)
	}
	assertStatusCount(t, f, 7, "unused", 1)
}

func isConflict(err error) bool {
	e, ok := errs.As(err)
	return ok && e.Code == "CONFLICT"
}

// 可领券：店铺筛选、当前用户已领张数、券名与试算同口径、翻页；未登录 mine 为 0。
func TestListAvailableFiltersAndMine(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	create := func(issuer string, shop int64, typ string, threshold, value int64) int64 {
		id, err := f.s.CreateTemplate(ctx, &marketing.TemplateInput{Issuer: issuer, ShopId: shop, Type: typ, ThresholdCents: threshold, Value: value,
			Total: 10, PerUserLimit: 2, ValidFromMs: now.Add(-time.Hour).UnixMilli(), ValidToMs: now.Add(time.Hour).UnixMilli()})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.ActivateTemplate(ctx, &marketing.ByIdReq{Id: id}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	platform := create("platform", 0, "full_reduction", 9900, 1000)
	shop3 := create("shop", 3, "discount", 20000, 850)
	create("shop", 4, "full_reduction", 0, 500)
	draft, err := f.s.CreateTemplate(ctx, &marketing.TemplateInput{Issuer: "platform", Type: "full_reduction", Value: 100, Total: 1, PerUserLimit: 1,
		ValidFromMs: now.Add(-time.Hour).UnixMilli(), ValidToMs: now.Add(time.Hour).UnixMilli()})
	if err != nil || draft == 0 {
		t.Fatal(err)
	}
	if _, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: shop3}); err != nil {
		t.Fatal(err)
	}
	shopID := int64(3)
	got, err := f.s.ListAvailable(ctx, &marketing.ListAvailableReq{UserId: 7, ShopId: &shopID, Limit: 10})
	if err != nil || len(got.GetItems()) != 2 || got.GetHasMore() {
		t.Fatalf("店铺 3 可领 = %+v, %v", got, err)
	}
	if a, b := got.GetItems()[0], got.GetItems()[1]; a.GetTemplate().GetId() != platform || a.GetMine() != 0 || a.GetTemplate().GetTitle() != "满99减10" ||
		b.GetTemplate().GetId() != shop3 || b.GetMine() != 1 || b.GetTemplate().GetTitle() != "满200享8.5折" || b.GetTemplate().GetClaimed() != 1 {
		t.Fatalf("可领券内容 = %+v / %+v", a, b)
	}
	only := true
	got, err = f.s.ListAvailable(ctx, &marketing.ListAvailableReq{UserId: 0, ShopId: &shopID, ShopOnly: &only, Limit: 10})
	if err != nil || len(got.GetItems()) != 1 || got.GetItems()[0].GetTemplate().GetId() != shop3 || got.GetItems()[0].GetMine() != 0 {
		t.Fatalf("店铺页只看店铺券、未登录 = %+v, %v", got, err)
	}
	page, err := f.s.ListAvailable(ctx, &marketing.ListAvailableReq{UserId: 7, Limit: 2})
	if err != nil || len(page.GetItems()) != 2 || !page.GetHasMore() {
		t.Fatalf("第一页 = %+v, %v", page, err)
	}
	page, err = f.s.ListAvailable(ctx, &marketing.ListAvailableReq{UserId: 7, Offset: 2, Limit: 2})
	if err != nil || len(page.GetItems()) != 1 || page.GetHasMore() {
		t.Fatalf("第二页 = %+v, %v", page, err)
	}
	if _, err := f.s.ListAvailable(ctx, &marketing.ListAvailableReq{UserId: 7, Limit: 51}); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("超过每页上限 = %v", err)
	}
}

// 领券返回这张券、模板与领后张数；幂等重试返回同一结果。
func TestClaimReturnsCouponView(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tpl := f.template(t, 10, 3)
	key := "claim-view"
	first, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl, IdempotencyKey: &key})
	if err != nil {
		t.Fatal(err)
	}
	c := first.GetCoupon()
	if c.GetMine() != 1 || c.GetCoupon().GetId() != first.GetUserCouponId() || c.GetCoupon().GetStatus() != "unused" ||
		c.GetTemplate().GetId() != tpl || c.GetTemplate().GetTitle() != "满100减15" || c.GetCoupon().GetExpiresAtMs() != c.GetTemplate().GetInput().GetValidToMs() {
		t.Fatalf("领券结果 = %+v", first)
	}
	retry, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl, IdempotencyKey: &key})
	if err != nil || retry.GetUserCouponId() != first.GetUserCouponId() || retry.GetCoupon().GetMine() != 1 {
		t.Fatalf("重试 = %+v, %v", retry, err)
	}
}

// 我的券分组：锁定券算未使用；过期未用的券库里仍是 unused，展示为已过期；计数与分组一致；游标翻页。
func TestListMineGroupsAndCounts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tpl := f.template(t, 10, 5)
	var ids []int64
	for range 5 {
		c, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, c.GetUserCouponId())
	}
	if _, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "T-lock", TemplateIds: []int64{tpl}, CouponIds: []int64{ids[0]}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Lock(ctx, &marketing.LockReq{UserId: 7, TradeNo: "T-used", TemplateIds: []int64{tpl}, CouponIds: []int64{ids[1]}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Consume(ctx, &marketing.ByTradeReq{TradeNo: "T-used"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(`UPDATE user_coupon SET expires_at=UTC_TIMESTAMP(3) - INTERVAL 1 MINUTE WHERE id=?`, ids[2]); err != nil {
		t.Fatal(err)
	}
	unused, err := f.s.ListMine(ctx, &marketing.ListMineReq{UserId: 7, Status: "unused", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if c := unused.GetCounts(); c.GetUnused() != 3 || c.GetUsed() != 1 || c.GetExpired() != 1 {
		t.Fatalf("计数 = %+v", c)
	}
	if len(unused.GetItems()) != 2 || !unused.GetHasMore() || unused.GetItems()[0].GetCoupon().GetId() != ids[4] || unused.GetItems()[0].GetTemplate().GetTitle() != "满100减15" || unused.GetItems()[0].GetMine() != 5 {
		t.Fatalf("未使用第一页 = %+v", unused)
	}
	rest, err := f.s.ListMine(ctx, &marketing.ListMineReq{UserId: 7, Status: "unused", Cursor: unused.NextCursor, Limit: 2})
	if err != nil || len(rest.GetItems()) != 1 || rest.GetHasMore() || rest.GetItems()[0].GetCoupon().GetId() != ids[0] || rest.GetItems()[0].GetCoupon().GetStatus() != "locked" {
		t.Fatalf("未使用第二页（锁定券）= %+v, %v", rest, err)
	}
	expired, err := f.s.ListMine(ctx, &marketing.ListMineReq{UserId: 7, Status: "expired", Limit: 10})
	if err != nil || len(expired.GetItems()) != 1 || expired.GetItems()[0].GetCoupon().GetId() != ids[2] || expired.GetItems()[0].GetCoupon().GetStatus() != "expired" {
		t.Fatalf("已过期 = %+v, %v", expired, err)
	}
	used, err := f.s.ListMine(ctx, &marketing.ListMineReq{UserId: 7, Status: "used", Limit: 10})
	if err != nil || len(used.GetItems()) != 1 || used.GetItems()[0].GetCoupon().GetUsedOrderNo() != "T-used" {
		t.Fatalf("已使用 = %+v, %v", used, err)
	}
	for _, bad := range []string{"locked", ""} {
		if _, err := f.s.ListMine(ctx, &marketing.ListMineReq{UserId: 7, Status: bad, Limit: 10}); !errs.Is(err, errs.Invalid("")) {
			t.Fatalf("分组 %q = %v", bad, err)
		}
	}
}

// 可领券与“我的预约”查询的每个访问 coupon_template / flash_reservation 的分支都能用上对应索引。
func TestListQueriesHaveIndexes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, tc := range []struct {
		query, table, index string
		args                []any
	}{
		{`EXPLAIN SELECT id FROM coupon_template WHERE status='active' AND valid_from <= UTC_TIMESTAMP(3) AND valid_to > UTC_TIMESTAMP(3) AND issuer='platform'
UNION ALL SELECT id FROM coupon_template WHERE status='active' AND valid_from <= UTC_TIMESTAMP(3) AND valid_to > UTC_TIMESTAMP(3) AND issuer='shop' AND shop_id=?`, "coupon_template", "idx_status_issuer_shop", []any{3}},
		{`EXPLAIN SELECT act_sku_id FROM flash_reservation WHERE user_id=? AND act_sku_id IN (?,?) ORDER BY created_at DESC, reservation_seq DESC`, "flash_reservation", "idx_user_act_time", []any{7, 1, 2}},
	} {
		rows, err := f.s.db.QueryContext(ctx, tc.query, tc.args...)
		if err != nil {
			t.Fatal(err)
		}
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		branches := 0
		for rows.Next() {
			values := make([]sql.NullString, len(cols))
			ptrs := make([]any, len(cols))
			for i := range values {
				ptrs[i] = &values[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			row := map[string]string{}
			for i, c := range cols {
				row[c] = values[i].String
			}
			if row["table"] != tc.table {
				continue
			}
			branches++
			if !strings.Contains(row["possible_keys"], tc.index) {
				t.Errorf("%s 分支不能用 %s: %+v", tc.table, tc.index, row)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			t.Fatal(err)
		}
		if branches == 0 {
			t.Fatalf("EXPLAIN 没有 %s", tc.table)
		}
	}
}
