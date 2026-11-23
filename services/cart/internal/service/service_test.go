package service

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	cart "github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/redis/go-redis/v9"
)

type fixture struct{ s *Service }

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testkit.MySQL(t, "../../migrations")
	rdb, prefix := testkit.Redis(t)
	return &fixture{s: New(db, rdb, prefix, observe.NewLogger(io.Discard, "cart-test", slog.LevelError))}
}

func addReq(uid, sku int64, qty int32) *cart.AddReq {
	return &cart.AddReq{UserId: uid, Item: &cart.CartItemInput{
		SkuId: sku, Quantity: qty, SpuId: 100, ShopId: 10,
		Title: "耳机", Image: "a.jpg", PriceCents: 89900, PurchaseLimit: 10,
	}}
}

func TestAddAndAccumulate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.s.Add(ctx, addReq(7, 1, 2))
	f.s.Add(ctx, addReq(7, 1, 3))
	f.s.Add(ctx, addReq(7, 2, 1))
	got, err := f.s.GetCart(ctx, &cart.ByUserReq{UserId: 7})
	if err != nil || len(got.GetItems()) != 2 {
		t.Fatalf("cart = %+v, %v", got, err)
	}
	for _, line := range got.GetItems() {
		if line.GetSkuId() == 1 && line.GetQuantity() != 5 {
			t.Fatalf("sku1 qty = %d, want 5", line.GetQuantity())
		}
	}
	if got.GetCount() != 6 {
		t.Fatalf("count = %d, want 6", got.GetCount())
	}
}

func TestPurchaseCapAndInvalid(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.s.Add(ctx, addReq(7, 1, 20))
	got, _ := f.s.GetCart(ctx, &cart.ByUserReq{UserId: 7})
	if got.GetItems()[0].GetQuantity() != 10 {
		t.Fatalf("qty = %d, want %d", got.GetItems()[0].GetQuantity(), 10)
	}
	if _, err := f.s.Add(ctx, addReq(0, 1, 1)); err == nil {
		t.Fatal("非法用户应报错")
	}
	if _, err := f.s.Add(ctx, &cart.AddReq{UserId: 7, Item: &cart.CartItemInput{SkuId: 1, Quantity: 0}}); err == nil {
		t.Fatal("数量非正应报错")
	}
}

func TestSetRemoveSelect(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.s.Add(ctx, addReq(7, 1, 2))
	f.s.Add(ctx, addReq(7, 2, 2))
	// 改数量
	f.s.SetQuantity(ctx, &cart.SetQtyReq{UserId: 7, SkuId: 1, Quantity: 4})
	// 取消勾选 sku2
	ids := []int64{2}
	f.s.Select(ctx, &cart.SelectReq{UserId: 7, SkuIds: ids, Selected: false})
	got, _ := f.s.GetCart(ctx, &cart.ByUserReq{UserId: 7})
	for _, line := range got.GetItems() {
		if line.GetSkuId() == 1 && line.GetQuantity() != 4 {
			t.Fatalf("sku1 qty = %d", line.GetQuantity())
		}
		if line.GetSkuId() == 2 && line.GetSelected() {
			t.Fatal("sku2 应取消勾选")
		}
	}
	// 批量删除
	f.s.Remove(ctx, &cart.RemoveReq{UserId: 7, SkuIds: []int64{1, 2}})
	got, _ = f.s.GetCart(ctx, &cart.ByUserReq{UserId: 7})
	if len(got.GetItems()) != 0 {
		t.Fatalf("剩余 = %d, want 0", len(got.GetItems()))
	}
}

func TestCountCacheInvalidated(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	n, err := f.s.Count(ctx, &cart.ByUserReq{UserId: 7})
	if err != nil || n.GetCount() != 0 {
		t.Fatalf("empty count = %+v, %v", n, err)
	}
	f.s.Add(ctx, addReq(7, 1, 3))
	n, err = f.s.Count(ctx, &cart.ByUserReq{UserId: 7})
	if err != nil || n.GetCount() != 3 {
		t.Fatalf("after add count = %+v, %v", n, err)
	}
	f.s.Remove(ctx, &cart.RemoveReq{UserId: 7, SkuIds: []int64{1}})
	n, err = f.s.Count(ctx, &cart.ByUserReq{UserId: 7})
	if err != nil || n.GetCount() != 0 {
		t.Fatalf("after remove count = %+v, %v", n, err)
	}
}

