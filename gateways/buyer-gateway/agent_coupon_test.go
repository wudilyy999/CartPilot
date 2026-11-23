package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/marketingservice"
	agent "github.com/Zesadv7/voyacart-agent/services/agent"
	"github.com/cloudwego/kitex/client/callopt"
)

type agentCouponFixture struct {
	marketingservice.Client
	preview  *marketing.PreviewAgentClaimReq
	executed *marketing.AgentClaimReq
}

func (f *agentCouponFixture) PreviewAgentClaim(_ context.Context, req *marketing.PreviewAgentClaimReq, _ ...callopt.Option) (*marketing.AgentClaimPreview, error) {
	f.preview = req
	out := &marketing.AgentClaimPreview{}
	for _, id := range req.TemplateIds {
		out.Lines = append(out.Lines, &marketing.AgentClaimPreviewLine{
			Template: &marketing.Template{Id: id, Title: "满99减10", Input: &marketing.TemplateInput{Issuer: "shop", ShopId: 3, ProductIds: []int64{1}, ValidToMs: 1800000000000}},
			Mine:     0, TemplateFingerprint: strings.Repeat("a", 64),
		})
	}
	return out, nil
}
func (f *agentCouponFixture) ExecuteAgentClaim(_ context.Context, req *marketing.AgentClaimReq, _ ...callopt.Option) (*marketing.AgentClaimReceipt, error) {
	f.executed = req
	return &marketing.AgentClaimReceipt{Status: "executed", CouponIds: []int64{31, 32}, Fingerprint: req.Fingerprint}, nil
}

func TestAgentCouponPreviewAndExecution(t *testing.T) {
	h := newCartHarness(t)
	f := &agentCouponFixture{}
	h.state.promos = f
	p, err := h.state.previewAgentCoupons(t.Context(), 42, json.RawMessage(`{"template_ids":["22","11"]}`))
	if err != nil || f.executed != nil || f.preview.UserId != 42 || !slices.Equal(f.preview.TemplateIds, []int64{11, 22}) {
		t.Fatalf("预览 %v %v", p, err)
	}
	hash, err := agent.ProposalFingerprint(agentCouponKind, p.Payload, p.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	out, err := h.state.executeAgentCoupons(t.Context(), 42, 77, agent.Execution{Kind: agentCouponKind, ProposalID: "77", Payload: p.Payload, Snapshot: p.Snapshot, Fingerprint: hash})
	if err != nil || out.Status != "executed" || f.executed.Ref.UserId != 42 || f.executed.Ref.ProposalId != 77 || len(f.executed.Lines) != 2 || f.executed.Fingerprint != hash {
		t.Fatalf("执行 %v %v", out, err)
	}
}
