package service

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func agentPriceRequest(t *testing.T, s *Service, proposal int64, items ...*product.PriceItem) *product.AgentPriceReq {
	t.Helper()
	preview, err := s.PreviewAgentPrice(t.Context(), &product.PreviewAgentPriceReq{ShopId: 10, Items: items})
	if err != nil || len(preview.GetLines()) != len(items) {
		t.Fatalf("预览：%+v %v", preview, err)
	}
	return &product.AgentPriceReq{
		Ref:         &product.AgentPriceRef{ShopId: 10, StaffId: 77, ProposalId: proposal},
		Fingerprint: strings.Repeat("a", 64), Lines: preview.GetLines(),
	}
}

func assertAgentPrices(t *testing.T, s *Service, expected map[int64]int64) {
	t.Helper()
	for id, want := range expected {
		var got int64
		if err := s.db.QueryRowContext(t.Context(), `SELECT price_cents FROM sku WHERE id=?`, id).Scan(&got); err != nil || got != want {
			t.Fatalf("规格 %d 价格=%d，期望 %d，err=%v", id, got, want, err)
		}
	}
}

func TestAgentPriceInputValidation(t *testing.T) {
	s := &Service{}
	ctx := t.Context()
	item := &product.PriceItem{SkuId: 1000, PriceCents: 100}
	for _, req := range []*product.PreviewAgentPriceReq{
		nil, {}, {ShopId: 10}, {ShopId: 10, Items: []*product.PriceItem{nil}},
		{ShopId: 10, Items: []*product.PriceItem{item, item}},
		{ShopId: 10, Items: []*product.PriceItem{{SkuId: 0, PriceCents: 100}}},
		{ShopId: 10, Items: []*product.PriceItem{{SkuId: 1000, PriceCents: maxPriceCents + 1}}},
		{ShopId: 10, Items: make([]*product.PriceItem, 101)},
	} {
		if _, err := s.PreviewAgentPrice(ctx, req); !hasCode(err, "INVALID_ARGUMENT") {
			t.Fatalf("预览无效输入：%+v %v", req, err)
		}
	}
	for _, req := range []*product.AgentPriceReq{
		nil, {}, {Ref: &product.AgentPriceRef{ShopId: 10, StaffId: 77, ProposalId: 1}, Fingerprint: strings.Repeat("z", 64), Lines: []*product.AgentPriceLine{{SkuId: 1000}}},
		{Ref: &product.AgentPriceRef{ShopId: 10, StaffId: 77, ProposalId: 1}, Fingerprint: strings.Repeat("a", 64), Lines: []*product.AgentPriceLine{nil}},
	} {
		if _, err := s.ExecuteAgentPrice(ctx, req); !hasCode(err, "INVALID_ARGUMENT") {
			t.Fatalf("执行无效输入：%+v %v", req, err)
		}
	}
}

