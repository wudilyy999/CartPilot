package service

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	inventory "github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

const trade = "T2026010100000000000000000001"

func newService(t *testing.T, orderState func(context.Context, string) (OrderState, error)) (*Service, *sql.DB) {
	t.Helper()
	db := testkit.MySQL(t, "../../migrations")
	rdb, prefix := testkit.Redis(t)
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO sku_stock (sku_id, shop_id, available) VALUES (1,10,100),(2,10,5),(3,20,0)`); err != nil {
		t.Fatal(err)
	}
	s, err := New(ctx, db, rdb, prefix, ids, slog.New(slog.NewTextHandler(io.Discard, nil)), orderState)
	if err != nil {
		t.Fatal(err)
	}
	return s, db
}

func stock(db *sql.DB, ctx context.Context, sku int64) (available, reserved, sold int) {
	_ = db.QueryRowContext(ctx, `SELECT available, reserved, sold FROM sku_stock WHERE sku_id=?`, sku).Scan(&available, &reserved, &sold)
	return
}

func req(tradeNo string, expires time.Time, items ...*inventory.ReserveItem) *inventory.ReserveReq {
	return &inventory.ReserveReq{TradeNo: tradeNo, Items: items, ExpiresAtMs: expires.UnixMilli()}
}
func item(sku int64, qty int32) *inventory.ReserveItem {
	return &inventory.ReserveItem{SkuId: sku, Quantity: qty}
}

func TestReservePartialFailureRollsBack(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	expires := time.Now().Add(time.Hour)
	res, err := s.Reserve(ctx, req(trade, expires, item(1, 3), item(2, 10)))
	if err != nil {
		t.Fatal(err)
	}
	if res.GetOk() || len(res.GetInsufficientSkuIds()) != 1 || res.GetInsufficientSkuIds()[0] != 2 {
		t.Fatalf("res = %+v", res)
	}
	a1, r1, _ := stock(db, ctx, 1)
	if a1 != 100 || r1 != 0 {
		t.Fatalf("sku1 = %d/%d，应整单回滚", a1, r1)
	}
	// 库存足够的单应成功。
	res, err = s.Reserve(ctx, req(trade, expires, item(1, 3), item(2, 4)))
	if err != nil || !res.GetOk() {
		t.Fatalf("res = %+v, %v", res, err)
	}
	a1, r1, _ = stock(db, ctx, 1)
	a2, r2, _ := stock(db, ctx, 2)
	if a1 != 97 || r1 != 3 || a2 != 1 || r2 != 4 {
		t.Fatalf("sku1=%d/%d sku2=%d/%d", a1, r1, a2, r2)
	}
}

func TestReserveIsIdempotent(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	expires := time.Now().Add(time.Hour)
	r := req(trade, expires, item(1, 5))
	for range 3 {
		res, err := s.Reserve(ctx, r)
		if err != nil || !res.GetOk() {
			t.Fatalf("res = %+v, %v", res, err)
		}
	}
	a, reserved, _ := stock(db, ctx, 1)
	if a != 95 || reserved != 5 {
		t.Fatalf("重复预占后 sku1 = %d/%d", a, reserved)
	}
	// 同单号不同数量应报幂等冲突，且不改变库存。
	_, err := s.Reserve(ctx, req(trade, expires, item(1, 6)))
	if !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("不同数量 err = %v", err)
	}
	a, reserved, _ = stock(db, ctx, 1)
	if a != 95 || reserved != 5 {
		t.Fatalf("冲突后库存被改 = %d/%d", a, reserved)
	}
}

func TestConcurrentReserveNoOversell(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	expires := time.Now().Add(time.Hour)
	const buyers, qty = 20, 2
	var wg sync.WaitGroup
	ok := 0
	var mu sync.Mutex
	for i := range buyers {
		wg.Go(func() {
			tradeNo := "T" + string(rune('A'+i)) + trade[1:]
			res, err := s.Reserve(ctx, req(tradeNo, expires, item(2, qty)))
			if err != nil {
				t.Error(err)
				return
			}
			if res.GetOk() {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	// sku2 只有 5 件，每次 2 件，最多成功 2 次。
	if ok != 2 {
		t.Fatalf("成功 %d 次，应为 2", ok)
	}
	a, reserved, _ := stock(db, ctx, 2)
	if a != 1 || reserved != 4 {
		t.Fatalf("sku2 = %d/%d", a, reserved)
	}
}

func TestConfirmAndRelease(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	expires := time.Now().Add(time.Hour)
	if _, err := s.Reserve(ctx, req(trade, expires, item(1, 4))); err != nil {
		t.Fatal(err)
	}
	// 确认：reserved -4, sold +4，重复调用幂等。
	for range 2 {
		res, err := s.Confirm(ctx, req(trade, expires, item(1, 4)))
		if err != nil || !res.GetOk() {
			t.Fatalf("confirm = %+v, %v", res, err)
		}
	}
	a, reserved, sold := stock(db, ctx, 1)
	if a != 96 || reserved != 0 || sold != 4 {
		t.Fatalf("confirm 后 = %d/%d/%d", a, reserved, sold)
	}
	// 另一笔预占后释放，重复调用幂等。
	trade2 := "T2026010100000000000000000002"
	if _, err := s.Reserve(ctx, req(trade2, expires, item(1, 6))); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		res, err := s.Release(ctx, req(trade2, expires, item(1, 6)))
		if err != nil || !res.GetOk() {
			t.Fatalf("release = %+v, %v", res, err)
		}
	}
	a, reserved, sold = stock(db, ctx, 1)
	if a != 96 || reserved != 0 || sold != 4 {
		t.Fatalf("release 后 = %d/%d/%d", a, reserved, sold)
	}
}

func TestScanExpired(t *testing.T) {
	s, db := newService(t, func(_ context.Context, tradeNo string) (OrderState, error) {
		if tradeNo == trade {
			return OrderPaid, nil
		}
		return OrderClosed, nil
	})
	ctx := context.Background()
	past := time.Now().Add(-10 * time.Minute)
	if _, err := s.Reserve(ctx, req(trade, past, item(1, 2))); err != nil {
		t.Fatal(err)
	}
	trade2 := "T2026010100000000000000000002"
	if _, err := s.Reserve(ctx, req(trade2, past, item(1, 3))); err != nil {
		t.Fatal(err)
	}
	n, err := s.ScanExpired(ctx, 100)
	if err != nil || n != 2 {
		t.Fatalf("扫描 = %d, %v", n, err)
	}
	a, reserved, sold := stock(db, ctx, 1)
	if a != 98 || reserved != 0 || sold != 2 {
		t.Fatalf("扫描后 = %d/%d/%d（未支付应释放回可售）", a, reserved, sold)
	}
}

func TestScanExpiredSettlesWholeTradeAtPageBoundary(t *testing.T) {
	s, db := newService(t, func(context.Context, string) (OrderState, error) { return OrderPaid, nil })
	ctx := t.Context()
	if _, err := s.Reserve(ctx, req(trade, time.Now().Add(-10*time.Minute), item(1, 1), item(2, 1))); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{1, 0} {
		n, err := s.ScanExpired(ctx, 1)
		if err != nil || n != want {
			t.Fatalf("处理交易 %d，期望 %d: %v", n, want, err)
		}
	}
	for _, id := range []int64{1, 2} {
		_, r, sold := stock(db, ctx, id)
		if r != 0 || sold != 1 {
			t.Fatalf("SKU %d 预占 %d 售出 %d", id, r, sold)
		}
	}
}

func TestExpiredPendingDoesNotBlockOrphan(t *testing.T) {
	pending := "T2026010100000000000000000002"
	s, db := newService(t, func(_ context.Context, no string) (OrderState, error) {
		if no == pending {
			return OrderPending, nil
		}
		return OrderClosed, nil
	})
	ctx := t.Context()
	for i, no := range []string{pending, trade} {
		if _, err := s.Reserve(ctx, req(no, time.Now().Add(time.Duration(i-20)*time.Minute), item(1, 2))); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []int{0, 1, 0} {
		n, err := s.ScanExpired(ctx, 1)
		if err != nil || n != want {
			t.Fatalf("扫描处理 %d，期望 %d，错误 %v", n, want, err)
		}
	}
	a, r, sold := stock(db, ctx, 1)
	if a != 98 || r != 2 || sold != 0 {
		t.Fatalf("仍待支付的两件应保留，孤立预占应释放: %d/%d/%d", a, r, sold)
	}
}

func TestGetStockAndSubscribe(t *testing.T) {
	s, _ := newService(t, nil)
	ctx := context.Background()
	res, err := s.GetStock(ctx, &inventory.ListSkusReq{SkuIds: []int64{1, 2, 3}})
	if err != nil {
		t.Fatal(err)
	}
	states := map[int64]string{}
	for _, v := range res.GetItems() {
		states[v.GetSkuId()] = v.GetStockState()
	}
	if states[1] != "in_stock" || states[2] != "low" || states[3] != "out" {
		t.Fatalf("states = %v", states)
	}
	for range 2 {
		if _, err := s.SubscribeRestock(ctx, &inventory.SubscribeReq{UserId: 7, SkuId: 3}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SubscribeRestock(ctx, &inventory.SubscribeReq{UserId: 8, SkuId: 2}); err != nil {
		t.Fatal(err)
	}
	subs, err := s.ListRestock(ctx, &inventory.ListRestockReq{UserId: 7, SkuIds: []int64{1, 2, 3}})
	if err != nil || len(subs.GetSkuIds()) != 1 || subs.GetSkuIds()[0] != 3 {
		t.Fatalf("订阅列表（只含自己的、重复订阅只算一次）= %+v, %v", subs, err)
	}
	if _, err := s.UnsubscribeRestock(ctx, &inventory.SubscribeReq{UserId: 7, SkuId: 3}); err != nil {
		t.Fatal(err)
	}
	subs, err = s.ListRestock(ctx, &inventory.ListRestockReq{UserId: 7, SkuIds: []int64{3}})
	if err != nil || len(subs.GetSkuIds()) != 0 {
		t.Fatalf("取消后订阅列表 = %+v, %v", subs, err)
	}
	if _, err := s.ListRestock(ctx, &inventory.ListRestockReq{UserId: 7}); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("空 SKU 列表 = %v", err)
	}
}

func TestConfirmUsesRecordedQuantity(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	expires := time.Now().Add(time.Hour)
	if _, err := s.Reserve(ctx, req(trade, expires, item(1, 5))); err != nil {
		t.Fatal(err)
	}
	// 入参数量写成 50，实际只能按记录的 5 确认。
	res, err := s.Confirm(ctx, req(trade, expires, item(1, 50)))
	if err != nil || !res.GetOk() {
		t.Fatalf("confirm = %+v, %v", res, err)
	}
	a, reserved, sold := stock(db, ctx, 1)
	if a != 95 || reserved != 0 || sold != 5 {
		t.Fatalf("按记录数量确认后 = %d/%d/%d", a, reserved, sold)
	}
}
