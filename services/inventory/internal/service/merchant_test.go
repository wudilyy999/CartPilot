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

func stockEvents(t *testing.T, db *sql.DB, eventType string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE topic='vc_stock' AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_type'))=?`, eventType).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func adjust(sku int64, delta int32, bizNo string) *inventory.AdjustStockReq {
	return &inventory.AdjustStockReq{ShopId: 10, SkuId: sku, Delta: delta, Reason: "盘点", BizNo: bizNo, Operator: "李店长"}
}

// 店铺库存列表：只含本店未删除的规格；low_only 与 low_count 按预警阈值。
func TestListShopStockScopedAndLowOnly(t *testing.T) {
	s, _ := newService(t, nil)
	ctx := context.Background()
	res, err := s.ListShopStock(ctx, &inventory.ShopStockReq{ShopId: 10, Page: 1, PageSize: 20})
	if err != nil || res.GetTotal() != 2 || res.GetLowCount() != 1 || res.GetItems()[0].GetSkuId() != 1 || res.GetItems()[0].GetAlertThreshold() != 10 {
		t.Fatalf("店铺库存 = %+v, %v", res, err)
	}
	res, err = s.ListShopStock(ctx, &inventory.ShopStockReq{ShopId: 10, LowOnly: true, Page: 1, PageSize: 20})
	if err != nil || res.GetTotal() != 1 || res.GetItems()[0].GetSkuId() != 2 {
		t.Fatalf("只看预警 = %+v, %v", res, err)
	}
	// 按规格查询时他店规格（sku 3 属于店铺 20）不出现。
	res, err = s.ListShopStock(ctx, &inventory.ShopStockReq{ShopId: 10, SkuIds: []int64{1, 3}, Page: 1, PageSize: 20})
	if err != nil || res.GetTotal() != 1 || res.GetItems()[0].GetSkuId() != 1 {
		t.Fatalf("按规格 = %+v, %v", res, err)
	}
	res, err = s.ListShopStock(ctx, &inventory.ShopStockReq{ShopId: 10, SkuIds: []int64{}, Page: 1, PageSize: 20})
	if err != nil || res.GetTotal() != 0 {
		t.Fatalf("空规格集合 = %+v, %v", res, err)
	}
}

// 调整：他店不可调；库存不足拒绝且不改库存；同一业务号重复（含并发）只执行一次。
func TestAdjustStockOwnershipAndIdempotency(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	if _, err := s.AdjustStock(ctx, &inventory.AdjustStockReq{ShopId: 10, SkuId: 3, Delta: 5, Reason: "盘点", BizNo: "k0", Operator: "李店长"}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店规格 err = %v", err)
	}
	_, err := s.AdjustStock(ctx, adjust(2, -6, "k1"))
	if e, ok := errs.As(err); !ok || e.Code != "INVENTORY_INSUFFICIENT" || e.Details["available"] != int32(5) {
		t.Fatalf("库存不足 err = %v", err)
	}
	if _, err := s.AdjustStock(ctx, adjust(2, 0, "k1")); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("调整 0 件 err = %v", err)
	}
	var wg sync.WaitGroup
	results := make([]*inventory.AdjustStockResp, 6)
	for i := range results {
		wg.Go(func() {
			r, err := s.AdjustStock(ctx, adjust(1, -30, "k2"))
			if err != nil {
				t.Error(err)
				return
			}
			results[i] = r
		})
	}
	wg.Wait()
	fresh := 0
	for _, r := range results {
		if r == nil {
			t.FailNow()
		}
		if !r.GetDuplicate() {
			fresh++
		}
		if r.GetLedgerId() != results[0].GetLedgerId() || r.GetRow().GetAvailable() != 70 {
			t.Fatalf("重复调整结果 = %+v", r)
		}
	}
	if fresh != 1 {
		t.Fatalf("首次执行 %d 次，应为 1", fresh)
	}
	if a, _, _ := stock(db, ctx, 1); a != 70 {
		t.Fatalf("可售 = %d", a)
	}
	var operator, reason string
	if err := db.QueryRowContext(ctx, `SELECT operator, reason FROM stock_ledger WHERE biz_type='adjust' AND biz_no='k2'`).Scan(&operator, &reason); err != nil || operator != "李店长" || reason != "盘点" {
		t.Fatalf("流水 = %s/%s, %v", operator, reason, err)
	}
}