func TestAgentPriceAtomicReceiptAndSearch(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	before, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	req := agentPriceRequest(t, s, 1, &product.PriceItem{SkuId: 1010, PriceCents: 35000},
		&product.PriceItem{SkuId: 1001, PriceCents: 21000}, &product.PriceItem{SkuId: 1000, PriceCents: 20000})
	if line := req.Lines[0]; *line != (product.AgentPriceLine{SkuId: 1000, SpuId: 100, Version: 1, BeforeCents: 89900, PriceCents: 20000, Title: "降噪耳机 Pro", SpecLabel: "黑"}) {
		t.Fatalf("真实预览：%+v", line)
	}
	if req.Lines[1].SpecLabel != "白" || req.Lines[1].Version != req.Lines[0].Version {
		t.Fatalf("同 SPU 规格：%+v", req.Lines[1])
	}
	assertAgentPrices(t, s, map[int64]int64{1000: 89900, 1001: 99900, 1010: 29900})
	if out, err := s.GetAgentPriceReceipt(ctx, req.Ref); err != nil || out.GetStatus() != "not_found" {
		t.Fatalf("预览不应产生回执：%+v %v", out, err)
	}
	slices.Reverse(req.Lines)
	if out, err := s.ExecuteAgentPrice(ctx, req); err != nil || out.GetStatus() != "executed" || out.GetFingerprint() != req.Fingerprint {
		t.Fatalf("执行：%+v %v", out, err)
	}
	slices.Reverse(req.Lines)
	if out, err := s.ExecuteAgentPrice(ctx, req); err != nil || out.GetStatus() != "executed" {
		t.Fatalf("重试：%+v %v", out, err)
	}
	assertAgentPrices(t, s, map[int64]int64{1000: 20000, 1001: 21000, 1010: 35000})
	var logs int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM price_change_log WHERE actor='77'`).Scan(&logs); err != nil || logs != 3 || s.outboxCount(t, "product.price_changed") != 3 {
		t.Fatalf("流水或事件数量=%d err=%v", logs, err)
	}
	for _, id := range []int64{100, 101} {
		var version int64
		if err := s.db.QueryRowContext(ctx, `SELECT version FROM spu WHERE id=?`, id).Scan(&version); err != nil || version != 2 {
			t.Fatalf("SPU %d 版本=%d err=%v", id, version, err)
		}
	}
	if out, err := s.GetAgentPriceReceipt(ctx, req.Ref); err != nil || out.GetStatus() != "executed" || out.GetFingerprint() != req.Fingerprint {
		t.Fatalf("查回执：%+v %v", out, err)
	}
	for _, ref := range []*product.AgentPriceRef{{ShopId: 20, StaffId: 77, ProposalId: 1}, {ShopId: 10, StaffId: 78, ProposalId: 1}} {
		if out, err := s.GetAgentPriceReceipt(ctx, ref); err != nil || out.GetStatus() != "not_found" {
			t.Fatalf("跨店或员工回执：%+v %v", out, err)
		}
	}
	req.Lines[0].PriceCents++
	if _, err := s.ExecuteAgentPrice(ctx, req); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("同指纹不同载荷：%v", err)
	}
	req.Lines[0].PriceCents--
	req.Fingerprint = strings.Repeat("b", 64)
	if _, err := s.ExecuteAgentPrice(ctx, req); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("不同指纹：%v", err)
	}
	after, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	changes, err := s.ListSearchChanges(ctx, &product.SearchChangesReq{AfterSeq: before.Seq, ThroughSeq: after.Seq})
	if err != nil || len(changes.GetItems()) != 2 {
		t.Fatalf("搜索变更：%+v %v", changes, err)
	}
	for _, change := range changes.GetItems() {
		want := map[int64]int64{100: 20000, 101: 35000}[change.SpuId]
		doc := change.GetDocument()
		if doc == nil || doc.GetPriceCents() != want || !doc.GetInStock() {
			t.Fatalf("索引投影：%+v", change)
		}
	}
	search, err := s.Search(ctx, &product.SearchReq{Q: strPtr("耳机"), Sort: strPtr("price_asc")})
	if err != nil || len(search.GetItems()) != 2 || search.GetItems()[0].GetId() != 100 || search.GetItems()[0].GetPriceCents() != 20000 {
		t.Fatalf("搜索全量排序：%+v %v", search, err)
	}
	noop := agentPriceRequest(t, s, 2, &product.PriceItem{SkuId: 1000, PriceCents: 20000})
	if out, err := s.ExecuteAgentPrice(ctx, noop); err != nil || out.GetStatus() != "executed" {
		t.Fatalf("原价不变：%+v %v", out, err)
	}
	if n := s.outboxCount(t, "product.price_changed"); n != 3 {
		t.Fatalf("原价不变产生额外改价事件：%d", n)
	}
	if n := s.outboxCount(t, "product.skus_changed"); n != 0 {
		t.Fatalf("改价不应变更库存规格，事件数=%d", n)
	}
}

func TestAgentPriceStaleWholeBatch(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	if _, err := s.PreviewAgentPrice(ctx, &product.PreviewAgentPriceReq{ShopId: 10, Items: []*product.PriceItem{{SkuId: 1000, PriceCents: 100}, {SkuId: 1020, PriceCents: 100}}}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店 SKU 预览：%v", err)
	}
	// 即使执行端直接提交他店 SKU 的快照，也不能修改本店或他店的任何一条。
	foreign := agentPriceRequest(t, s, 100, &product.PriceItem{SkuId: 1000, PriceCents: 100})
	foreign.Lines = append(foreign.Lines, &product.AgentPriceLine{SkuId: 1020, SpuId: 102, Version: 1, BeforeCents: 11800, PriceCents: 100, Title: "粗陶马克杯"})
	if out, err := s.ExecuteAgentPrice(ctx, foreign); err != nil || out.GetStatus() != "stale" {
		t.Fatalf("他店 SKU 执行：%+v %v", out, err)
	}
	assertAgentPrices(t, s, map[int64]int64{1000: 89900, 1020: 11800})
	exec := func(t *testing.T, q string) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for i, c := range []struct{ name, change, restore string }{
		{"版本", "UPDATE spu SET version=version+1 WHERE id=101", "UPDATE spu SET version=1 WHERE id=101"},
		{"状态", "UPDATE spu SET status='in_warehouse',version=version+1 WHERE id=101", "UPDATE spu SET status='on_sale',version=1 WHERE id=101"},
		{"标题", "UPDATE spu SET title='变更商品' WHERE id=101", "UPDATE spu SET title='入门耳机' WHERE id=101"},
		{"规格", "UPDATE sku SET spec=JSON_OBJECT('颜色','蓝') WHERE id=1001", "UPDATE sku SET spec=JSON_OBJECT('颜色','白') WHERE id=1001"},
		{"价格", "UPDATE sku SET price_cents=25000 WHERE id=1010", "UPDATE sku SET price_cents=29900 WHERE id=1010"},
		{"归属", "UPDATE sku SET shop_id=20 WHERE id=1010", "UPDATE sku SET shop_id=10 WHERE id=1010"},
		{"商品归属", "UPDATE spu SET shop_id=20 WHERE id=101", "UPDATE spu SET shop_id=10 WHERE id=101"},
		{"删除", "UPDATE sku SET status='deleted' WHERE id=1010", "UPDATE sku SET status='active' WHERE id=1010"},
		{"冻结", "UPDATE shop SET status='frozen' WHERE id=10", "UPDATE shop SET status='active' WHERE id=10"},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := agentPriceRequest(t, s, int64(i+1), &product.PriceItem{SkuId: 1000, PriceCents: 100}, &product.PriceItem{SkuId: 1001, PriceCents: 200}, &product.PriceItem{SkuId: 1010, PriceCents: 300})
			exec(t, c.change)
			if out, err := s.ExecuteAgentPrice(ctx, req); err != nil || out.GetStatus() != "stale" {
				t.Fatalf("陈旧批次：%+v %v", out, err)
			}
			assertAgentPrices(t, s, map[int64]int64{1000: 89900, 1001: 99900})
			if out, err := s.GetAgentPriceReceipt(ctx, req.Ref); err != nil || out.GetStatus() != "stale" || out.GetFingerprint() != req.Fingerprint {
				t.Fatalf("陈旧回执：%+v %v", out, err)
			}
			exec(t, c.restore)
			if out, err := s.ExecuteAgentPrice(ctx, req); err != nil || out.GetStatus() != "stale" {
				t.Fatalf("恢复事实后原回执：%+v %v", out, err)
			}
		})
	}
	exec(t, "UPDATE sku SET status='deleted' WHERE id=1010")
	if _, err := s.PreviewAgentPrice(ctx, &product.PreviewAgentPriceReq{ShopId: 10, Items: []*product.PriceItem{{SkuId: 1010, PriceCents: 100}}}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("已删除规格预览：%v", err)
	}
	if n := s.outboxCount(t, "product.price_changed"); n != 0 {
		t.Fatalf("陈旧批次价格事件=%d", n)
	}
}

func TestAgentPriceRollbackAndRetry(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	req := agentPriceRequest(t, s, 1, &product.PriceItem{SkuId: 1000, PriceCents: 100}, &product.PriceItem{SkuId: 1010, PriceCents: 200})
	before, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER reject_second_price BEFORE INSERT ON price_change_log FOR EACH ROW
BEGIN IF NEW.sku_id=1010 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test price rollback'; END IF; END`); err != nil {
		t.Fatal(err)
	}
	if out, err := s.ExecuteAgentPrice(ctx, req); err != nil || out.GetStatus() != "failed" || out.GetFingerprint() != req.Fingerprint {
		t.Fatalf("确定回滚：%+v %v", out, err)
	}
	assertAgentPrices(t, s, map[int64]int64{1000: 89900, 1010: 29900})
	after, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil || after.Seq != before.Seq || s.outboxCount(t, "product.price_changed") != 0 {
		t.Fatalf("回滚搜索日志或事件：%+v %v", after, err)
	}
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM price_change_log").Scan(&count); err != nil || count != 0 {
		t.Fatalf("回滚流水：%d %v", count, err)
	}
	if _, err := s.db.ExecContext(ctx, "DROP TRIGGER reject_second_price"); err != nil {
		t.Fatal(err)
	}
	if out, err := s.GetAgentPriceReceipt(ctx, req.Ref); err != nil || out.GetStatus() != "failed" {
		t.Fatalf("失败回执：%+v %v", out, err)
	}
	if out, err := s.ExecuteAgentPrice(ctx, req); err != nil || out.GetStatus() != "failed" {
		t.Fatalf("失败重试：%+v %v", out, err)
	}
	fresh := agentPriceRequest(t, s, 2, &product.PriceItem{SkuId: 1000, PriceCents: 100}, &product.PriceItem{SkuId: 1010, PriceCents: 200})
	if out, err := s.ExecuteAgentPrice(ctx, fresh); err != nil || out.GetStatus() != "executed" {
		t.Fatalf("新提案：%+v %v", out, err)
	}
}

