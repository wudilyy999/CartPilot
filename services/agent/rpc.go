package agent

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"time"

	"github.com/bytedance/gopkg/cloud/metainfo"

	api "github.com/Zesadv7/voyacart-agent/api/gen/agent"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

type RPC struct {
	Service          *Service
	BuyerWriteKey    string
	MerchantWriteKey string
}

// BuyerSessionMeta 从可信 Kitex 调用携带启动运行或恢复托管时的登录会话。
const BuyerSessionMeta = "buyer_session_id"
const MerchantSessionMeta = "merchant_session_id"

// BuyerWriteKeyMeta 只由已验证买家的网关用于创建结算提案和送交决策。
const BuyerWriteKeyMeta = "voyacart-agent-buyer-write-key"
const MerchantWriteKeyMeta = "voyacart-agent-merchant-write-key"

func (r *RPC) buyerWriteAuthorized(ctx context.Context) bool {
	key, _ := metainfo.GetValue(ctx, BuyerWriteKeyMeta)
	return r.BuyerWriteKey != "" && subtle.ConstantTimeCompare([]byte(key), []byte(r.BuyerWriteKey)) == 1
}

func principal(p *api.Principal) Principal {
	return Principal{ID: p.GetId(), Role: p.GetRole(), ShopID: p.GetShopId(), Act: p.GetAct(), Scopes: p.GetScopes()}
}
func response(v any, err error) (*api.JSONResp, error) {
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return &api.JSONResp{Json: string(b)}, nil
}
func (r *RPC) CreateConversation(ctx context.Context, q *api.CreateConversationReq) (*api.JSONResp, error) {
	return response(r.Service.CreateConversation(ctx, principal(q.Principal), q.Title))
}
func (r *RPC) ListConversations(ctx context.Context, q *api.ListReq) (*api.JSONResp, error) {
	v, err := r.Service.Conversations(ctx, principal(q.Principal), q.GetBeforeId())
	if err != nil {
		return nil, err
	}
	page := map[string]any{"items": v, "has_more": len(v) > conversationPageSize}
	if len(v) > conversationPageSize {
		page["items"] = v[:conversationPageSize]
		page["next_cursor"] = stringID(v[conversationPageSize-1].ID)
	}
	return response(page, nil)
}
func (r *RPC) GetConversation(ctx context.Context, q *api.ResourceReq) (*api.JSONResp, error) {
	p := principal(q.Principal)
	c, err := r.Service.Conversation(ctx, p, q.Id)
	if err != nil {
		return nil, err
	}
	m, err := r.Service.Messages(ctx, p, q.Id)
	if err != nil {
		return nil, err
	}
	active, err := r.Service.ActiveRun(ctx, p, q.Id)
	if err != nil {
		return nil, err
	}
	detail := struct {
		Conversation
		Messages    []Message `json:"messages"`
		ActiveRunID string    `json:"active_run_id,omitempty"`
	}{Conversation: c, Messages: m}
	if active != 0 {
		detail.ActiveRunID = stringID(active)
	}
	return response(detail, nil)
}
func (r *RPC) StartRun(ctx context.Context, q *api.StartRunReq) (*api.JSONResp, error) {
	var page PageContext
	if err := json.Unmarshal([]byte(q.PageContextJson), &page); err != nil {
		return nil, errs.Invalid("页面上下文不是 JSON")
	}
	p := principal(q.Principal)
	if p.Role == "buyer" {
		p.BuyerSessionID, _ = metainfo.GetValue(ctx, BuyerSessionMeta)
	}
	if p.Role == "merchant" {
		p.MerchantSessionID, _ = metainfo.GetValue(ctx, MerchantSessionMeta)
	}
	return response(r.Service.Start(ctx, p, q.ConversationId, q.IdempotencyKey, q.Text, page))
}
func (r *RPC) GetRun(ctx context.Context, q *api.ResourceReq) (*api.JSONResp, error) {
	return response(r.Service.GetRun(ctx, principal(q.Principal), q.Id))
}
func (r *RPC) CancelRun(ctx context.Context, q *api.ResourceReq) (*api.JSONResp, error) {
	err := r.Service.Cancel(ctx, principal(q.Principal), q.Id)
	return response(map[string]any{"run_id": stringID(q.Id), "status": "cancelling"}, err)
}
func (r *RPC) ReadEvents(ctx context.Context, q *api.EventsReq) (*api.EventsResp, error) {
	v, done, err := r.Service.Events(ctx, principal(q.Principal), q.RunId, q.After, time.Duration(q.BlockMs)*time.Millisecond)
	if err != nil {
		return nil, err
	}
	out := &api.EventsResp{Events: []*api.Event{}, Done: done}
	for _, e := range v {
		out.Events = append(out.Events, &api.Event{Id: e.ID, Type: e.Type, DataJson: string(e.Data)})
	}
	return out, nil
}
func (r *RPC) GetProposal(ctx context.Context, q *api.ResourceReq) (*api.JSONResp, error) {
	return response(r.Service.Proposal(ctx, principal(q.Principal), q.Id))
}
func (r *RPC) ListProposals(ctx context.Context, q *api.ListReq) (*api.JSONResp, error) {
	p := principal(q.Principal)
	v, err := r.Service.Proposals(ctx, p, q.GetStatus())
	if err != nil {
		return nil, err
	}
	page := map[string]any{"items": v}
	if q.GetStatus() == "pending" && p.Role == "buyer" {
		var total int64
		err := r.Service.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_proposal WHERE owner_key=? AND status='pending' AND expires_at>UTC_TIMESTAMP(3)`, p.Key()).Scan(&total)
		if err != nil {
			return nil, err
		}
		page["total"] = total
	}
	return response(page, nil)
}
func (r *RPC) DecideProposal(ctx context.Context, q *api.DecisionReq) (*api.JSONResp, error) {
	p := principal(q.Principal)
	if p.Role == "buyer" {
		if !r.buyerWriteAuthorized(ctx) {
			return nil, errs.Unauthenticated
		}
		p.BuyerSessionID, _ = metainfo.GetValue(ctx, BuyerSessionMeta)
	}
	if p.Role == "merchant" {
		key, _ := metainfo.GetValue(ctx, MerchantWriteKeyMeta)
		if r.MerchantWriteKey == "" || subtle.ConstantTimeCompare([]byte(key), []byte(r.MerchantWriteKey)) != 1 {
			return nil, errs.Unauthenticated
		}
		p.MerchantSessionID, _ = metainfo.GetValue(ctx, MerchantSessionMeta)
	}
	return response(r.Service.Decide(ctx, p, q.UserCredential, q.ProposalId, q.ProposalVersion, q.Decision))
}

func (r *RPC) PreviewCheckoutSubmit(ctx context.Context, q *api.CheckoutSubmitPreviewReq) (*api.JSONResp, error) {
	if !r.buyerWriteAuthorized(ctx) {
		return nil, errs.Unauthenticated
	}
	p := principal(q.Principal)
	p.BuyerSessionID, _ = metainfo.GetValue(ctx, BuyerSessionMeta)
	return response(r.Service.PreviewCheckoutSubmit(ctx, p, q.UserCredential, q.RunId, q.CheckoutSessionId))
}

// GetInsights：买家返回 {insight: AgentInsight|null}（B-AG-12），商家返回 {items: AgentInsight[]}（M-AG-07）。
func (r *RPC) GetInsights(ctx context.Context, q *api.InsightsReq) (*api.JSONResp, error) {
	p := principal(q.Principal)
	if p.Role == "merchant" {
		return response(r.Service.MerchantInsights(ctx, p, q.UserCredential, q.Page))
	}
	v, err := r.Service.BuyerInsight(ctx, p, q.UserCredential, PageContext{Page: q.Page, ProductID: q.GetProductId(), OrderNo: q.GetOrderNo()})
	return response(map[string]any{"insight": v}, err)
}
func (r *RPC) ListAutomations(ctx context.Context, q *api.ListReq) (*api.JSONResp, error) {
	v, err := r.Service.Automations(ctx, principal(q.Principal))
	return response(map[string]any{"items": v}, err)
}
func (r *RPC) CreateAutomation(ctx context.Context, q *api.CreateAutomationReq) (*api.JSONResp, error) {
	return response(r.Service.CreateAutomation(ctx, principal(q.Principal), q.IdempotencyKey, q.Kind, q.Threshold))
}
func (r *RPC) UpdateAutomation(ctx context.Context, q *api.UpdateAutomationReq) (*api.JSONResp, error) {
	p := principal(q.Principal)
	if p.Role == "buyer" && q.Status == "active" {
		p.BuyerSessionID, _ = metainfo.GetValue(ctx, BuyerSessionMeta)
	}
	return response(r.Service.UpdateAutomation(ctx, p, q.Id, q.Status))
}
func (r *RPC) ListMemories(ctx context.Context, q *api.ListReq) (*api.JSONResp, error) {
	v, err := r.Service.Memories(ctx, principal(q.Principal))
	return response(map[string]any{"items": v}, err)
}
func (r *RPC) DeleteMemory(ctx context.Context, q *api.ResourceReq) (*api.JSONResp, error) {
	err := r.Service.DeleteMemory(ctx, principal(q.Principal), q.Id)
	return response(map[string]any{"deleted": true}, err)
}
func (r *RPC) SubmitFeedback(ctx context.Context, q *api.FeedbackReq) (*api.JSONResp, error) {
	err := r.Service.Feedback(ctx, principal(q.Principal), q.MessageId, q.Rating, q.GetReason())
	return response(map[string]any{"accepted": true}, err)
}
func (r *RPC) DeleteAutomation(ctx context.Context, q *api.ResourceReq) (*api.JSONResp, error) {
	err := r.Service.DeleteAutomation(ctx, principal(q.Principal), q.Id)
	return response(map[string]any{"deleted": true}, err)
}