// 预警：跌破阈值发布一次，继续下降不重复；回到阈值以上后再跌破再发布；由 0 补货发布 restocked。
func TestStockLowDedupAndRestocked(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	// sku 1：100 → 95（预占）不触发，→ 10（调整）跌破阈值 10。
	if _, err := s.Reserve(ctx, req(trade, time.Now().Add(time.Hour), item(1, 5))); err != nil {
		t.Fatal(err)
	}
	if n := stockEvents(t, db, "stock.low"); n != 0 {
		t.Fatalf("未跌破就发布了 %d 次", n)
	}
	if _, err := s.AdjustStock(ctx, adjust(1, -85, "a1")); err != nil {
		t.Fatal(err)
	}
	if n := stockEvents(t, db, "stock.low"); n != 1 {
		t.Fatalf("跌破阈值发布 %d 次", n)
	}
	// 继续扣减（预占）不重复发布。
	if _, err := s.Reserve(ctx, req("T2026010100000000000000000009", time.Now().Add(time.Hour), item(1, 3))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdjustStock(ctx, adjust(1, -2, "a2")); err != nil {
		t.Fatal(err)
	}
	if n := stockEvents(t, db, "stock.low"); n != 1 {
		t.Fatalf("继续下降发布 %d 次，应不重复", n)
	}
	// 释放预占回到 8 仍在阈值内；补货到 20 回到阈值以上，再跌破再发布。
	if _, err := s.Release(ctx, req("T2026010100000000000000000009", time.Now(), item(1, 3))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdjustStock(ctx, adjust(1, 12, "a3")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdjustStock(ctx, adjust(1, -15, "a4")); err != nil {
		t.Fatal(err)
	}
	if n := stockEvents(t, db, "stock.low"); n != 2 {
		t.Fatalf("回升后再跌破发布 %d 次，应为 2", n)
	}
	var payload string
	if err := db.QueryRow(`SELECT JSON_EXTRACT(payload, '$.data') FROM outbox WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_type'))='stock.low' ORDER BY seq LIMIT 1`).Scan(&payload); err != nil ||
		payload != `{"sku_id": "1", "shop_id": "10", "available": 10, "alert_threshold": 10}` {
		t.Fatalf("stock.low 载荷 = %s, %v", payload, err)
	}
	// sku 3（店铺 20）可售 0：补货发布 restocked 一次，再补不重复。
	if n := stockEvents(t, db, "stock.restocked"); n != 0 {
		t.Fatalf("未补货就发布 restocked %d 次", n)
	}
	for i, key := range []string{"r1", "r2"} {
		if _, err := s.AdjustStock(ctx, &inventory.AdjustStockReq{ShopId: 20, SkuId: 3, Delta: 4, Reason: "到货", BizNo: key, Operator: "王"}); err != nil {
			t.Fatal(err)
		}
		if n := stockEvents(t, db, "stock.restocked"); n != 1 {
			t.Fatalf("第 %d 次补货后 restocked = %d", i+1, n)
		}
	}
}

// 阈值：调高到可售以上立即提醒，他店不可改；范围校验。
func TestSetAlertThreshold(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	if _, err := s.SetAlertThreshold(ctx, &inventory.AlertThresholdReq{ShopId: 20, SkuId: 1, Threshold: 5}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店改阈值 err = %v", err)
	}
	if _, err := s.SetAlertThreshold(ctx, &inventory.AlertThresholdReq{ShopId: 10, SkuId: 1, Threshold: 100000}); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("超范围 err = %v", err)
	}
	row, err := s.SetAlertThreshold(ctx, &inventory.AlertThresholdReq{ShopId: 10, SkuId: 1, Threshold: 120})
	if err != nil || row.GetAlertThreshold() != 120 || row.GetAvailable() != 100 || stockEvents(t, db, "stock.low") != 1 {
		t.Fatalf("调高阈值 = %+v, %v", row, err)
	}
	if _, err := s.SetAlertThreshold(ctx, &inventory.AlertThresholdReq{ShopId: 10, SkuId: 1, Threshold: 110}); err != nil || stockEvents(t, db, "stock.low") != 1 {
		t.Fatalf("仍在预警内不应重复提醒: %v", err)
	}
}

// 流水：按 id 倒序游标翻页；他店规格不可查。
func TestListLedgerCursor(t *testing.T) {
	s, _ := newService(t, nil)
	ctx := context.Background()
	for _, key := range []string{"l1", "l2", "l3"} {
		if _, err := s.AdjustStock(ctx, adjust(1, 1, key)); err != nil {
			t.Fatal(err)
		}
	}
	first, err := s.ListLedger(ctx, &inventory.LedgerReq{ShopId: 10, SkuId: 1, Limit: 2})
	if err != nil || len(first.GetItems()) != 2 || !first.GetHasMore() || first.GetItems()[0].GetBizNo() != "l3" || first.GetItems()[0].GetCreatedAtMs() == 0 {
		t.Fatalf("第一页 = %+v, %v", first, err)
	}
	cursor := first.GetItems()[1].GetId()
	second, err := s.ListLedger(ctx, &inventory.LedgerReq{ShopId: 10, SkuId: 1, Cursor: &cursor, Limit: 2})
	if err != nil || len(second.GetItems()) != 1 || second.GetHasMore() || second.GetItems()[0].GetBizNo() != "l1" || second.GetItems()[0].GetOperator() != "李店长" {
		t.Fatalf("第二页 = %+v, %v", second, err)
	}
	if _, err := s.ListLedger(ctx, &inventory.LedgerReq{ShopId: 20, SkuId: 1, Limit: 2}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店流水 err = %v", err)
	}
}

// 规格同步：新规格建库存行（已有的不覆盖），删除的规格不再出现、不可调整。
func TestSyncSkus(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	if _, err := s.SyncSkus(ctx, &inventory.SyncSkusReq{ShopId: 10, Items: []*inventory.StockInit{{SkuId: 1, Available: 7}, {SkuId: 4, Available: 3}}, RetiredSkuIds: []int64{2, 3}}); err != nil {
		t.Fatal(err)
	}
	if a, _, _ := stock(db, ctx, 1); a != 100 {
		t.Fatalf("已有库存被覆盖 = %d", a)
	}
	res, err := s.ListShopStock(ctx, &inventory.ShopStockReq{ShopId: 10, Page: 1, PageSize: 20})
	if err != nil || res.GetTotal() != 2 || res.GetItems()[1].GetSkuId() != 4 || res.GetItems()[1].GetAvailable() != 3 || res.GetLowCount() != 1 {
		t.Fatalf("同步后 = %+v, %v", res, err)
	}
	if _, err := s.AdjustStock(ctx, adjust(2, 1, "x")); !errs.Is(err, errs.NotFound) {
		t.Fatalf("已删除规格调整 err = %v", err)
	}
	// 他店的规格（sku 3 属于店铺 20）不会被本店标记删除；新建时已低于阈值的不补发预警。
	var retired bool
	if err := db.QueryRow(`SELECT retired FROM sku_stock WHERE sku_id=3`).Scan(&retired); err != nil || retired {
		t.Fatalf("他店规格被标记删除: %v", err)
	}
	if n := stockEvents(t, db, "stock.low"); n != 0 {
		t.Fatalf("新建规格发布预警 %d 次", n)
	}
}
