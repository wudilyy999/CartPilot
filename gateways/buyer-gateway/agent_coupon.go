package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	agent "github.com/Zesadv7/voyacart-agent/services/agent"
)

const agentCouponKind = "coupon_claims"

type agentCouponPayload struct {
	Mode      string   `json:"mode"`
	Templates []string `json:"template_ids"`
}

type agentCouponLine struct {
	ID          string `json:"template_id"`
	Mine        int32  `json:"mine"`
	Fingerprint string `json:"fingerprint"`
}

func (a *appState) previewAgentCoupons(ctx context.Context, uid int64, raw json.RawMessage) (agent.Preview, error) {
	var payload agentCouponPayload
	if json.Unmarshal(raw, &payload) != nil || len(payload.Templates) == 0 || len(payload.Templates) > 20 {
		return agent.Preview{}, errs.Invalid("领券预览不正确")
	}
	ids := make([]int64, 0, len(payload.Templates))
	seen := map[int64]bool{}
	for _, v := range payload.Templates {
		id, err := agentID(v)
		if err != nil || seen[id] {
			return agent.Preview{}, errs.Invalid("优惠券模板不正确或重复")
		}
		ids = append(ids, id)
		seen[id] = true
	}
	slices.Sort(ids)
	facts, err := a.promos.PreviewAgentClaim(rpc.WithAgentEffectsKey(ctx, a.agentHTTP.effectsKey), &marketing.PreviewAgentClaimReq{UserId: uid, TemplateIds: ids})
	if err != nil {
		return agent.Preview{}, err
	}
	templates := make([]*marketing.Template, 0, len(facts.GetLines()))
	for _, f := range facts.GetLines() {
		templates = append(templates, f.GetTemplate())
	}
	shops, err := a.couponShops(ctx, templates)
	if err != nil {
		return agent.Preview{}, err
	}
	payload.Mode = agent.CouponClaimsMode
	payload.Templates = []string{}
	lines := make([]agentPreviewLine, 0, len(ids))
	snapshot := make([]agentCouponLine, 0, len(ids))
	for _, f := range facts.GetLines() {
		t := f.GetTemplate()
		in := t.GetInput()
		id := idString(t.GetId())
		payload.Templates = append(payload.Templates, id)
		scope, issuer := "平台通用", "平台券"
		if in.GetIssuer() == "shop" {
			issuer = shops[in.GetShopId()].Name
			if issuer == "" {
				issuer = "店铺 " + idString(in.GetShopId())
			}
			scope = "全店通用"
			if len(in.GetProductIds()) > 0 {
				productIDs := make([]string, 0, len(in.GetProductIds()))
				for _, id := range in.GetProductIds() {
					productIDs = append(productIDs, idString(id))
				}
				scope = "适用商品编号 " + strings.Join(productIDs, "、")
			}
		}
		if cents := in.GetMaxDiscountCents(); cents > 0 {
			scope += fmt.Sprintf(" · 最高优惠 ¥%d.%02d", cents/100, cents%100)
		}
		// 面向买家的预览列出实际使用门槛与范围，领券并不等于抵扣。
		lines = append(lines, agentPreviewLine{Label: issuer + " · " + t.GetTitle(), Detail: scope + " · 有效至 " + isoTime(in.GetValidToMs()), Before: fmt.Sprintf("已领取 %d 张", f.GetMine()), After: "领取 1 张"})
		snapshot = append(snapshot, agentCouponLine{ID: id, Mine: f.GetMine(), Fingerprint: f.GetTemplateFingerprint()})
	}
	return agentPreviewJSON(agent.Preview{Title: "领取优惠券", Effect: "确认后一次领取以下优惠券，使用时仍需满足平台核对的条件。", Source: "优惠券服务"}, payload, snapshot, lines)
}

func (a *appState) executeAgentCoupons(ctx context.Context, uid, id int64, in agent.Execution) (agent.Outcome, error) {
	var p agentCouponPayload
	var snapshot []agentCouponLine
	if json.Unmarshal(in.Payload, &p) != nil || p.Mode != agent.CouponClaimsMode || json.Unmarshal(in.Snapshot, &snapshot) != nil ||
		len(snapshot) == 0 || len(snapshot) > 20 || !slices.EqualFunc(p.Templates, snapshot, func(id string, l agentCouponLine) bool { return id == l.ID }) {
		return agent.Outcome{}, errs.Invalid("领券确认快照不正确")
	}
	lines := make([]*marketing.AgentClaimLine, 0, len(snapshot))
	for _, v := range snapshot {
		id, err := agentID(v.ID)
		if err != nil {
			return agent.Outcome{}, err
		}
		lines = append(lines, &marketing.AgentClaimLine{TemplateId: id, ExpectedMine: v.Mine, TemplateFingerprint: v.Fingerprint})
	}
	ref := &marketing.AgentClaimRef{UserId: uid, ProposalId: id}
	result, err := a.promos.ExecuteAgentClaim(rpc.WithAgentEffectsKey(ctx, a.agentHTTP.effectsKey), &marketing.AgentClaimReq{Ref: ref, Fingerprint: in.Fingerprint, Lines: lines})
	if err != nil {
		return agent.Outcome{}, err
	}
	return agentCouponOutcome(result)
}

func agentCouponOutcome(result *marketing.AgentClaimReceipt) (agent.Outcome, error) {
	out := agent.Outcome{Status: result.GetStatus()}
	switch out.Status {
	case "executed":
		var err error
		out.Result, err = json.Marshal(map[string]string{"message": fmt.Sprintf("已领取 %d 张优惠券", len(result.GetCouponIds())), "link": "/me/coupons"})
		if err != nil {
			return out, err
		}
	case "failed":
		out.Result = json.RawMessage(`{"message":"领券事务未提交，本次没有领取优惠券。"}`)
	case "stale":
		out.Diff = json.RawMessage(`["优惠券规则、库存或已领状态有变化，请重新核对。"]`)
	}
	return out, nil
}
