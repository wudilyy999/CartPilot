package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
)

func TestAgentStockFenceHoldsProductVersionUntilStockReceipt(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	rows, err := s.ListMerchantSkus(ctx, &product.MerchantSkusReq{ShopId: 10, SkuIds: []int64{1000}})
	if err != nil || len(rows.GetItems()) != 1 {
		t.Fatalf("规格事实: %v %v", rows, err)
	}
	sku := rows.Items[0]
	req := &product.AgentStockFenceReq{
		Adjustment: &inventory.AgentStockReq{Ref: &inventory.AgentStockRef{ShopId: 10, StaffId: 77, ProposalId: 82}, Fingerprint: strings.Repeat("a", 64),
			Lines: []*inventory.AgentStockLine{{SkuId: 1000, Version: 1, Available: 10, Delta: 2}}},
		Facts: []*product.AgentStockCatalogFact{{SkuId: sku.GetSkuId(), SpuId: sku.GetSpuId(), Version: sku.GetVersion(), Title: sku.GetTitle(), SpecLabel: sku.GetSpecLabel(), Status: sku.GetStatus()}},
	}
	calls := 0
	s.InventoryEffects = func(work context.Context, adj *inventory.AgentStockReq) (*inventory.AgentStockReceipt, error) {
		calls++
		if adj.GetPreconditionStatus() == "" {
			if adj.GetLeaseUntilMs() <= time.Now().UnixMilli() {
				t.Fatal("库存写入必须携带有效商品锁期限")
			}
			// 确认尚未获得库存回执时，另外的商品写事务必须等待事实锁。
			wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			defer cancel()
			_, err := s.db.ExecContext(wait, `UPDATE spu SET version=version+1 WHERE id=?`, sku.GetSpuId())
			if err == nil || !strings.Contains(err.Error(), "AGENT_STOCK_FENCE_PENDING") {
				t.Fatalf("商品事实锁未生效: %v", err)
			}
			// 冻结必须立即影响商品可见性，不等待已经受理的库存确认。
			if _, err := s.db.ExecContext(ctx, `UPDATE shop SET status='frozen' WHERE id=10`); err != nil {
				t.Fatalf("在途库存确认不能阻断店铺冻结: %v", err)
			}
			return &inventory.AgentStockReceipt{Status: "executed", Fingerprint: adj.GetFingerprint()}, nil
		}
		return &inventory.AgentStockReceipt{Status: adj.GetPreconditionStatus(), Fingerprint: adj.GetFingerprint()}, nil
	}
	out, err := s.ExecuteAgentStockFenced(ctx, req)
	if err != nil || out.GetStatus() != "executed" {
		t.Fatalf("写入回执 %v %v", out, err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE shop SET status='active' WHERE id=10`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE spu SET version=version+1 WHERE id=?`, sku.GetSpuId()); err != nil {
		t.Fatal(err)
	}
	req.Adjustment.Ref.ProposalId++
	out, err = s.ExecuteAgentStockFenced(ctx, req)
	if err != nil || out.GetStatus() != "stale" || calls != 2 {
		t.Fatalf("商品版本变化必须持久化 stale: %v %v, calls=%d", out, err, calls)
	}
	// 模拟原库存响应不明确，仲裁只能执行同一回执键的失败终态。
	rows, err = s.ListMerchantSkus(ctx, &product.MerchantSkusReq{ShopId: 10, SkuIds: []int64{1000}})
	if err != nil {
		t.Fatal(err)
	}
	req.Facts[0].Version = rows.Items[0].GetVersion()
	req.Adjustment.Ref.ProposalId++
	calls = 0
	s.InventoryEffects = func(_ context.Context, adj *inventory.AgentStockReq) (*inventory.AgentStockReceipt, error) {
		calls++
		if calls == 1 {
			return nil, context.DeadlineExceeded
		}
		if adj.GetPreconditionStatus() != "failed" || adj.GetFingerprint() != req.Adjustment.GetFingerprint() {
			t.Fatalf("未知结果只可仲裁原回执: %v", adj)
		}
		wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		if _, err := s.db.ExecContext(wait, `UPDATE spu SET version=version+1 WHERE id=?`, sku.GetSpuId()); err == nil || !strings.Contains(err.Error(), "AGENT_STOCK_FENCE_PENDING") {
			t.Fatalf("仲裁期间商品锁应仍在: %v", err)
		}
		return &inventory.AgentStockReceipt{Status: "failed", Fingerprint: adj.GetFingerprint()}, nil
	}
	out, err = s.ExecuteAgentStockFenced(ctx, req)
	if err != nil || out.GetStatus() != "failed" || calls != 2 {
		t.Fatalf("原回执仲裁 %v %v calls=%d", out, err, calls)
	}

	req.Adjustment.Ref.ProposalId++
	s.InventoryEffects = func(_ context.Context, _ *inventory.AgentStockReq) (*inventory.AgentStockReceipt, error) {
		return nil, context.DeadlineExceeded
	}
	if _, err := s.ExecuteAgentStockFenced(ctx, req); err == nil {
		t.Fatal("未知结果必须保留持久约束")
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE spu SET version=version+1 WHERE id=?`, sku.GetSpuId()); err == nil || !strings.Contains(err.Error(), "AGENT_STOCK_FENCE_PENDING") {
		t.Fatalf("进程中断仍须保护商品事实: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE product_agent_stock_fence SET reconcile_at=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND`); err != nil {
		t.Fatal(err)
	}
	s.InventoryEffects = func(_ context.Context, adj *inventory.AgentStockReq) (*inventory.AgentStockReceipt, error) {
		if adj.GetPreconditionStatus() != "failed" {
			t.Fatal("恢复只能仲裁原键")
		}
		return &inventory.AgentStockReceipt{Status: "failed", Fingerprint: adj.GetFingerprint()}, nil
	}
	if err := s.ReconcileStockFences(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE spu SET version=version+1 WHERE id=?`, sku.GetSpuId()); err != nil {
		t.Fatalf("终态后应释放商品约束: %v", err)
	}

	// 冻结不等待已受理的库存回执。冻结后新确认不能创建事实约束或修改库存。
	rows, err = s.ListMerchantSkus(ctx, &product.MerchantSkusReq{ShopId: 10, SkuIds: []int64{1000}})
	if err != nil {
		t.Fatal(err)
	}
	req.Facts[0].Version = rows.Items[0].GetVersion()
	req.Adjustment.Ref.ProposalId++
	if _, err := s.db.ExecContext(ctx, `UPDATE shop SET status='frozen' WHERE id=10`); err != nil {
		t.Fatal(err)
	}
	s.InventoryEffects = func(_ context.Context, adj *inventory.AgentStockReq) (*inventory.AgentStockReceipt, error) {
		if adj.GetPreconditionStatus() != "stale" {
			t.Fatal("冻结后的新确认不能修改库存")
		}
		return &inventory.AgentStockReceipt{Status: "stale", Fingerprint: adj.GetFingerprint()}, nil
	}
	out, err = s.ExecuteAgentStockFenced(ctx, req)
	if err != nil || out.GetStatus() != "stale" {
		t.Fatalf("冻结后新库存确认 %v %v", out, err)
	}

}
