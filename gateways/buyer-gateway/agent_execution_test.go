package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/gopkg/cloud/metainfo"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"
	kitex "github.com/cloudwego/kitex/server"
	"github.com/redis/go-redis/v9"

	agentapi "github.com/Zesadv7/voyacart-agent/api/gen/agent"
	"github.com/Zesadv7/voyacart-agent/api/gen/agent/agentservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/api/gen/cart/cartservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	agent "github.com/Zesadv7/voyacart-agent/services/agent"
)

type agentCheckoutOrders struct {
	orderservice.Client
	request atomic.Pointer[order.AgentCheckoutReq]
}

func (*agentCheckoutOrders) GetCheckout(_ context.Context, req *order.CheckoutRef, _ ...callopt.Option) (*order.CheckoutView, error) {
	if req.GetBuyerId() != 42 || req.GetSessionId() != "CK1" {
		return nil, errs.NotFound
	}
	return &order.CheckoutView{Id: "CK1", Version: "checkout-v1",
		Address: &order.CheckoutAddress{Region: "上海市", Detail: "不进入提案的详细地址"},
		Price:   &order.PriceBreakdown{PayableCents: 1200},
	}, nil
}

func (o *agentCheckoutOrders) ExecuteAgentCheckout(_ context.Context, req *order.AgentCheckoutReq, _ ...callopt.Option) (*order.AgentCheckoutReceipt, error) {
	if !o.request.CompareAndSwap(nil, req) {
		return nil, errs.Conflict("duplicate")
	}
	return nil, errs.OutcomeUnknown
}

func (o *agentCheckoutOrders) GetAgentCheckoutReceipt(_ context.Context, req *order.AgentCheckoutRef, _ ...callopt.Option) (*order.AgentCheckoutReceipt, error) {
	if accepted := o.request.Load(); accepted != nil && *req == *accepted.Ref {
		return &order.AgentCheckoutReceipt{Status: "executed", TradeNo: new("T123")}, nil
	}
	return &order.AgentCheckoutReceipt{Status: "not_found"}, nil
}

type agentRemoveCarts struct {
	cartservice.Client
	write    agentWriteCarts
	previews atomic.Int32
	lookups  atomic.Int32
	request  atomic.Pointer[cart.AgentRemoveReq]
}

func (c *agentRemoveCarts) PreviewAgentRemove(_ context.Context, req *cart.RemoveReq, _ ...callopt.Option) (*cart.AgentRemoveSnapshot, error) {
	c.previews.Add(1)
	if req.GetUserId() != 42 || len(req.GetSkuIds()) != 1 || req.GetSkuIds()[0] != 9007199254740993 {
		return nil, errs.Invalid("测试收到意外购物车预览")
	}
	return &cart.AgentRemoveSnapshot{Lines: []*cart.AgentRemoveLine{
		{SkuId: req.GetSkuIds()[0], Title: "耳机", Quantity: 2, Selected: true, Valid: true, PriceAtAddCents: 2000, AddedAt: "2026-11-18T00:00:00Z"},
	}}, nil
}

func (c *agentRemoveCarts) ExecuteAgentRemove(_ context.Context, req *cart.AgentRemoveReq, _ ...callopt.Option) (*cart.AgentRemoveReceipt, error) {
	c.request.Store(req)
	return &cart.AgentRemoveReceipt{Status: "executed"}, nil
}

func (c *agentRemoveCarts) GetAgentRemoveReceipt(ctx context.Context, req *cart.AgentRemoveRef, opts ...callopt.Option) (*cart.AgentRemoveReceipt, error) {
	c.lookups.Add(1)
	if accepted := c.request.Load(); accepted != nil && *req == *accepted.Ref {
		return &cart.AgentRemoveReceipt{Status: "executed"}, nil
	}
	return c.write.GetAgentRemoveReceipt(ctx, req, opts...)
}

func (c *agentRemoveCarts) PreviewAgentCartWrite(ctx context.Context, req *cart.ByUserReq, opts ...callopt.Option) (*cart.AgentRemoveSnapshot, error) {
	return c.write.PreviewAgentCartWrite(ctx, req, opts...)
}

func (c *agentRemoveCarts) ExecuteAgentCartWrite(ctx context.Context, req *cart.AgentCartWriteReq, opts ...callopt.Option) (*cart.AgentRemoveReceipt, error) {
	return c.write.ExecuteAgentCartWrite(ctx, req, opts...)
}