func TestAgentPriceConcurrent(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	first := agentPriceRequest(t, s, 1, &product.PriceItem{SkuId: 1000, PriceCents: 100}, &product.PriceItem{SkuId: 1010, PriceCents: 200})
	second := agentPriceRequest(t, s, 2, &product.PriceItem{SkuId: 1000, PriceCents: 300}, &product.PriceItem{SkuId: 1010, PriceCents: 400})
	var wg sync.WaitGroup
	start := make(chan struct{})
	statuses := make([]string, 3)
	for i, req := range []*product.AgentPriceReq{first, first, second} {
		wg.Go(func() {
			<-start
			out, err := s.ExecuteAgentPrice(ctx, req)
			if err != nil {
				t.Errorf("并发执行：%v", err)
				return
			}
			statuses[i] = out.GetStatus()
		})
	}
	close(start)
	wg.Wait()
	if statuses[0] != statuses[1] {
		t.Fatalf("同提案终态不同：%v", statuses)
	}
	switch {
	case statuses[0] == "executed" && statuses[2] == "stale":
		assertAgentPrices(t, s, map[int64]int64{1000: 100, 1010: 200})
	case statuses[0] == "stale" && statuses[2] == "executed":
		assertAgentPrices(t, s, map[int64]int64{1000: 300, 1010: 400})
	default:
		t.Fatalf("竞争终态：%v", statuses)
	}
	if n := s.outboxCount(t, "product.price_changed"); n != 2 {
		t.Fatalf("重复或部分事件：%d", n)
	}
}
