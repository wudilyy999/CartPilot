package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	agent "github.com/Zesadv7/voyacart-agent/services/agent"
)

type agentAftersaleFixture struct {
	*mockAftersales
	last  *aftersale.AgentApplyReq
	prior *aftersale.AgentApplyReceipt
}

func (f *agentAftersaleFixture) GetAgentApplyReceipt(context.Context, *aftersale.AgentApplyRef, ...callopt.Option) (*aftersale.AgentApplyReceipt, error) {
	if f.prior != nil {
		return f.prior, nil
	}
	return &aftersale.AgentApplyReceipt{Status: "not_found"}, nil
}
func (f *agentAftersaleFixture) ApplyFromAgent(_ context.Context, q *aftersale.AgentApplyReq, _ ...callopt.Option) (*aftersale.AgentApplyReceipt, error) {
	f.last = q
	if q.Application == nil {
		return &aftersale.AgentApplyReceipt{Status: "stale"}, nil
	}
	return &aftersale.AgentApplyReceipt{Status: "executed", AsNo: new("R1")}, nil
}

func TestAgentAftersalePreviewAndRecheck(t *testing.T) {
	h, orders, m := newAftersaleHarness(t)
	fixture := &agentAftersaleFixture{mockAftersales: m}
	h.state.aftersales = fixture
	sum := shopOrder("shipped", time.Now().UnixMilli(), orderLine(1000))
	useOrder(orders, sum)
	ctx := t.Context()
	p, err := h.state.previewAgentAftersale(ctx, 42, json.RawMessage(`{"order_item_id":"501","type":"return_refund","reason":"质量问题","quantity":1}`))
	if err != nil || fixture.last != nil {
		t.Fatalf("预览产生副作用或失败: %v", err)
	}
	var facts agentAftersaleFacts
	if err := json.Unmarshal(p.Snapshot, &facts); err != nil || facts.Amount != 4450 {
		t.Fatalf("按实付分摊金额 %v %v", facts, err)
	}
	fingerprint, err := agent.ProposalFingerprint(agentAftersaleKind, p.Payload, p.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	in := agent.Execution{Kind: agentAftersaleKind, ProposalID: "77", Payload: p.Payload, Snapshot: p.Snapshot, Fingerprint: fingerprint}
	out, err := h.state.executeAgentAftersale(ctx, 42, 77, in)
	if err != nil || out.Status != "executed" || fixture.last.Application.GetAmountCents() != 4450 || fixture.last.GetExpectedRefundedCents() != 1000 {
		t.Fatalf("执行 %+v %v", out, err)
	}
	sum.Lines[0].RefundedCents = 4000
	out, err = h.state.executeAgentAftersale(ctx, 42, 78, in)
	if err != nil || out.Status != "stale" || fixture.last.Application != nil {
		t.Fatalf("事实变化应失效 %+v %v", out, err)
	}
	fixture.prior = &aftersale.AgentApplyReceipt{Status: "executed", AsNo: new("R1"), Fingerprint: &fingerprint}
	fixture.last = nil
	out, err = h.state.executeAgentAftersale(ctx, 42, 77, in)
	if err != nil || out.Status != "executed" || fixture.last != nil {
		t.Fatalf("回执重放 %+v %v", out, err)
	}
}
