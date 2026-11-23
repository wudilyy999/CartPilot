package service

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	inventory "github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func flashPool(db *sql.DB, ctx context.Context, act int64) (total, reserved, sold, returned int32, closed bool) {
	_ = db.QueryRowContext(ctx, `SELECT total, reserved, sold, returned, closed FROM flash_stock WHERE act_sku_id=?`, act).Scan(&total, &reserved, &sold, &returned, &closed)
	return
}

func flashItem(sku int64, qty int32, act int64) *inventory.ReserveItem {
	return &inventory.ReserveItem{SkuId: sku, Quantity: qty, ActSkuId: &act}
}

func TestAllocateFlashIdempotentAndChecked(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	alloc := &inventory.FlashAllocateReq{ActSkuId: 501, SkuId: 1, ShopId: 10, Total: 30}
	// 同一活动并发划拨只扣一次普通可售。
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := s.AllocateFlash(ctx, alloc); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if a, r, _ := stock(db, ctx, 1); a != 70 || r != 0 {
		t.Fatalf("划拨后普通库存 = %d/%d", a, r)
	}
	if total, _, _, _, _ := flashPool(db, ctx, 501); total != 30 {
		t.Fatalf("活动池 = %d", total)
	}
	if _, err := s.AllocateFlash(ctx, &inventory.FlashAllocateReq{ActSkuId: 501, SkuId: 1, ShopId: 10, Total: 31}); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("同号不同数量 = %v", err)
	}
	if _, err := s.AllocateFlash(ctx, &inventory.FlashAllocateReq{ActSkuId: 502, SkuId: 2, ShopId: 10, Total: 6}); err == nil || errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("可售不足应拒绝: %v", err)
	} else if e, _ := errs.As(err); e.Code != "INVENTORY_INSUFFICIENT" {
		t.Fatalf("可售不足 = %v", err)
	}
	if _, err := s.AllocateFlash(ctx, &inventory.FlashAllocateReq{ActSkuId: 503, SkuId: 1, ShopId: 99, Total: 1}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("别家店铺的规格 = %v", err)
	}
	// 失败的划拨不留活动池行，同号可以改正后重报。
	if _, err := s.AllocateFlash(ctx, &inventory.FlashAllocateReq{ActSkuId: 502, SkuId: 2, ShopId: 10, Total: 5}); err != nil {
		t.Fatal(err)
	}
	if a, _, _ := stock(db, ctx, 2); a != 0 {
		t.Fatalf("sku2 可售 = %d", a)
	}
}