func TestAgentCheckoutSubmitHTTPAndUnknownReceipt(t *testing.T) {
	h := newCartHarness(t)
	ctx := context.Background()
	h.state.agentHTTP.key = "test-agent-key"
	h.state.agentHTTP.writeKey = "test-buyer-write-key"
	h.state.agentHTTP.effectsKey = "test-effects-key"
	orders, carts := &agentCheckoutOrders{}, &agentRemoveCarts{}
	writeCarts := &carts.write
	h.stocks.available[11] = 4
	h.state.orders, h.state.carts = orders, carts
	internalURL := startBuyerHTTP(t, func(hz *server.Hertz) { registerInternalRoutes(hz, h.state) })
	client := &http.Client{Timeout: 3 * time.Second}
	commerce := &agent.HTTPCommerce{BaseURL: internalURL, ServiceSecret: h.state.agentHTTP.key, BuyerWriteKey: h.state.agentHTTP.writeKey, Client: client}
	delegator := &agent.HTTPDelegator{BaseURL: internalURL, ServiceSecret: h.state.agentHTTP.key, Client: client}
	ids, err := idgen.New(7)
	if err != nil {
		t.Fatal(err)
	}
	db := testkit.MySQL(t, "../../services/agent/migrations")
	svc := agent.New(db, h.state.rdb.(redis.UniversalClient), h.state.prefix, ids, commerce, delegator, nil)
	addr := startKitex(t, func(ln net.Listener) kitex.Server {
		return agentservice.NewServer(&agent.RPC{Service: svc, BuyerWriteKey: h.state.agentHTTP.writeKey}, rpc.ServerOptions(ln)...)
	})
	h.state.agent = agentservice.MustNewClient("agent", downstream(addr)...)

	owner := h.header
	credential := strings.TrimPrefix(owner.Value, "Bearer ")
	claims, err := h.state.verify.Verify(credential)
	if err != nil {
		t.Fatal(err)
	}
	p := buyerPrincipal(42)
	p.BuyerSessionID = claims.SID
	conv, err := svc.CreateConversation(ctx, p, "结算")
	if err != nil {
		t.Fatal(err)
	}
	run, err := svc.Start(ctx, p, conv.ID, "run-1", "核对购物车", agent.PageContext{Page: "cart"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE agent_run SET status='succeeded',active_slot=NULL WHERE id=?`, run.ID); err != nil {
		t.Fatal(err)
	}
	previewPath := "/agent/runs/" + idString(run.ID) + "/checkout-submit-preview"
	body := map[string]string{"checkout_session_id": "CK1"}
	h.as(42)
	if out := h.do("POST", previewPath, "preview-new-session", body); out.Code != http.StatusForbidden {
		t.Fatalf("另一个登录态不得使用旧运行发起：%d %s", out.Code, out.Body)
	}
	h.header = owner
	out := h.do("POST", previewPath, "preview-1", body)
	var proposal agent.Proposal
	if out.Code != http.StatusCreated || json.Unmarshal(out.Body.Bytes(), &proposal) != nil ||
		proposal.ConversationID != conv.ID || proposal.RunID != run.ID || proposal.Kind != agent.CheckoutSubmitKind ||
		proposal.Status != "pending" || orders.request.Load() != nil || strings.Contains(out.Body.String(), "详细地址") {
		t.Fatalf("仅在所属运行生成脱敏待确认预览：%d %s", out.Code, out.Body)
	}
	h.as(42)
	if out := h.do("POST", previewPath, "preview-1", body); out.Code != http.StatusForbidden {
		t.Fatalf("其他登录态不能读到原会话的幂等缓存：%d %s", out.Code, out.Body)
	}
	h.header = owner
	status := h.do("GET", "/agent/status", "", nil)
	if status.Code != 200 || !strings.Contains(status.Body.String(), `"checkout_submit"`) || !strings.Contains(status.Body.String(), `"cart_changes"`) {
		t.Fatalf("助手能力：%d %s", status.Code, status.Body)
	}
	path := "/agent/proposals/" + idString(proposal.ID)
	h.as(42)
	approve := map[string]any{"proposal_version": 1, "decision": "approve"}
	if out := h.do("POST", path+"/decision", "decision-other-session", approve); out.Code != http.StatusForbidden || orders.request.Load() != nil {
		t.Fatalf("切换登录态不得确认：%d %s", out.Code, out.Body)
	}
	h.header = owner
	untrusted := metainfo.WithValue(ctx, agent.BuyerSessionMeta, p.BuyerSessionID)
	untrusted = metainfo.WithValue(untrusted, agent.BuyerWriteKeyMeta, h.state.agentHTTP.key)
	decision := &agentapi.DecisionReq{
		Principal:  &agentapi.Principal{Id: p.ID, Role: p.Role, Act: p.Act, Scopes: p.Scopes},
		ProposalId: proposal.ID, ProposalVersion: 1, Decision: "approve", UserCredential: credential,
	}
	if _, err := h.state.agent.DecideProposal(untrusted, decision); !errs.Is(err, errs.Unauthenticated) || orders.request.Load() != nil {
		t.Fatalf("Agent RPC 应拒绝通用密钥提交买家决策：%v", err)
	}
	if out := h.do("POST", path+"/decision", "decision-wrong-version", map[string]any{"proposal_version": 2, "decision": "approve"}); out.Code != http.StatusPreconditionFailed {
		t.Fatalf("确认需要预览版本：%d %s", out.Code, out.Body)
	}
	if out := h.do("POST", path+"/decision", "decision-1", approve); out.Code != http.StatusGatewayTimeout ||
		orders.request.Load().GetRef().GetBuyerId() != 42 || orders.request.Load().GetRef().GetProposalId() != proposal.ID ||
		orders.request.Load().GetSessionId() != "CK1" || orders.request.Load().GetVersion() != "checkout-v1" {
		t.Fatalf("执行只传入原快照，超时返回未知：%d %s", out.Code, out.Body)
	}
	if out := h.do("POST", path+"/decision", "decision-retry", approve); out.Code != http.StatusOK || !strings.Contains(out.Body.String(), `"status":"executing"`) {
		t.Fatalf("查询中不得重下单：%d %s", out.Code, out.Body)
	}
	h.as(42)
	if out := h.do("POST", path+"/decision", "decision-retry", approve); out.Code != http.StatusForbidden {
		t.Fatalf("其他登录态不能命中原确认回执缓存：%d %s", out.Code, out.Body)
	}
	h.header = owner
	if err := svc.ReconcileProposals(ctx); err != nil || carts.lookups.Load() != 0 {
		t.Fatalf("结算提案只查询订单回执：%v，购物车查单次数 %d", err, carts.lookups.Load())
	}
	if out := h.do("GET", path, "", nil); out.Code != http.StatusOK || !strings.Contains(out.Body.String(), `"status":"executed"`) ||
		!strings.Contains(out.Body.String(), `"link":"/pay/T123"`) {
		t.Fatalf("查询回执应收敛并返回收银台：%d %s", out.Code, out.Body)
	}

	grant, err := delegator.Issue(ctx, p, idString(run.ID), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	delegated := p
	delegated.Act = "agent"
	a := agent.Authority{Principal: delegated, RunID: idString(run.ID), Token: grant}
	if _, err := commerce.Preview(ctx, a, agent.CheckoutSubmitKind, json.RawMessage(`{"checkout_session_id":"CK1"}`)); !errs.Is(err, errs.AgentScopeDenied) {
		t.Fatalf("委托不能发起提交订单预览：%v", err)
	}
	mixed := json.RawMessage(`{"changes":[{"sku_id":"9007199254740993","action":"remove","quantity":0},{"sku_id":"9007199254740993","action":"add","quantity":1}]}`)
	if _, err := commerce.Preview(ctx, a, agentCartKind, mixed); err == nil || carts.previews.Load() != 0 || carts.request.Load() != nil {
		t.Fatalf("重复规格计划须整体拒绝：%v", err)
	}
	remove := json.RawMessage(`{"changes":[{"sku_id":"9007199254740993","action":"remove","quantity":0}]}`)
	v, err := commerce.Preview(ctx, a, agentCartKind, remove)
	if err != nil || !strings.Contains(string(v.Snapshot), `"sku_id":"9007199254740993"`) || !strings.Contains(string(v.Lines), "黑 · SKU 9007199254740993") {
		t.Fatalf("移除预览保留 64 位规格字符串：%s，%v", v.Snapshot, err)
	}
	fp, err := agent.ProposalFingerprint(agentCartKind, v.Payload, v.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	in := agent.Execution{ProposalID: "1200", Kind: agentCartKind, Payload: v.Payload, Snapshot: v.Snapshot, Fingerprint: fp}
	a.Principal = p
	a.Token = grant
	if _, err := commerce.Execute(ctx, a, in); !errs.Is(err, errs.Unauthenticated) || carts.request.Load() != nil {
		t.Fatalf("伪装成 user 的委托令牌不得执行：%v", err)
	}
	a.Token = credential
	generic := *commerce
	generic.BuyerWriteKey = h.state.agentHTTP.key
	if _, err := generic.Execute(ctx, a, in); !errs.Is(err, errs.Unauthenticated) || carts.request.Load() != nil {
		t.Fatalf("通用密钥不得执行：%v", err)
	}
	if _, err := generic.Lookup(ctx, p.Key(), in.Kind, in.ProposalID); !errs.Is(err, errs.Unauthenticated) {
		t.Fatalf("通用密钥不得查询执行回执：%v", err)
	}
	in.Fingerprint = strings.Repeat("a", 64)
	if _, err := commerce.Execute(ctx, a, in); err == nil || carts.request.Load() != nil {
		t.Fatalf("指纹变化不得执行：%v", err)
	}
	in.Fingerprint = fp
	if result, err := commerce.Execute(ctx, a, in); err != nil || result.Status != "executed" ||
		carts.request.Load().GetLines()[0].GetSkuId() != 9007199254740993 || carts.request.Load().GetLines()[0].GetQuantity() != 2 {
		t.Fatalf("移除的执行结果：%v，%v", result, err)
	}
	if result, err := commerce.Lookup(ctx, p.Key(), in.Kind, in.ProposalID); err != nil || result.Status != "executed" {
		t.Fatalf("移除回执查询：%v，%v", result, err)
	}
	if result, err := commerce.Lookup(ctx, buyerPrincipal(43).Key(), in.Kind, in.ProposalID); err != nil || result.Status != "not_found" {
		t.Fatalf("回执按买家隔离：%v，%v", result, err)
	}

	// 新模式走真实 Agent 提案库、原登录会话确认、买家网关及回执查询。
	cartRun, err := svc.Start(ctx, p, conv.ID, "run-cart-write", "调整购物车", agent.PageContext{Page: "cart"})
	if err != nil {
		t.Fatal(err)
	}
	cartRun, err = svc.Claim(ctx, cartRun.ID, "cart-test-worker")
	if err != nil {
		t.Fatal(err)
	}
	grant, err = delegator.Issue(ctx, p, idString(cartRun.ID), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	cartAuthority := agent.Authority{Principal: delegated, RunID: idString(cartRun.ID), Token: grant}
	mixed = json.RawMessage(`{"changes":[{"sku_id":"9","action":"set","quantity":3},{"sku_id":"10","action":"remove","quantity":0},{"sku_id":"11","action":"add","quantity":6}]}`)
	v, err = commerce.Preview(ctx, cartAuthority, agentCartKind, mixed)
	if err != nil || writeCarts.request.Load() != nil || !strings.Contains(string(v.Payload), agent.CartWriteMode) {
		t.Fatalf("混合批次只生成只读预览：%v %v", v, err)
	}
	cartProposal, err := svc.SaveProposal(ctx, cartRun, agent.Definition{Kind: agentCartKind, Scope: "cart.write"}, v, "调整购物车")
	if err != nil {
		t.Fatal(err)
	}
	cartPath := "/agent/proposals/" + idString(cartProposal.ID) + "/decision"
	h.as(42)
	if out := h.do("POST", cartPath, "cart-other-session", approve); out.Code != http.StatusForbidden || writeCarts.request.Load() != nil {
		t.Fatalf("新模式也需原会话确认：%d %s", out.Code, out.Body)
	}
	h.header = owner
	if out := h.do("POST", cartPath, "cart-confirm", approve); out.Code != http.StatusOK || !strings.Contains(out.Body.String(), `"status":"executed"`) {
		t.Fatalf("原会话确认新模式：%d %s", out.Code, out.Body)
	}
	accepted := writeCarts.request.Load()
	if accepted == nil || accepted.GetRef().GetProposalId() != cartProposal.ID || len(accepted.GetChanges()) != 3 || accepted.GetChanges()[2].GetItem().GetQuantity() != 4 {
		t.Fatalf("原提案 ID 与限购后的数量：%v", accepted)
	}
	if result, err := commerce.Lookup(ctx, p.Key(), agentCartKind, idString(cartProposal.ID)); err != nil || result.Status != "executed" || !strings.Contains(string(result.Result), "已更新购物车商品") {
		t.Fatalf("新回执查询：%v %v", result, err)
	}
}
