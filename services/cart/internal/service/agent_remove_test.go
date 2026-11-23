package service

import (
	"context"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func TestAgentRemoveAtomicReceipt(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const uid int64 = 7
	for _, sku := range []int64{1, 2} {
		if _, err := f.s.Add(ctx, addReq(uid, sku, 2)); err != nil {
			t.Fatal(err)
		}
	}
	ref := &cart.AgentRemoveRef{UserId: uid, ProposalId: 101}
	get := func(want string) {
		t.Helper()
		got, err := f.s.GetAgentRemoveReceipt(ctx, ref)
		if err != nil || got.GetStatus() != want {
			t.Fatalf("回执 = %v, %v，应为 %s", got, err, want)
		}
	}
	preview := func() []*cart.AgentRemoveLine {
		t.Helper()
		out, err := f.s.PreviewAgentRemove(ctx, &cart.RemoveReq{UserId: uid, SkuIds: []int64{2, 1}})
		if err != nil {
			t.Fatal(err)
		}
		return out.GetLines()
	}
	count := func(want int32) {
		t.Helper()
		out, err := f.s.Count(ctx, &cart.ByUserReq{UserId: uid})
		if err != nil || out.GetCount() != want {
			t.Fatalf("件数 = %v, %v，应为 %d", out, err, want)
		}
	}
	req := &cart.AgentRemoveReq{Ref: ref, Fingerprint: strings.Repeat("a", 64), Lines: preview()}
	get("not_found")
	if _, err := f.s.SetQuantity(ctx, &cart.SetQtyReq{UserId: uid, SkuId: 2, Quantity: 3}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, err := f.s.ExecuteAgentRemove(ctx, req)
		if err != nil || out.GetStatus() != "stale" {
			t.Fatalf("行变更后整批失效：%v, %v", out, err)
		}
		get("stale")
		count(5)
	}
	req.Lines, ref.ProposalId = preview(), 102
	if _, err := f.s.db.ExecContext(ctx, `CREATE TRIGGER block_agent_receipt BEFORE INSERT ON cart_agent_remove_receipt
		FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test receipt failure'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ExecuteAgentRemove(ctx, req); err == nil || !strings.Contains(err.Error(), "test receipt failure") {
		t.Fatalf("回执失败必须回滚：%v", err)
	}
	get("not_found")
	remaining := preview()
	if len(remaining) != 2 || remaining[0].GetQuantity() != 2 || remaining[1].GetQuantity() != 3 {
		t.Fatalf("回执失败后不能部分删除：%v", remaining)
	}
	if _, err := f.s.db.ExecContext(ctx, `DROP TRIGGER block_agent_receipt`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, err := f.s.ExecuteAgentRemove(ctx, req)
		if err != nil || out.GetStatus() != "executed" {
			t.Fatalf("原键应返回完成回执：%v, %v", out, err)
		}
		get("executed")
		count(0)
	}
	req.Fingerprint = strings.Repeat("b", 64)
	if _, err := f.s.ExecuteAgentRemove(ctx, req); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("不同指纹复用原键：%v", err)
	}
	foreign, err := f.s.GetAgentRemoveReceipt(ctx, &cart.AgentRemoveRef{UserId: uid + 1, ProposalId: ref.ProposalId})
	if err != nil || foreign.GetStatus() != "not_found" {
		t.Fatalf("跨买家回执 = %v, %v", foreign, err)
	}
}

func TestAgentRemoveBusyPersistsFailure(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const uid = 7
	if _, err := f.s.Add(ctx, addReq(uid, 1, 2)); err != nil {
		t.Fatal(err)
	}
	snapshot, err := f.s.PreviewAgentRemove(ctx, &cart.RemoveReq{UserId: uid, SkuIds: []int64{1}})
	if err != nil {
		t.Fatal(err)
	}
	ref := &cart.AgentRemoveRef{UserId: uid, ProposalId: 103}
	req := &cart.AgentRemoveReq{Ref: ref, Fingerprint: strings.Repeat("a", 64), Lines: snapshot.GetLines()}

	holder, err := f.s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	lock := f.s.pfx + "cart:lock:7"
	var locked int
	if err := holder.QueryRowContext(ctx, `SELECT GET_LOCK(?, 0)`, lock).Scan(&locked); err != nil || locked != 1 {
		t.Fatalf("占锁失败：%d %v", locked, err)
	}
	out, err := f.s.ExecuteAgentRemove(ctx, req)
	if err != nil || out.GetStatus() != "failed" {
		t.Fatalf("锁忙应留下确定失败回执：%v %v", out, err)
	}
	if err := holder.QueryRowContext(ctx, `SELECT RELEASE_LOCK(?)`, lock).Scan(&locked); err != nil || locked != 1 {
		t.Fatalf("解锁失败：%d %v", locked, err)
	}
	got, err := f.s.GetAgentRemoveReceipt(ctx, ref)
	if err != nil || got.GetStatus() != "failed" {
		t.Fatalf("按原提案查询回执：%v %v", got, err)
	}
	out, err = f.s.ExecuteAgentRemove(ctx, req)
	if err != nil || out.GetStatus() != "failed" {
		t.Fatalf("锁恢复后原提案仍应失败：%v %v", out, err)
	}
	req.Fingerprint = strings.Repeat("b", 64)
	if _, err := f.s.ExecuteAgentRemove(ctx, req); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("失败回执的幂等键也绑定指纹：%v", err)
	}
	cart, err := f.s.GetCart(ctx, &cart.ByUserReq{UserId: uid})
	if err != nil || cart.GetCount() != 2 {
		t.Fatalf("失败和重放都不得删行：%v %v", cart, err)
	}
}