func TestFlashReserveGateAndClose(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	expires := time.Now().Add(time.Hour)
	if _, err := s.AllocateFlash(ctx, &inventory.FlashAllocateReq{ActSkuId: 501, SkuId: 1, ShopId: 10, Total: 5}); err != nil {
		t.Fatal(err)
	}
	// 20 个秒杀单并发争 5 个名额：活动池是最后一道闸门，不超卖，也不动普通可售。
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := range 20 {
		wg.Go(func() {
			tradeNo := "TF" + string(rune('A'+i)) + trade[3:]
			res, err := s.Reserve(ctx, req(tradeNo, expires, flashItem(1, 1, 501)))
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
	if ok != 5 {
		t.Fatalf("成功 %d 单，应为 5", ok)
	}
	if _, reserved, _, _, _ := flashPool(db, ctx, 501); reserved != 5 {
		t.Fatalf("活动池已占 = %d", reserved)
	}
	if a, r, _ := stock(db, ctx, 1); a != 95 || r != 0 {
		t.Fatalf("普通库存被秒杀单改动 = %d/%d", a, r)
	}
	// 同一交易重放幂等；换成普通预占视为内容冲突。
	// 取一笔实际抢到名额的交易重放（20 单并发谁抢到不确定，固定写某个单号会偶发失败）。
	var first string
	if err := db.QueryRowContext(ctx, `SELECT trade_no FROM stock_reservation WHERE act_sku_id=501 ORDER BY trade_no LIMIT 1`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if res, err := s.Reserve(ctx, req(first, expires, flashItem(1, 1, 501))); err != nil || !res.GetOk() {
		t.Fatalf("重放 = %+v %v", res, err)
	}
	if _, err := s.Reserve(ctx, req(first, expires, item(1, 1))); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("同号改为普通预占 = %v", err)
	}

	var paid, closedTrades []string
	rows, err := db.QueryContext(ctx, `SELECT trade_no FROM stock_reservation WHERE act_sku_id=501 ORDER BY trade_no`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var no string
		if err := rows.Scan(&no); err != nil {
			t.Fatal(err)
		}
		if len(paid) < 2 {
			paid = append(paid, no)
		} else {
			closedTrades = append(closedTrades, no)
		}
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	// 还有待付款的秒杀单时不能结束归还。
	if _, err := s.CloseFlash(ctx, &inventory.FlashCloseReq{ActSkuId: 501}); !errs.Is(err, errs.IdempotencyInFlight) {
		t.Fatalf("有未决预占时结束 = %v", err)
	}
	for _, no := range paid {
		if _, err := s.Confirm(ctx, req(no, expires, item(1, 1))); err != nil {
			t.Fatal(err)
		}
	}
	for _, no := range closedTrades {
		if _, err := s.Release(ctx, req(no, expires, item(1, 1))); err != nil {
			t.Fatal(err)
		}
	}
	if _, reserved, sold, _, _ := flashPool(db, ctx, 501); reserved != 0 || sold != 2 {
		t.Fatalf("确认/释放后活动池 = %d/%d", reserved, sold)
	}
	if a, r, sold := stock(db, ctx, 1); a != 95 || r != 0 || sold != 0 {
		t.Fatalf("确认/释放不应改普通库存 = %d/%d/%d", a, r, sold)
	}
	for range 2 {
		resp, err := s.CloseFlash(ctx, &inventory.FlashCloseReq{ActSkuId: 501})
		if err != nil || resp.GetSold() != 2 || resp.GetReturned() != 3 {
			t.Fatalf("结束归还 = %+v %v", resp, err)
		}
	}
	if a, _, _ := stock(db, ctx, 1); a != 98 {
		t.Fatalf("归还后普通可售 = %d", a)
	}
	// 活动池关闭后不再接受秒杀预占。
	if res, err := s.Reserve(ctx, req("TFZ"+trade[3:], expires, flashItem(1, 1, 501))); err != nil || res.GetOk() {
		t.Fatalf("关闭后预占 = %+v %v", res, err)
	}
	var ledger int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM stock_ledger WHERE biz_type IN ('flash_allocate','flash_return') AND biz_no='501'`).Scan(&ledger); err != nil || ledger != 2 {
		t.Fatalf("划拨与归还流水 = %d %v", ledger, err)
	}
	if _, err := s.CloseFlash(ctx, &inventory.FlashCloseReq{ActSkuId: 999}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("不存在的活动 = %v", err)
	}
}

// 秒杀重投沿用同一交易号：同号同内容的并发预占只占一次活动池，后到者要么命中已提交的预占，
// 要么得到可重试的“处理中”，不能得到幂等冲突（订单侧把幂等冲突视为预占已释放、判定失败）。
func TestFlashReserveConcurrentSameTrade(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	expires := time.Now().Add(time.Hour)
	if _, err := s.AllocateFlash(ctx, &inventory.FlashAllocateReq{ActSkuId: 601, SkuId: 1, ShopId: 10, Total: 5}); err != nil {
		t.Fatal(err)
	}
	for round := range 5 {
		tradeNo := "TC" + string(rune('A'+round)) + trade[3:]
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				res, err := s.Reserve(ctx, req(tradeNo, expires, flashItem(1, 1, 601)))
				if err != nil && !errs.Is(err, errs.IdempotencyInFlight) {
					t.Errorf("同号并发预占 = %v", err)
				}
				if err == nil && !res.GetOk() {
					t.Errorf("同号并发预占不应判不足: %+v", res)
				}
			})
		}
		wg.Wait()
	}
	if _, reserved, _, _, _ := flashPool(db, ctx, 601); reserved != 5 {
		t.Fatalf("活动池已占 = %d，应为 5", reserved)
	}
}
