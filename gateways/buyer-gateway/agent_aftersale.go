package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	agent "github.com/Zesadv7/voyacart-agent/services/agent"
)

const agentAftersaleKind = "aftersale"

type agentAftersalePayload struct {
	Mode     string `json:"mode"`
	Item     string `json:"order_item_id"`
	Type     string `json:"type"`
	Reason   string `json:"reason"`
	Quantity int32  `json:"quantity"`
}

type agentAftersaleFacts struct {
	OrderNo  string `json:"order_no"`
	Status   string `json:"order_status"`
	Latest   string `json:"latest_as_no"`
	Paid     int64  `json:"paid_cents"`
	Refunded int64  `json:"refunded_cents"`
	Amount   int64  `json:"amount_cents"`
	Deadline int64  `json:"deadline_ms"`
}

func (a *appState) agentAftersaleFacts(ctx context.Context, uid int64, p agentAftersalePayload) (*aftersale.CreateReq, agentAftersaleFacts, error) {
	var facts agentAftersaleFacts
	item, err := agentID(p.Item)
	if err != nil || p.Quantity < 1 || strings.TrimSpace(p.Reason) == "" || utf8.RuneCountInString(p.Reason) > 100 {
		return nil, facts, errs.Invalid("售后申请参数不正确")
	}
	sum, line, err := a.findOrderLine(ctx, uid, item)
	if err != nil {
		return nil, facts, err
	}
	types, limit, deadline := eligibility(sum, line)
	if !slices.Contains(types, p.Type) || p.Quantity > line.GetQuantity() {
		return nil, facts, errs.Business("AFTERSALE_NOT_ALLOWED", "当前订单的售后资格已变化")
	}
	latest, err := a.latestAftersales(ctx, uid, sum.GetLines())
	if err != nil {
		return nil, facts, err
	}
	if prior := latest[item]; prior != nil {
		if !finishedAftersale[prior.GetStatus()] {
			return nil, facts, errs.Business("AFTERSALE_NOT_ALLOWED", "该订单行已有进行中的售后")
		}
		facts.Latest = prior.GetAsNo()
	}
	// 部分数量按订单行实际分摊金额计算，且不超过当前剩余可退金额。
	facts.OrderNo, facts.Status = sum.GetOrderNo(), sum.GetStatus()
	facts.Paid, facts.Refunded = line.GetPayCents(), line.GetRefundedCents()
	facts.Amount = min(limit, facts.Paid*int64(p.Quantity)/int64(line.GetQuantity()))
	facts.Deadline = deadline.UnixMilli()
	if facts.Amount <= 0 {
		return nil, facts, errs.Business("AFTERSALE_NOT_ALLOWED", "没有可退金额")
	}
	return &aftersale.CreateReq{
		OrderNo: sum.GetOrderNo(), TradeNo: sum.GetTradeNo(), OrderItemId: item, BuyerId: uid, ShopId: sum.GetShopId(),
		ShopName: sum.GetShopName(), ApplyDeadlineAtMs: &facts.Deadline,
		Type: p.Type, Reason: p.Reason, Quantity: p.Quantity, AmountCents: facts.Amount, MaxAmountCents: limit,
		Line: &aftersale.LineSnapshot{SkuId: line.GetSkuId(), SpuId: line.GetSpuId(), Title: line.GetTitle(), Image: line.GetImage(), SpecLabel: line.GetSpecLabel(), PriceCents: line.GetPriceCents(), Quantity: line.GetQuantity(), PayCents: line.GetPayCents()},
	}, facts, nil
}

func (a *appState) previewAgentAftersale(ctx context.Context, uid int64, raw json.RawMessage) (agent.Preview, error) {
	var payload agentAftersalePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return agent.Preview{}, errs.Invalid("售后预览不正确")
	}
	payload.Mode = agent.AftersaleApplyMode
	req, facts, err := a.agentAftersaleFacts(ctx, uid, payload)
	if err != nil {
		return agent.Preview{}, err
	}
	kind := "仅退款"
	if payload.Type == "return_refund" {
		kind = "退货退款"
	}
	return agentPreviewJSON(agent.Preview{Title: "申请" + kind, Effect: "确认后提交售后申请，退款由售后流程处理。", Source: "订单与售后记录"}, payload, facts, []agentPreviewLine{
		{Label: req.Line.GetTitle(), Detail: fmt.Sprintf("订单 %s · %s · %s · %d 件", facts.OrderNo, req.Line.GetSpecLabel(), kind, payload.Quantity), AmountCents: &facts.Amount},
		{Label: "申请原因", Detail: payload.Reason},
	})
}

func (a *appState) executeAgentAftersale(ctx context.Context, uid, id int64, in agent.Execution) (agent.Outcome, error) {
	var p agentAftersalePayload
	var old agentAftersaleFacts
	if json.Unmarshal(in.Payload, &p) != nil || p.Mode != agent.AftersaleApplyMode || json.Unmarshal(in.Snapshot, &old) != nil {
		return agent.Outcome{}, agent.ApprovalUnavailable
	}
	ctx = rpc.WithAgentEffectsKey(ctx, a.agentHTTP.effectsKey)
	ref := &aftersale.AgentApplyRef{BuyerId: uid, ProposalId: id}
	prior, err := a.aftersales.GetAgentApplyReceipt(ctx, ref)
	if err != nil {
		return agent.Outcome{}, err
	}
	if prior.GetStatus() != "not_found" {
		if prior.GetFingerprint() != in.Fingerprint {
			return agent.Outcome{}, errs.IdempotencyReused
		}
		return agentAftersaleOutcome(prior)
	}
	req, facts, err := a.agentAftersaleFacts(ctx, uid, p)
	var terminal *string
	if err != nil {
		terminal = new("stale")
		if e, ok := errs.As(err); !ok || e.Retryable || e.Status >= 500 {
			a.log.WarnContext(ctx, "助手售后资格复核失败", "proposal_id", id, "err", err)
			terminal = new("failed")
		}
		req = nil
	} else if facts != old {
		req = nil
		terminal = new("stale")
	}
	if terminal != nil {
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		ctx = saveCtx
	}
	result, err := a.aftersales.ApplyFromAgent(ctx, &aftersale.AgentApplyReq{Ref: ref, Fingerprint: in.Fingerprint, Application: req, ExpectedRefundedCents: old.Refunded, ExpectedLatestNo: old.Latest, ExpectedOrderStatus: &old.Status, TerminalStatus: terminal})
	if err != nil {
		return agent.Outcome{}, err
	}
	return agentAftersaleOutcome(result)
}

func agentAftersaleOutcome(result *aftersale.AgentApplyReceipt) (agent.Outcome, error) {
	out := agent.Outcome{Status: result.GetStatus()}
	switch out.Status {
	case "executed":
		var err error
		out.Result, err = json.Marshal(map[string]string{"message": "售后申请已提交", "link": "/aftersale/" + result.GetAsNo()})
		if err != nil {
			return out, err
		}
	case "failed":
		out.Result = json.RawMessage(`{"message":"售后资格暂时无法核对，本次未申请。"}`)
	case "stale":
		out.Diff = json.RawMessage(`["订单或售后资格已变化，请重新核对后申请。"]`)
	}
	return out, nil
}
