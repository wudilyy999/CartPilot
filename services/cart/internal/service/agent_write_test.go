package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/go-sql-driver/mysql"
)

func stubAgentCartSkus(_ context.Context, req *product.GetSkusReq) (*product.SkuSnapshots, error) {
	out := &product.SkuSnapshots{}
	for _, id := range req.GetSkuIds() {
		item := addReq(7, id, 1).GetItem()
		out.Items = append(out.Items, &product.SkuSnapshot{SkuId: id, SpuId: item.GetSpuId(), ShopId: item.GetShopId(), Title: item.GetTitle(), Image: item.GetImage(), PriceCents: item.GetPriceCents(), PurchaseLimit: item.GetPurchaseLimit()})
	}
	return out, nil
}

func stubAgentCartStock(_ context.Context, req *inventory.ListSkusReq) (*inventory.GetStockResp, error) {
	out := &inventory.GetStockResp{}
	for _, id := range req.GetSkuIds() {
		out.Items = append(out.Items, &inventory.StockView{SkuId: id, Available: 20})
	}
	return out, nil
}

func newAgentCartFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.s.GetSkus, f.s.GetStock = stubAgentCartSkus, stubAgentCartStock
	return f
}

func TestAgentCartWriteAtomicReceipt(t *testing.T) {
	f := newAgentCartFixture(t)
	ctx := context.Background()
	const uid int64 = 7
	for _, sku := range []int64{1, 2, 3} {
		if _, err := f.s.Add(ctx, addReq(uid, sku, 2)); err != nil {
			t.Fatal(err)
		}
	}
	preview := func() []*cart.AgentRemoveLine {
		t.Helper()
		out, err := f.s.PreviewAgentCartWrite(ctx, &cart.ByUserReq{UserId: uid})
		if err != nil {
			t.Fatal(err)
		}
		return out.GetLines()
	}
	ref := &cart.AgentRemoveRef{UserId: uid, ProposalId: 201}
	fp := strings.Repeat("a", 64)
	request := func() *cart.AgentCartWriteReq {
		lines := preview()
		return &cart.AgentCartWriteReq{Ref: ref, Fingerprint: fp, Changes: []*cart.AgentCartChange{
			{SkuId: 1, Action: "add", Before: lines[0], Item: addReq(uid, 1, 5).Item, ProductFacts: &cart.AgentCartProductFacts{PurchaseLimit: 10, Available: 20}},
			{SkuId: 2, Action: "set", Before: lines[1], Item: addReq(uid, 2, 1).Item, ProductFacts: &cart.AgentCartProductFacts{PurchaseLimit: 10, Available: 20}},
			{SkuId: 3, Action: "remove", Before: lines[2]},
			{SkuId: 4, Action: "add", Item: addReq(uid, 4, 3).Item, ProductFacts: &cart.AgentCartProductFacts{PurchaseLimit: 10, Available: 20}},
		}}
	}
	check := func(want string) {
		t.Helper()
		out, err := f.s.GetAgentRemoveReceipt(ctx, ref)
		if err != nil || out.GetStatus() != want || (want != "not_found" && (out.GetMode() != cartWriteMode || out.GetFingerprint() != fp)) {
			t.Fatalf("回执=%v %v，期望 %s", out, err, want)
		}
	}
	execute := func(req *cart.AgentCartWriteReq, want string) {
		t.Helper()
		out, err := f.s.ExecuteAgentCartWrite(ctx, req)
		if err != nil || out.GetStatus() != want {
			t.Fatalf("执行=%v %v，期望 %s", out, err, want)
		}
		check(want)
	}
	req := request()
	check("not_found")
	// 原先缺失的 SKU 在预览后被加购，整批必须陈旧。
	if _, err := f.s.Add(ctx, addReq(uid, 4, 1)); err != nil {
		t.Fatal(err)
	}
	execute(req, "stale")
	if _, err := f.s.Remove(ctx, &cart.RemoveReq{UserId: uid, SkuIds: []int64{4}}); err != nil {
		t.Fatal(err)
	}
	execute(req, "stale")
	ref.ProposalId++
	req = request()
	if _, err := f.s.SetQuantity(ctx, &cart.SetQtyReq{UserId: uid, SkuId: 2, Quantity: 4}); err != nil {
		t.Fatal(err)
	}
	execute(req, "stale")
	ref.ProposalId++
	req = request()
	req.PreconditionStatus = new("stale")
	execute(req, "stale")
	ref.ProposalId++
	req = request()
	req.PreconditionStatus = new("failed")
	execute(req, "failed")
	ref.ProposalId++
	req = request()
	if _, err := f.s.db.ExecContext(ctx, `CREATE TRIGGER block_agent_write_receipt BEFORE INSERT ON cart_agent_remove_receipt FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test receipt failure'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ExecuteAgentCartWrite(ctx, req); err == nil || !strings.Contains(err.Error(), "test receipt failure") {
		t.Fatalf("回执失败应回滚：%v", err)
	}
	check("not_found")
	lines := preview()
	if len(lines) != 3 || lines[0].Quantity != 2 || lines[1].Quantity != 4 || lines[2].Quantity != 2 {
		t.Fatalf("失败后出现部分写入：%v", lines)
	}
	if _, err := f.s.db.ExecContext(ctx, `DROP TRIGGER block_agent_write_receipt`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		execute(req, "executed")
	}
	lines = preview()
	if len(lines) != 3 || lines[0].SkuId != 1 || lines[0].Quantity != 5 || lines[1].SkuId != 2 || lines[1].Quantity != 1 || lines[2].SkuId != 4 || lines[2].Quantity != 3 || lines[2].PriceAtAddCents != 89900 {
		t.Fatalf("整批结果不正确：%v", lines)
	}
	req.Fingerprint = strings.Repeat("b", 64)
	if _, err := f.s.ExecuteAgentCartWrite(ctx, req); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("不同指纹复用提案：%v", err)
	}
	// 新旧模式使用同一回执唯一键。
	if _, err := f.s.ExecuteAgentRemove(ctx, &cart.AgentRemoveReq{Ref: ref, Fingerprint: fp, Lines: lines}); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("跨模式复用提案：%v", err)
	}
}

func TestAgentCartWriteCapacityAndBusy(t *testing.T) {
	f := newAgentCartFixture(t)
	ctx := context.Background()
	const uid int64 = 7
	for sku := int64(1); sku <= 120; sku++ {
		if _, err := f.s.Add(ctx, addReq(uid, sku, 1)); err != nil {
			t.Fatal(err)
		}
	}
	preview, err := f.s.PreviewAgentCartWrite(ctx, &cart.ByUserReq{UserId: uid})
	if err != nil {
		t.Fatal(err)
	}
	ref := &cart.AgentRemoveRef{UserId: uid, ProposalId: 301}
	req := &cart.AgentCartWriteReq{Ref: ref, Fingerprint: strings.Repeat("a", 64), Changes: []*cart.AgentCartChange{{SkuId: 121, Action: "add", Item: addReq(uid, 121, 2).Item, ProductFacts: &cart.AgentCartProductFacts{PurchaseLimit: 10, Available: 20}}}}
	out, err := f.s.ExecuteAgentCartWrite(ctx, req)
	if err != nil || out.GetStatus() != "failed" {
		t.Fatalf("超过行数上限：%v %v", out, err)
	}
	ref.ProposalId++
	req.Changes = append([]*cart.AgentCartChange{{SkuId: 1, Action: "remove", Before: preview.Lines[0]}}, req.Changes...)
	out, err = f.s.ExecuteAgentCartWrite(ctx, req)
	if err != nil || out.GetStatus() != "executed" {
		t.Fatalf("同批移除释放容量：%v %v", out, err)
	}
	ref.ProposalId++
	preview, err = f.s.PreviewAgentCartWrite(ctx, &cart.ByUserReq{UserId: uid})
	if err != nil || len(preview.Lines) != 120 {
		t.Fatalf("容量：%v %v", preview, err)
	}
	req.Changes = []*cart.AgentCartChange{{SkuId: 2, Action: "remove", Before: preview.Lines[0]}}
	holder, err := f.s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	lock := fmt.Sprintf("%scart:lock:%d", f.s.pfx, uid)
	var locked int
	if err := holder.QueryRowContext(ctx, `SELECT GET_LOCK(?,0)`, lock).Scan(&locked); err != nil || locked != 1 {
		t.Fatalf("占锁：%d %v", locked, err)
	}
	out, err = f.s.ExecuteAgentCartWrite(ctx, req)
	if err != nil || out.GetStatus() != "failed" {
		t.Fatalf("锁忙：%v %v", out, err)
	}
	if err := holder.QueryRowContext(ctx, `SELECT RELEASE_LOCK(?)`, lock).Scan(&locked); err != nil || locked != 1 {
		t.Fatalf("解锁：%d %v", locked, err)
	}
	out, err = f.s.ExecuteAgentCartWrite(ctx, req)
	if err != nil || out.GetStatus() != "failed" {
		t.Fatalf("锁忙原回执：%v %v", out, err)
	}
	preview, err = f.s.PreviewAgentCartWrite(ctx, &cart.ByUserReq{UserId: uid})
	if err != nil || len(preview.Lines) != 120 || preview.Lines[0].SkuId != 2 {
		t.Fatalf("锁忙不得变更：%v %v", preview, err)
	}
}

// 网关已确认库存 20。另一个同用户写入占锁期间库存变化，即使有效限购仍是 10，也必须整批陈旧。
func TestAgentCartWriteRechecksAfterLocks(t *testing.T) {
	f := newAgentCartFixture(t)
	ctx := context.Background()
	const uid int64 = 7
	if _, err := f.s.Add(ctx, addReq(uid, 1, 2)); err != nil {
		t.Fatal(err)
	}
	preview, err := f.s.PreviewAgentCartWrite(ctx, &cart.ByUserReq{UserId: uid})
	if err != nil {
		t.Fatal(err)
	}
	req := &cart.AgentCartWriteReq{Ref: &cart.AgentRemoveRef{UserId: uid, ProposalId: 401}, Fingerprint: strings.Repeat("a", 64), Changes: []*cart.AgentCartChange{
		{SkuId: 1, Action: "remove", Before: preview.Lines[0]},
		{SkuId: 2, Action: "add", Item: addReq(uid, 2, 3).Item, ProductFacts: &cart.AgentCartProductFacts{PurchaseLimit: 10, Available: 20}},
	}}
	lock := fmt.Sprintf("%scart:lock:%d", f.s.pfx, uid)
	holder, err := f.s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	var locked int
	if err := holder.QueryRowContext(ctx, `SELECT GET_LOCK(?,0)`, lock).Scan(&locked); err != nil || locked != 1 {
		t.Fatalf("占锁：%d %v", locked, err)
	}
	var stockChanged atomic.Bool
	f.s.GetStock = func(checkCtx context.Context, r *inventory.ListSkusReq) (*inventory.GetStockResp, error) {
		// 复核时另一连接应无法取得已有行的锁，证明最后一次读在事务锁行之后。
		tx, err := f.s.db.BeginTx(checkCtx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		var quantity int32
		err = tx.QueryRowContext(checkCtx, fmt.Sprintf(`SELECT quantity FROM %s WHERE user_id=? AND sku_id=? FOR UPDATE NOWAIT`, table(uid)), uid, 1).Scan(&quantity)
		var mysqlErr *mysql.MySQLError
		if !errors.As(err, &mysqlErr) || mysqlErr.Number != 3572 {
			return nil, fmt.Errorf("复核前未锁购物车行：%v", err)
		}
		out, err := stubAgentCartStock(checkCtx, r)
		if stockChanged.Load() {
			out.Items[0].Available = 19
		}
		return out, err
	}
	type result struct {
		receipt *cart.AgentRemoveReceipt
		err     error
	}
	done := make(chan result, 1)
	go func() {
		out, err := f.s.ExecuteAgentCartWrite(ctx, req)
		done <- result{out, err}
	}()
	// 等待真实 MySQL 已收到 GET_LOCK 且正在等待，再改变库存，避免依赖固定 sleep 的时序假设。
	waitCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	for {
		var pending int
		err := f.s.db.QueryRowContext(waitCtx, `SELECT COUNT(*) FROM performance_schema.metadata_locks WHERE OBJECT_TYPE='USER LEVEL LOCK' AND OBJECT_NAME=? AND LOCK_STATUS='PENDING'`, lock).Scan(&pending)
		if err != nil {
			t.Fatalf("等待助手取得用户锁：%v", err)
		}
		if pending > 0 {
			break
		}
		select {
		case got := <-done:
			t.Fatalf("占锁期间提前结束：%v %v", got.receipt, got.err)
		case <-waitCtx.Done():
			t.Fatal("助手未进入用户锁等待")
		case <-time.After(5 * time.Millisecond):
		}
	}
	stockChanged.Store(true)
	if err := holder.QueryRowContext(ctx, `SELECT RELEASE_LOCK(?)`, lock).Scan(&locked); err != nil || locked != 1 {
		t.Fatalf("解锁：%d %v", locked, err)
	}
	got := <-done
	if got.err != nil || got.receipt.GetStatus() != "stale" {
		t.Fatalf("锁后库存变化应陈旧：%v %v", got.receipt, got.err)
	}
	// 即使库存恢复，也只能重放已持久化的原结果。
	stockChanged.Store(false)
	out, err := f.s.ExecuteAgentCartWrite(ctx, req)
	if err != nil || out.GetStatus() != "stale" {
		t.Fatalf("重放：%v %v", out, err)
	}
	receipt, err := f.s.GetAgentRemoveReceipt(ctx, req.Ref)
	if err != nil || receipt.GetStatus() != "stale" {
		t.Fatalf("查回执：%v %v", receipt, err)
	}
	lines, err := f.s.PreviewAgentCartWrite(ctx, &cart.ByUserReq{UserId: uid})
	if err != nil || len(lines.GetLines()) != 1 || *lines.Lines[0] != *preview.Lines[0] {
		t.Fatalf("整批不得写入：%v %v", lines, err)
	}
}

func TestAgentCartWriteRecheckTerminalFacts(t *testing.T) {
	f := newAgentCartFixture(t)
	ctx := context.Background()
	const uid int64 = 7
	for i, test := range []struct {
		name, status string
		change       func(*product.SkuSnapshots) error
	}{
		{"下架", "stale", func(out *product.SkuSnapshots) error { out.Items = nil; return nil }},
		{"改价", "stale", func(out *product.SkuSnapshots) error { out.Items[0].PriceCents++; return nil }},
		{"限购变化", "stale", func(out *product.SkuSnapshots) error { out.Items[0].PurchaseLimit--; return nil }},
		{"复核失败", "failed", func(_ *product.SkuSnapshots) error { return errors.New("product unavailable") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			f.s.GetSkus = func(ctx context.Context, req *product.GetSkusReq) (*product.SkuSnapshots, error) {
				out, err := stubAgentCartSkus(ctx, req)
				if err != nil {
					return nil, err
				}
				return out, test.change(out)
			}
			req := &cart.AgentCartWriteReq{Ref: &cart.AgentRemoveRef{UserId: uid, ProposalId: int64(501 + i)}, Fingerprint: strings.Repeat("a", 64), Changes: []*cart.AgentCartChange{
				{SkuId: 1, Action: "add", Item: addReq(uid, 1, 3).Item, ProductFacts: &cart.AgentCartProductFacts{PurchaseLimit: 10, Available: 20}},
			}}
			out, err := f.s.ExecuteAgentCartWrite(ctx, req)
			if err != nil || out.GetStatus() != test.status {
				t.Fatalf("执行：%v %v", out, err)
			}
			receipt, err := f.s.GetAgentRemoveReceipt(ctx, req.Ref)
			if err != nil || receipt.GetStatus() != test.status {
				t.Fatalf("回执：%v %v", receipt, err)
			}
			f.s.GetSkus = stubAgentCartSkus
			out, err = f.s.ExecuteAgentCartWrite(ctx, req)
			if err != nil || out.GetStatus() != test.status {
				t.Fatalf("恢复后仍重放终态：%v %v", out, err)
			}
			lines, err := f.s.PreviewAgentCartWrite(ctx, &cart.ByUserReq{UserId: uid})
			if err != nil || len(lines.GetLines()) != 0 {
				t.Fatalf("不得加购：%v %v", lines, err)
			}
		})
	}
}

func TestAgentCartWriteRecheckCanceledPersistsFailure(t *testing.T) {
	f := newAgentCartFixture(t)
	ctx := context.Background()
	execCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	f.s.GetSkus = func(ctx context.Context, _ *product.GetSkusReq) (*product.SkuSnapshots, error) {
		cancel()
		return nil, ctx.Err()
	}
	req := &cart.AgentCartWriteReq{Ref: &cart.AgentRemoveRef{UserId: 7, ProposalId: 601}, Fingerprint: strings.Repeat("a", 64), Changes: []*cart.AgentCartChange{
		{SkuId: 1, Action: "add", Item: addReq(7, 1, 3).Item, ProductFacts: &cart.AgentCartProductFacts{PurchaseLimit: 10, Available: 20}},
	}}
	out, err := f.s.ExecuteAgentCartWrite(execCtx, req)
	if err != nil || out.GetStatus() != "failed" {
		t.Fatalf("取消时已知复核失败：%v %v", out, err)
	}
	receipt, err := f.s.GetAgentRemoveReceipt(ctx, req.Ref)
	if err != nil || receipt.GetStatus() != "failed" {
		t.Fatalf("查确定失败回执：%v %v", receipt, err)
	}
	lines, err := f.s.PreviewAgentCartWrite(ctx, &cart.ByUserReq{UserId: 7})
	if err != nil || len(lines.GetLines()) != 0 {
		t.Fatalf("取消时不得加购：%v %v", lines, err)
	}
}

func TestAgentCartProductsMatchBatches(t *testing.T) {
	var productCalls, stockCalls atomic.Int32
	s := &Service{
		GetSkus: func(ctx context.Context, req *product.GetSkusReq) (*product.SkuSnapshots, error) {
			productCalls.Add(1)
			if len(req.GetSkuIds()) > 100 {
				return nil, errs.Invalid("规格批量上限")
			}
			return stubAgentCartSkus(ctx, req)
		},
		GetStock: func(ctx context.Context, req *inventory.ListSkusReq) (*inventory.GetStockResp, error) {
			stockCalls.Add(1)
			if len(req.GetSkuIds()) != 120 {
				return nil, errs.Invalid("库存应一次批量查询")
			}
			return stubAgentCartStock(ctx, req)
		},
	}
	changes := make([]*cart.AgentCartChange, 0, 120)
	for id := int64(1); id <= 120; id++ {
		changes = append(changes, &cart.AgentCartChange{SkuId: id, Action: "add", Item: addReq(7, id, 3).Item, ProductFacts: &cart.AgentCartProductFacts{PurchaseLimit: 10, Available: 20}})
	}
	matches, err := s.agentCartProductsMatch(context.Background(), changes)
	if err != nil || !matches || productCalls.Load() != 2 || stockCalls.Load() != 1 {
		t.Fatalf("120 行复核：%v %v，商品 %d 库存 %d", matches, err, productCalls.Load(), stockCalls.Load())
	}
}
