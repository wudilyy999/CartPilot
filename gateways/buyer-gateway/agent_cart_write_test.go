package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/api/gen/cart/cartservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	agent "github.com/Zesadv7/voyacart-agent/services/agent"
	"github.com/cloudwego/kitex/client/callopt"
)

type agentWriteCarts struct {
	cartservice.Client
	request atomic.Pointer[cart.AgentCartWriteReq]
	receipt atomic.Pointer[cart.AgentRemoveReceipt]
}

func (c *agentWriteCarts) PreviewAgentCartWrite(_ context.Context, _ *cart.ByUserReq, _ ...callopt.Option) (*cart.AgentRemoveSnapshot, error) {
	return &cart.AgentRemoveSnapshot{Lines: []*cart.AgentRemoveLine{{SkuId: 9, Title: "旧耳机", Quantity: 2, Selected: true, Valid: true}, {SkuId: 10, Title: "耳机", Quantity: 3, Selected: true, Valid: true}}}, nil
}
func (c *agentWriteCarts) GetAgentRemoveReceipt(_ context.Context, ref *cart.AgentRemoveRef, _ ...callopt.Option) (*cart.AgentRemoveReceipt, error) {
	if receipt, accepted := c.receipt.Load(), c.request.Load(); receipt != nil && accepted != nil && *accepted.GetRef() == *ref {
		return receipt, nil
	}
	return &cart.AgentRemoveReceipt{Status: "not_found"}, nil
}
func (c *agentWriteCarts) ExecuteAgentCartWrite(_ context.Context, req *cart.AgentCartWriteReq, _ ...callopt.Option) (*cart.AgentRemoveReceipt, error) {
	c.request.Store(req)
	status := req.GetPreconditionStatus()
	if status == "" {
		status = "executed"
	}
	receipt := &cart.AgentRemoveReceipt{Status: status, Mode: new(agent.CartWriteMode), Fingerprint: new(req.Fingerprint)}
	c.receipt.Store(receipt)
	return receipt, nil
}

func TestAgentCartMixedPreviewAndExecution(t *testing.T) {
	ctx := context.Background()
	carts := &agentWriteCarts{}
	products := &mockProducts{}
	stocks := &mockStocks{available: map[int64]int32{9: 4, 9007199254740993: 3}}
	a := &appState{carts: carts, products: products, stocks: stocks}
	a.agentHTTP.effectsKey = "test-effects-key"
	raw := json.RawMessage(`{"changes":[{"sku_id":"9007199254740993","action":"add","quantity":8},{"sku_id":"10","action":"remove","quantity":0},{"sku_id":"9","action":"set","quantity":3}]}`)
	v, err := a.previewAgentCart(ctx, 42, raw)
	if err != nil || carts.request.Load() != nil || !strings.Contains(string(v.Snapshot), `"sku_id":"9007199254740993"`) || !strings.Contains(string(v.Lines), "按可买上限调整") || !strings.Contains(string(v.Lines), "9900") || !strings.Contains(string(v.Lines), "黑 · SKU 10") {
		t.Fatalf("只读权威混合预览：%+v %v", v, err)
	}
	fp, err := agent.ProposalFingerprint(agentCartKind, v.Payload, v.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	in := agent.Execution{ProposalID: "1200", Kind: agentCartKind, Payload: v.Payload, Snapshot: v.Snapshot, Fingerprint: fp}
	stocks.available[9] = 2
	out, err := a.executeAgentCart(ctx, 42, 1200, in)
	if err != nil || out.Status != "stale" || carts.request.Load().GetPreconditionStatus() != "stale" {
		t.Fatalf("库存变化应持久化陈旧：%v %v", out, err)
	}
	stocks.available[9] = 4
	prior := carts.request.Load()
	out, err = a.executeAgentCart(ctx, 42, 1200, in)
	if err != nil || out.Status != "stale" || carts.request.Load() != prior {
		t.Fatalf("原提案重放：%v %v", out, err)
	}
	in.Fingerprint = strings.Repeat("b", 64)
	if _, err := a.executeAgentCart(ctx, 42, 1200, in); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("复用指纹：%v", err)
	}
	carts.receipt.Store(nil)
	in.Fingerprint = fp
	out, err = a.executeAgentCart(ctx, 42, 1201, in)
	if err != nil || out.Status != "executed" {
		t.Fatalf("执行混合批次：%v %v", out, err)
	}
	changes := carts.request.Load().GetChanges()
	if len(changes) != 3 || changes[0].GetAction() != "set" || changes[0].GetBefore().GetQuantity() != 2 || changes[0].GetItem().GetQuantity() != 3 || changes[1].GetAction() != "remove" || changes[2].GetSkuId() != 9007199254740993 || changes[2].GetBefore() != nil || changes[2].GetItem().GetQuantity() != 3 || changes[2].GetItem().GetPriceCents() != 9900 || changes[2].GetProductFacts().GetPurchaseLimit() != 5 || changes[2].GetProductFacts().GetAvailable() != 3 || changes[2].GetProductFacts().GetSpecLabel() != "黑" || changes[1].GetProductFacts() != nil {
		t.Fatalf("传递确认事实：%v", changes)
	}
}

func TestAgentCartPreviewCapsExistingAndSet(t *testing.T) {
	ctx := context.Background()
	carts := &agentWriteCarts{}
	a := &appState{carts: carts, products: &mockProducts{}, stocks: &mockStocks{available: map[int64]int32{9: 4, 10: 20}}}
	raw := json.RawMessage(`{"changes":[{"sku_id":"9","action":"add","quantity":6},{"sku_id":"10","action":"set","quantity":8}]}`)
	v, err := a.previewAgentCart(ctx, 42, raw)
	if err != nil {
		t.Fatal(err)
	}
	var lines []agentPreviewLine
	if err := json.Unmarshal(v.Lines, &lines); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0].After != "4 件（按可买上限调整）" || lines[1].After != "5 件（按可买上限调整）" {
		t.Fatalf("加购已有行和改数量按普通购物车上限截断：%v", lines)
	}
}

func TestAgentCartRemovePreviewMissingSku(t *testing.T) {
	carts := &agentRemoveCarts{}
	a := &appState{carts: carts, products: &mockProducts{missing: map[int64]bool{9007199254740993: true}}}
	raw := json.RawMessage(`{"changes":[{"sku_id":"9007199254740993","action":"remove","quantity":0}]}`)
	v, err := a.previewAgentCart(context.Background(), 42, raw)
	if err != nil || !strings.Contains(string(v.Lines), "SKU 9007199254740993") || carts.request.Load() != nil {
		t.Fatalf("下架规格仍可预览移除且附 SKU：%v %v", v, err)
	}
}
