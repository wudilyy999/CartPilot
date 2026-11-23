package service

import (
	"context"
	"database/sql"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func previewStock(t *testing.T, s *Service, proposal int64, items ...*inventory.AgentStockItem) *inventory.AgentStockReq {
	t.Helper()
	out, err := s.PreviewAgentStock(context.Background(), &inventory.PreviewAgentStockReq{ShopId: 10, Items: items})
	if err != nil {
		t.Fatal(err)
	}
	return &inventory.AgentStockReq{
		Ref:         &inventory.AgentStockRef{ShopId: 10, StaffId: 20, ProposalId: proposal},
		Fingerprint: strings.Repeat("a", 64),
		Lines:       out.Lines,
	}
}

func assertStockReceipt(t *testing.T, s *Service, req *inventory.AgentStockReq, status string) {
	t.Helper()
	out, err := s.ExecuteAgentStock(context.Background(), req)
	if err != nil || out.GetStatus() != status || out.GetFingerprint() != req.Fingerprint {
		t.Fatalf("执行回执 = %+v, %v，期望 %s", out, err, status)
	}
	out, err = s.GetAgentStockReceipt(context.Background(), req.Ref)
	if err != nil || out.GetStatus() != status || out.GetFingerprint() != req.Fingerprint {
		t.Fatalf("持久回执 = %+v, %v，期望 %s", out, err, status)
	}
}

func assertAgentStock(t *testing.T, db *sql.DB, sku, version int64, available, reserved, sold int32) {
	t.Helper()
	var actual inventory.AgentStockLine
	if err := db.QueryRow(`SELECT version,available,reserved,sold FROM sku_stock WHERE sku_id=?`, sku).
		Scan(&actual.Version, &actual.Available, &actual.Reserved, &actual.Sold); err != nil {
		t.Fatal(err)
	}
	if actual != (inventory.AgentStockLine{Version: version, Available: available, Reserved: reserved, Sold: sold}) {
		t.Fatalf("SKU %d 库存 = %+v", sku, actual)
	}
}

func TestAgentStockPreviewValidation(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	if _, err := db.Exec(`UPDATE sku_stock SET available=? WHERE sku_id=1`, math.MaxInt32); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		shop  int64
		items []*inventory.AgentStockItem
		want  *errs.Error
	}{
		{"空批次", 10, nil, errs.Invalid("")},
		{"无效店铺", 0, []*inventory.AgentStockItem{{SkuId: 1, Delta: 1}}, errs.Invalid("")},
		{"重复规格", 10, []*inventory.AgentStockItem{{SkuId: 1, Delta: -1}, {SkuId: 1, Delta: -1}}, errs.Invalid("")},
		{"超限批次", 10, make([]*inventory.AgentStockItem, 101), errs.Invalid("")},
		{"零调整", 10, []*inventory.AgentStockItem{{SkuId: 1}}, errs.Invalid("")},
		{"超限调整", 10, []*inventory.AgentStockItem{{SkuId: 1, Delta: -1000000}}, errs.Invalid("")},
		{"溢出", 10, []*inventory.AgentStockItem{{SkuId: 1, Delta: 1}}, errs.Invalid("")},
		{"可售不足", 10, []*inventory.AgentStockItem{{SkuId: 2, Delta: -6}}, errs.Invalid("")},
		{"他店规格", 10, []*inventory.AgentStockItem{{SkuId: 1, Delta: -1}, {SkuId: 3, Delta: 1}}, errs.NotFound},
		{"缺失规格", 10, []*inventory.AgentStockItem{{SkuId: 4, Delta: 1}}, errs.NotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.PreviewAgentStock(ctx, &inventory.PreviewAgentStockReq{ShopId: tc.shop, Items: tc.items}); !errs.Is(err, tc.want) {
				t.Fatalf("预览 = %v, 期望 %v", err, tc.want)
			}
		})
	}
	if _, err := s.SyncSkus(ctx, &inventory.SyncSkusReq{ShopId: 10, RetiredSkuIds: []int64{2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PreviewAgentStock(ctx, &inventory.PreviewAgentStockReq{ShopId: 10, Items: []*inventory.AgentStockItem{{SkuId: 2, Delta: 1}}}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("已删除规格 = %v", err)
	}
}

func TestAgentStockExecuteAndRetry(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	// 从真实预占和已售事实预览，两个字段均须保留。
	if _, err := s.Reserve(ctx, req(trade, time.Now().Add(time.Hour), item(1, 4))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Confirm(ctx, req(trade, time.Now(), item(1, 4))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reserve(ctx, req("another", time.Now().Add(time.Hour), item(1, 6))); err != nil {
		t.Fatal(err)
	}
	// 手动请求可使用相同业务号，两个幂等命名空间互不干扰。
	if _, err := s.AdjustStock(ctx, adjust(2, 1, "agent:10:20:30")); err != nil {
		t.Fatal(err)
	}
	r := previewStock(t, s, 30, &inventory.AgentStockItem{SkuId: 2, Delta: -6}, &inventory.AgentStockItem{SkuId: 1, Delta: -80})
	if *r.Lines[0] != (inventory.AgentStockLine{SkuId: 1, Version: 4, Available: 90, Reserved: 6, Sold: 4, Delta: -80}) || r.Lines[1].SkuId != 2 {
		t.Fatalf("库存事实 = %+v", r.Lines)
	}
	assertAgentStock(t, db, 1, 4, 90, 6, 4)
	assertAgentStock(t, db, 2, 2, 6, 0, 0)
	if out, err := s.GetAgentStockReceipt(ctx, r.Ref); err != nil || out.GetStatus() != "not_found" {
		t.Fatalf("执行前回执 = %+v, %v", out, err)
	}
	for _, line := range r.Lines {
		if err := s.rdb.Set(ctx, s.availKey(line.SkuId), line.Available, time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
	}
	assertStockReceipt(t, s, r, "executed")
	// 同一载荷改变顺序仍返回原回执。
	r.Lines[0], r.Lines[1] = r.Lines[1], r.Lines[0]
	assertStockReceipt(t, s, r, "executed")
	assertAgentStock(t, db, 1, 5, 10, 6, 4)
	assertAgentStock(t, db, 2, 3, 0, 0, 0)
	for _, line := range r.Lines {
		if n, err := s.rdb.Exists(ctx, s.availKey(line.SkuId)).Result(); err != nil || n != 0 {
			t.Fatalf("SKU %d 缓存仍存在: %d, %v", line.SkuId, n, err)
		}
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM stock_ledger WHERE biz_type='agent_adjust' AND biz_no='agent:10:20:30'
AND operator='20' AND reason='商家助手确认调整' AND delta_reserved=0 AND delta_sold=0`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("调整流水 = %d, %v", count, err)
	}
	if n := stockEvents(t, db, "stock.low"); n != 2 {
		t.Fatalf("库存预警事件 = %d", n)
	}
	ledger, err := s.ListLedger(ctx, &inventory.LedgerReq{ShopId: 10, SkuId: 2, Limit: 10})
	if err != nil || len(ledger.Items) != 2 || ledger.Items[0].BizType != "adjust" || ledger.Items[0].Reason != "商家助手确认调整" {
		t.Fatalf("商家流水 = %+v, %v", ledger, err)
	}
	r.Lines[0].Delta = -5
	if _, err := s.ExecuteAgentStock(ctx, r); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("不同载荷复用回执 = %v", err)
	}
	r.Lines[0].Delta = -6
	r.Fingerprint = strings.Repeat("b", 64)
	if _, err := s.ExecuteAgentStock(ctx, r); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("不同指纹复用回执 = %v", err)
	}
	// 不同员工的同一提案独立，补货告警按现有规则发布。
	next := previewStock(t, s, 30, &inventory.AgentStockItem{SkuId: 2, Delta: 7})
	next.Ref.StaffId = 21
	assertStockReceipt(t, s, next, "executed")
	if n := stockEvents(t, db, "stock.restocked"); n != 1 {
		t.Fatalf("到货事件 = %d", n)
	}
}

func TestAgentStockStaleIsAtomic(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *Service, *sql.DB)
	}{
		{"归属变化", func(t *testing.T, s *Service, db *sql.DB) {
			if _, err := db.Exec(`UPDATE sku_stock SET shop_id=20 WHERE sku_id=2`); err != nil {
				t.Fatal(err)
			}
		}},
		{"已删除", func(t *testing.T, s *Service, db *sql.DB) {
			if _, err := s.SyncSkus(context.Background(), &inventory.SyncSkusReq{ShopId: 10, RetiredSkuIds: []int64{2}}); err != nil {
				t.Fatal(err)
			}
		}},
		{"可售变化", func(t *testing.T, s *Service, db *sql.DB) {
			if _, err := db.Exec(`UPDATE sku_stock SET available=4 WHERE sku_id=2`); err != nil {
				t.Fatal(err)
			}
		}},
		{"锁定变化", func(t *testing.T, s *Service, db *sql.DB) {
			if _, err := db.Exec(`UPDATE sku_stock SET reserved=1 WHERE sku_id=2`); err != nil {
				t.Fatal(err)
			}
		}},
		{"售出变化", func(t *testing.T, s *Service, db *sql.DB) {
			if _, err := db.Exec(`UPDATE sku_stock SET sold=1 WHERE sku_id=2`); err != nil {
				t.Fatal(err)
			}
		}},
		{"ABA", func(t *testing.T, s *Service, db *sql.DB) {
			for i, delta := range []int32{1, -1} {
				if _, err := s.AdjustStock(context.Background(), adjust(2, delta, string(rune('a'+i)))); err != nil {
					t.Fatal(err)
				}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db := newService(t, nil)
			r := previewStock(t, s, 30, &inventory.AgentStockItem{SkuId: 1, Delta: -2}, &inventory.AgentStockItem{SkuId: 2, Delta: 2})
			tc.change(t, s, db)
			assertStockReceipt(t, s, r, "stale")
			assertStockReceipt(t, s, r, "stale")
			assertAgentStock(t, db, 1, 1, 100, 0, 0)
			var count int
			if err := db.QueryRow(`SELECT COUNT(*) FROM stock_ledger WHERE biz_type='agent_adjust'`).Scan(&count); err != nil || count != 0 {
				t.Fatalf("过期批次产生流水 = %d, %v", count, err)
			}
		})
	}
}

func TestAgentStockFailedPersistsAfterRollback(t *testing.T) {
	s, db := newService(t, nil)
	r := previewStock(t, s, 30, &inventory.AgentStockItem{SkuId: 1, Delta: -95}, &inventory.AgentStockItem{SkuId: 2, Delta: 2})
	// 第二行流水失败，此时第一行库存、流水、预警已经在事务内写入。
	if _, err := db.Exec(`CREATE TRIGGER fail_second_ledger BEFORE INSERT ON stock_ledger FOR EACH ROW
BEGIN IF NEW.sku_id=2 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test failure'; END IF; END`); err != nil {
		t.Fatal(err)
	}
	assertStockReceipt(t, s, r, "failed")
	assertAgentStock(t, db, 1, 1, 100, 0, 0)
	assertAgentStock(t, db, 2, 1, 5, 0, 0)
	if n := stockEvents(t, db, "stock.low"); n != 0 {
		t.Fatalf("回滚后预警事件 = %d", n)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM stock_ledger`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("回滚后流水 = %d, %v", count, err)
	}
	if _, err := db.Exec(`DROP TRIGGER fail_second_ledger`); err != nil {
		t.Fatal(err)
	}
	assertStockReceipt(t, s, r, "failed")
}

func TestAgentStockConcurrent(t *testing.T) {
	s, db := newService(t, nil)
	r := previewStock(t, s, 30, &inventory.AgentStockItem{SkuId: 2, Delta: 3}, &inventory.AgentStockItem{SkuId: 1, Delta: -2})
	other := *r
	other.Ref = &inventory.AgentStockRef{ShopId: 10, StaffId: 20, ProposalId: 31}
	// 两个不同提案竞争同一库存，并发重试各自必须得到同一个终态。
	var wg sync.WaitGroup
	results := make([]string, 8)
	for i := range results {
		wg.Go(func() {
			input := r
			if i%2 == 1 {
				input = &other
			}
			out, err := s.ExecuteAgentStock(context.Background(), input)
			if err != nil {
				t.Error(err)
				return
			}
			results[i] = out.Status
		})
	}
	wg.Wait()
	if !((results[0] == "executed" && results[1] == "stale") || (results[1] == "executed" && results[0] == "stale")) {
		t.Fatalf("并发提案终态 = %v", results)
	}
	for i, result := range results {
		if result != results[i%2] {
			t.Fatalf("同一提案回执不一致 = %v", results)
		}
	}
	assertAgentStock(t, db, 1, 2, 98, 0, 0)
	assertAgentStock(t, db, 2, 2, 8, 0, 0)
}

func TestAgentStockExecuteValidation(t *testing.T) {
	// 无效输入必须在访问数据库前拒绝。
	s := new(Service)
	for _, tc := range []struct {
		name   string
		mutate func(*inventory.AgentStockReq)
	}{
		{"空范围", func(r *inventory.AgentStockReq) { r.Ref = nil }},
		{"无效员工", func(r *inventory.AgentStockReq) { r.Ref.StaffId = 0 }},
		{"无效提案", func(r *inventory.AgentStockReq) { r.Ref.ProposalId = 0 }},
		{"无效指纹", func(r *inventory.AgentStockReq) { r.Fingerprint = strings.Repeat("z", 64) }},
		{"空批次", func(r *inventory.AgentStockReq) { r.Lines = nil }},
		{"超限批次", func(r *inventory.AgentStockReq) { r.Lines = make([]*inventory.AgentStockLine, 101) }},
		{"重复规格", func(r *inventory.AgentStockReq) { r.Lines = append(r.Lines, r.Lines[0]) }},
		{"无效版本", func(r *inventory.AgentStockReq) { r.Lines[0].Version = 0 }},
		{"可售不足", func(r *inventory.AgentStockReq) { r.Lines[0].Delta = -6 }},
		{"溢出", func(r *inventory.AgentStockReq) { r.Lines[0].Available, r.Lines[0].Delta = math.MaxInt32, 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &inventory.AgentStockReq{
				Ref:         &inventory.AgentStockRef{ShopId: 10, StaffId: 20, ProposalId: 30},
				Fingerprint: strings.Repeat("a", 64),
				Lines:       []*inventory.AgentStockLine{{SkuId: 2, Version: 1, Available: 5, Delta: 1}},
			}
			tc.mutate(r)
			if _, err := s.ExecuteAgentStock(context.Background(), r); !errs.Is(err, errs.Invalid("")) {
				t.Fatalf("无效执行请求 = %v", err)
			}
		})
	}
}

func TestAgentStockExecuteOwnershipAndReceiptScope(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	r := previewStock(t, s, 30, &inventory.AgentStockItem{SkuId: 1, Delta: -1})
	// 混入其他店铺的真实库存事实，整批仍须拒绝。
	r.Lines = append(r.Lines, &inventory.AgentStockLine{SkuId: 3, Version: 1, Delta: 1})
	assertStockReceipt(t, s, r, "stale")
	assertAgentStock(t, db, 1, 1, 100, 0, 0)
	assertAgentStock(t, db, 3, 1, 0, 0, 0)
	for _, ref := range []*inventory.AgentStockRef{
		{ShopId: 20, StaffId: 20, ProposalId: 30},
		{ShopId: 10, StaffId: 21, ProposalId: 30},
	} {
		out, err := s.GetAgentStockReceipt(ctx, ref)
		if err != nil || out.GetStatus() != "not_found" {
			t.Fatalf("其他范围回执 = %+v, %v", out, err)
		}
	}
	r.Ref.ShopId = 20
	r.Lines = r.Lines[1:]
	assertStockReceipt(t, s, r, "executed")
	assertAgentStock(t, db, 3, 2, 1, 0, 0)
}

func TestAgentStockProductChangedPersistsStale(t *testing.T) {
	s, db := newService(t, nil)
	req := previewStock(t, s, 81, &inventory.AgentStockItem{SkuId: 1, Delta: 2})
	before := req.Lines[0]
	req.PreconditionStatus = new("stale")
	assertStockReceipt(t, s, req, "stale")
	req.PreconditionStatus = nil
	assertStockReceipt(t, s, req, "stale")
	assertAgentStock(t, db, before.SkuId, before.Version, before.Available, before.Reserved, before.Sold)
}

func TestAgentStockExpiredFenceCannotMutate(t *testing.T) {
	s, db := newService(t, nil)
	req := previewStock(t, s, 83, &inventory.AgentStockItem{SkuId: 1, Delta: 2})
	before := req.Lines[0]
	req.LeaseUntilMs = new(time.Now().Add(-time.Second).UnixMilli())
	assertStockReceipt(t, s, req, "failed")
	req.LeaseUntilMs = nil
	assertStockReceipt(t, s, req, "failed")
	assertAgentStock(t, db, before.SkuId, before.Version, before.Available, before.Reserved, before.Sold)
}