func TestLineLimitAndClearInvalid(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// 测 ClearInvalid 与行上限。
	f.s.Add(ctx, addReq(7, 1, 1))
	f.s.Add(ctx, addReq(7, 2, 2))
	if _, err := f.s.SetValidity(ctx, &cart.ValidityReq{UserId: 7, SkuIds: []int64{1, 2}, Valid: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetValidity(ctx, &cart.ValidityReq{UserId: 7, SkuIds: []int64{2}, Valid: true}); err != nil {
		t.Fatal(err)
	}
	n, err := f.s.Count(ctx, &cart.ByUserReq{UserId: 7})
	if err != nil || n.GetCount() != 2 {
		t.Fatalf("失效行不计入角标: %+v, %v", n, err)
	}
	if _, err := f.s.ClearInvalid(ctx, &cart.ByUserReq{UserId: 7}); err != nil {
		t.Fatal(err)
	}
	got, _ := f.s.GetCart(ctx, &cart.ByUserReq{UserId: 7})
	if len(got.GetItems()) != 1 || got.GetItems()[0].GetSkuId() != 2 {
		t.Fatalf("clear invalid 剩余 = %+v", got.GetItems())
	}
	if _, err := f.s.SetValidity(ctx, &cart.ValidityReq{UserId: 7, SkuIds: nil, Valid: true}); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("空列表应拒绝: %v", err)
	}
}

func TestPurchaseLimitFromInput(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	lim := addReq(7, 1, 5)
	lim.Item.PurchaseLimit = 3
	if _, err := f.s.Add(ctx, lim); err != nil {
		t.Fatal(err)
	}
	got, _ := f.s.GetCart(ctx, &cart.ByUserReq{UserId: 7})
	if got.GetItems()[0].GetQuantity() != 3 {
		t.Fatalf("qty = %d, want 3（限购 3）", got.GetItems()[0].GetQuantity())
	}
	// 已达限购再加：截断在上限并标记 capped，返回最终数量与角标口径的件数。
	again, err := f.s.Add(ctx, lim)
	if err != nil || again.GetQuantity() != 3 || !again.GetCapped() || again.GetCount() != 3 {
		t.Fatalf("达限购再加 = %+v, %v", again, err)
	}
	plain, err := f.s.Add(ctx, addReq(7, 2, 2))
	if err != nil || plain.GetQuantity() != 2 || plain.GetCapped() || plain.GetCount() != 5 {
		t.Fatalf("普通加购 = %+v, %v", plain, err)
	}
}

func TestSetQuantityMissingLine(t *testing.T) {
	f := newFixture(t)
	_, err := f.s.SetQuantity(context.Background(), &cart.SetQtyReq{UserId: 7, SkuId: 999, Quantity: 1})
	if err == nil {
		t.Fatal("不存在的行应报错")
	}
}

func TestBoundaryValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.s.Remove(ctx, &cart.RemoveReq{UserId: -1, SkuIds: []int64{1}}); err == nil {
		t.Fatal("非法用户应报错")
	}
	if _, err := f.s.Remove(ctx, &cart.RemoveReq{UserId: 7, SkuIds: []int64{0}}); err == nil {
		t.Fatal("非法商品应报错")
	}
	if _, err := f.s.Select(ctx, &cart.SelectReq{UserId: 7, SkuIds: make([]int64, 121), Selected: true}); err == nil {
		t.Fatal("超长批量应报错")
	}
}

// 并发给同一用户加不同 SKU，最终不得超过 120 行。
func TestConcurrentAddRespectsLineLimit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	db := f.s.db
	tbl := table(7)
	// 预置 119 行。
	for sku := int64(1); sku <= 119; sku++ {
		if _, err := db.Exec("INSERT INTO "+tbl+" (user_id,sku_id,quantity,price_at_add_cents,added_at) VALUES (7,?,1,100,UTC_TIMESTAMP(3))", sku); err != nil {
			t.Fatal(err)
		}
	}
	// 并发加 4 个不同新 SKU，只能成功 1 个。
	ok := make(chan bool, 4)
	for sku := int64(200); sku < 204; sku++ {
		go func(s int64) {
			_, err := f.s.Add(ctx, addReq(7, s, 1))
			ok <- err == nil
		}(sku)
	}
	granted := 0
	for range 4 {
		if <-ok {
			granted++
		}
	}
	if granted != 1 {
		t.Fatalf("成功加购 = %d, want 1", granted)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + tbl + " WHERE user_id=7").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 120 {
		t.Fatalf("最终行数 = %d, want 120", n)
	}
}

// 数量 0 或负数只能被拒绝，不能把行删掉。
func TestSetQuantityRejectsNonPositiveAndKeepsLine(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.s.Add(ctx, addReq(7, 1, 2)); err != nil {
		t.Fatal(err)
	}
	for _, quantity := range []int32{0, -1} {
		if _, err := f.s.SetQuantity(ctx, &cart.SetQtyReq{UserId: 7, SkuId: 1, Quantity: quantity}); !errs.Is(err, errs.Invalid("")) {
			t.Fatalf("数量 %d: err = %v", quantity, err)
		}
	}
	got, err := f.s.GetCart(ctx, &cart.ByUserReq{UserId: 7})
	if err != nil || len(got.GetItems()) != 1 || got.GetItems()[0].GetQuantity() != 2 {
		t.Fatalf("行被改动: %+v, %v", got, err)
	}
}

// 换规格：新行不存在时搬移并沿用勾选状态；新行已存在时合并并截断到限购；旧行已不存在时报错。
func TestChangeSkuMovesOrMergesLine(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, req := range []*cart.AddReq{addReq(7, 1, 2), addReq(7, 2, 3)} {
		if _, err := f.s.Add(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.Select(ctx, &cart.SelectReq{UserId: 7, SkuIds: []int64{1}, Selected: false}); err != nil {
		t.Fatal(err)
	}
	moved, err := f.s.ChangeSku(ctx, &cart.ChangeSkuReq{UserId: 7, FromSkuId: 1, Item: addReq(7, 3, 2).Item})
	if err != nil || moved.GetMerged() || moved.GetQuantity() != 2 {
		t.Fatalf("搬移 = %+v, %v", moved, err)
	}
	afterMove, err := f.s.GetCart(ctx, &cart.ByUserReq{UserId: 7})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range afterMove.GetItems() {
		if line.GetSkuId() == 3 && line.GetSelected() {
			t.Fatal("搬移后应沿用旧行的未勾选状态")
		}
	}
	merged, err := f.s.ChangeSku(ctx, &cart.ChangeSkuReq{UserId: 7, FromSkuId: 3, Item: addReq(7, 2, 9).Item})
	if err != nil || !merged.GetMerged() || merged.GetQuantity() != 10 {
		t.Fatalf("合并 = %+v, %v", merged, err)
	}
	got, err := f.s.GetCart(ctx, &cart.ByUserReq{UserId: 7})
	if err != nil || len(got.GetItems()) != 1 || got.GetItems()[0].GetSkuId() != 2 || got.GetItems()[0].GetQuantity() != 10 {
		t.Fatalf("换规格结果 = %+v, %v", got, err)
	}
	if _, err := f.s.ChangeSku(ctx, &cart.ChangeSkuReq{UserId: 7, FromSkuId: 1, Item: addReq(7, 4, 1).Item}); err == nil {
		t.Fatal("旧行不存在应报错")
	}
	if _, err := f.s.ChangeSku(ctx, &cart.ChangeSkuReq{UserId: 7, FromSkuId: 2, Item: addReq(7, 2, 1).Item}); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("同规格应拒绝: %v", err)
	}
}

// 另一连接持有同一用户的锁时，加购在锁等待后返回可重试的 CART_BUSY。
func TestAddLockTimeoutIsRetryable(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	holder, err := f.s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	var locked int
	if err := holder.QueryRowContext(ctx, `SELECT GET_LOCK(?, 0)`, f.s.pfx+"cart:lock:7").Scan(&locked); err != nil || locked != 1 {
		t.Fatalf("占锁失败: %d %v", locked, err)
	}
	_, err = f.s.Add(ctx, addReq(7, 1, 1))
	if e, ok := errs.As(err); !ok || e.Code != "CART_BUSY" || !e.Retryable {
		t.Fatalf("锁超时应可重试: %v", err)
	}
}

// 连接池只有 1 个连接时，用户锁与事务共用该连接，加购与换规格仍能完成。
func TestSingleConnectionPoolDoesNotDeadlock(t *testing.T) {
	f := newFixture(t)
	f.s.db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	added, err := f.s.Add(ctx, addReq(7, 1, 2))
	if err != nil || added.GetQuantity() != 2 || added.GetCount() != 2 {
		t.Fatalf("单连接加购 = %+v, %v", added, err)
	}
	if _, err := f.s.ChangeSku(ctx, &cart.ChangeSkuReq{UserId: 7, FromSkuId: 1, Item: addReq(7, 2, 2).Item}); err != nil {
		t.Fatalf("单连接换规格: %v", err)
	}
}

// Redis 不可用时角标回源数据库，写操作照常成功。
func TestCountFallsBackWhenRedisDown(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.s.Add(ctx, addReq(7, 1, 3)); err != nil {
		t.Fatal(err)
	}
	down := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 100 * time.Millisecond, MaxRetries: -1})
	defer down.Close()
	broken := New(f.s.db, down, f.s.pfx, f.s.log)
	n, err := broken.Count(ctx, &cart.ByUserReq{UserId: 7})
	if err != nil || n.GetCount() != 3 {
		t.Fatalf("回源角标 = %+v, %v", n, err)
	}
	if _, err := broken.Add(ctx, addReq(7, 1, 1)); err != nil {
		t.Fatalf("缓存失效失败不应阻断加购: %v", err)
	}
}

// 设置为与当前相同的数量不应报“没有该商品”；真正不存在的行仍报错。
func TestSetQuantitySameValueSucceeds(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.s.Add(ctx, addReq(7, 1, 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetQuantity(ctx, &cart.SetQtyReq{UserId: 7, SkuId: 1, Quantity: 2}); err != nil {
		t.Fatalf("相同数量: %v", err)
	}
	_, err := f.s.SetQuantity(ctx, &cart.SetQtyReq{UserId: 7, SkuId: 2, Quantity: 2})
	if e, ok := errs.As(err); !ok || e.Code != "CART_LINE_NOT_FOUND" {
		t.Fatalf("不存在的行: %v", err)
	}
}
