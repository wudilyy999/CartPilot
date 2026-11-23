package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bytedance/gopkg/cloud/metainfo"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"
	"github.com/cloudwego/kitex/client/callopt"

	agentapi "github.com/Zesadv7/voyacart-agent/api/gen/agent"
	"github.com/Zesadv7/voyacart-agent/api/gen/llm"
	"github.com/Zesadv7/voyacart-agent/api/gen/llm/llmservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	agent "github.com/Zesadv7/voyacart-agent/services/agent"
)

type agentHTTPConfig struct {
	origin               *url.URL
	key                  string
	writeKey, effectsKey string
	client               *http.Client
	models               llmservice.Client
}

func agentHTTPFromEnv(env *config.Env) (agentHTTPConfig, error) {
	if env.String("AGENT_SERVICE_ADDR", "") == "" {
		return agentHTTPConfig{}, nil
	}
	raw := env.Required("AGENT_SSE_URL")
	key := string(env.Secret("AGENT_INTERNAL_KEY"))
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return agentHTTPConfig{}, errors.New("VC_AGENT_SSE_URL 须为内部 HTTP(S) 源地址")
	}
	if key == "" {
		return agentHTTPConfig{}, errors.New("VC_AGENT_INTERNAL_KEY_FILE 不能为空")
	}
	writeKey, err := rpc.LoadOperationsKey(env, "AGENT_BUYER_WRITE_KEY")
	if err != nil {
		return agentHTTPConfig{}, err
	}
	effectsKey, err := rpc.LoadOperationsKey(env, "AGENT_EFFECTS_RPC_KEY")
	if err != nil {
		return agentHTTPConfig{}, err
	}
	if strings.EqualFold(writeKey, key) || strings.EqualFold(effectsKey, key) || strings.EqualFold(writeKey, effectsKey) {
		return agentHTTPConfig{}, errors.New("助手通用、买家写入与领域交易密钥须相互独立")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = 4 * time.Second
	return agentHTTPConfig{origin: u, key: key, writeKey: writeKey, effectsKey: effectsKey, client: &http.Client{
		Transport: transport,
		Timeout:   2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}, nil
}

func buyerPrincipal(uid int64) agent.Principal {
	return agent.Principal{ID: uid, Role: "buyer", Act: "user", Scopes: []string{
		"assistant.use", "product.read", "cart.read", "coupon.read", "order.read", "aftersale.read", "address.read",
		"cart.write", "checkout.write", "coupon.write", "aftersale.write", "automation.write",
	}}
}

func agentPrincipal(c *app.RequestContext) *agentapi.Principal {
	p := buyerPrincipal(current(c).uid)
	return &agentapi.Principal{Id: p.ID, Role: p.Role, Act: p.Act, Scopes: p.Scopes}
}

func agentCredential(c *app.RequestContext) string {
	return strings.TrimPrefix(string(c.GetHeader("Authorization")), "Bearer ")
}

func agentID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
		return 0, errs.Invalid("编号或游标不正确")
	}
	return id, nil
}

type agentCall[Req any] func(context.Context, *Req, ...callopt.Option) (*agentapi.JSONResp, error)

func agentResource(a *appState, status int, call agentCall[agentapi.ResourceReq]) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		id, err := agentID(c.Param("id"))
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		resp, err := call(ctx, &agentapi.ResourceReq{Principal: agentPrincipal(c), Id: id})
		a.agentJSON(ctx, c, status, resp, err)
	}
}

func agentList(a *appState, call agentCall[agentapi.ListReq]) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		q := &agentapi.ListReq{Principal: agentPrincipal(c)}
		if raw := c.Query("cursor"); raw != "" {
			id, err := agentID(raw)
			if err != nil {
				a.fail(ctx, c, err)
				return
			}
			q.BeforeId = &id
		}
		if status := c.Query("status"); status != "" {
			q.Status = &status
		}
		resp, err := call(ctx, q)
		a.agentJSON(ctx, c, http.StatusOK, resp, err)
	}
}

func (a *appState) registerAgentRoutes(v1 *route.RouterGroup, authd func(app.HandlerFunc) app.HandlerFunc) {
	g := v1.Group("/agent")
	read := func(h app.HandlerFunc) app.HandlerFunc { return a.requestContext(a.requireAuth(h)) }
	write := func(h app.HandlerFunc) app.HandlerFunc { return a.requestContext(authd(h)) }
	writeFromSession := func(h app.HandlerFunc) app.HandlerFunc {
		return a.requestContext(a.requireAuth(a.withIdempotency(func(c *app.RequestContext) string {
			return "agent:" + userSubject(c) + ":" + current(c).sid
		}, h)))
	}
	g.GET("/status", read(a.agentStatus))
	g.GET("/insights", read(a.agentInsights))
	g.GET("/runs/:id/events", read(a.agentEvents))
	if a.agent == nil {
		return
	}
	g.GET("/conversations", read(agentList(a, a.agent.ListConversations)))
	g.POST("/conversations", write(a.agentCreateConversation))
	g.GET("/conversations/:id", read(agentResource(a, http.StatusOK, a.agent.GetConversation)))
	g.POST("/conversations/:id/runs", write(a.agentStartRun))
	g.GET("/runs/:id", read(agentResource(a, http.StatusOK, a.agent.GetRun)))
	g.POST("/runs/:id/checkout-submit-preview", writeFromSession(a.agentPreviewCheckoutSubmit))
	g.POST("/runs/:id/cancel", write(agentResource(a, http.StatusAccepted, a.agent.CancelRun)))
	g.GET("/proposals", read(agentList(a, a.agent.ListProposals)))
	g.GET("/proposals/:id", read(agentResource(a, http.StatusOK, a.agent.GetProposal)))
	g.POST("/proposals/:id/decision", writeFromSession(a.agentDecide))
	g.GET("/automations", read(agentList(a, a.agent.ListAutomations)))
	g.PATCH("/automations/:id", write(a.agentUpdateAutomation))
	g.DELETE("/automations/:id", write(agentResource(a, http.StatusNoContent, a.agent.DeleteAutomation)))
	g.GET("/memories", read(agentList(a, a.agent.ListMemories)))
	g.DELETE("/memories/:id", write(agentResource(a, http.StatusNoContent, a.agent.DeleteMemory)))
	g.POST("/feedback", write(a.agentFeedback))
}

func (a *appState) agentJSON(ctx context.Context, c *app.RequestContext, status int, result *agentapi.JSONResp, err error) {
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	if status == http.StatusNoContent {
		c.Status(status)
		return
	}
	c.Data(status, "application/json", []byte(result.GetJson()))
}

func (a *appState) agentStatus(ctx context.Context, c *app.RequestContext) {
	status := struct {
		Available bool     `json:"available"`
		Label     string   `json:"model_label"`
		Reason    string   `json:"reason,omitempty"`
		Approvals []string `json:"approvable_proposal_kinds"`
	}{Label: "购物助手", Reason: "助手暂时不可用", Approvals: []string{}}
	if a.agent != nil {
		status.Approvals = []string{agentApprovalKind}
		for _, kind := range []string{agentCartKind, agent.CheckoutSubmitKind, agentAftersaleKind, agentCouponKind} {
			if a.agentExecutionScope(kind) != "" {
				status.Approvals = append(status.Approvals, kind)
			}
		}
	}
	if a.agent != nil && a.agentHTTP.models != nil {
		// 可用性按买家场景读取；其它场景已配置模型不能替代它。
		var routes struct {
			Items []struct {
				Scene     string `json:"scene"`
				Available bool   `json:"available"`
			} `json:"items"`
		}
		resp, err := a.agentHTTP.models.Routes(ctx, &llm.Empty{})
		if err == nil {
			err = json.Unmarshal([]byte(resp.GetJson()), &routes)
		}
		if err != nil {
			a.log.WarnContext(ctx, "买家模型路由不可用", "err", err)
		}
		for _, item := range routes.Items {
			if err == nil && item.Scene == "buyer_chat" && item.Available {
				_, err := a.agent.ListConversations(ctx, &agentapi.ListReq{Principal: agentPrincipal(c)})
				if err == nil {
					status.Available, status.Reason = true, ""
				} else {
					a.log.WarnContext(ctx, "买家助手服务不可用", "err", err)
				}
				break
			}
		}
	}
	c.JSON(http.StatusOK, status)
}

func (a *appState) agentInsights(ctx context.Context, c *app.RequestContext) {
	if a.agent == nil {
		a.fail(ctx, c, errs.Degraded("agent"))
		return
	}
	resp, err := a.agent.GetInsights(ctx, &agentapi.InsightsReq{
		Principal: agentPrincipal(c), Page: c.Query("page"), UserCredential: agentCredential(c),
		ProductId: optional(c.Query("product_id")), OrderNo: optional(c.Query("order_no")),
	}, callopt.WithRPCTimeout(10*time.Second))
	if err != nil {
		if e, ok := errs.As(err); !ok || e.Status >= 500 {
			a.log.WarnContext(ctx, "买家页面提示不可用", "err", err)
			err = errs.Degraded("agent")
		}
	}
	a.agentJSON(ctx, c, http.StatusOK, resp, err)
}

func (a *appState) agentCreateConversation(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Title string `json:"title"`
	}
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("会话参数不正确"))
		return
	}
	resp, err := a.agent.CreateConversation(ctx, &agentapi.CreateConversationReq{Principal: agentPrincipal(c), Title: in.Title})
	a.agentJSON(ctx, c, http.StatusCreated, resp, err)
}

func (a *appState) agentStartRun(ctx context.Context, c *app.RequestContext) {
	id, err := agentID(c.Param("id"))
	var in struct {
		Text    string          `json:"text"`
		Context json.RawMessage `json:"context"`
	}
	if err != nil || !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("运行参数不正确"))
		return
	}
	if len(in.Context) == 0 {
		in.Context = json.RawMessage("{}")
	}
	ctx = metainfo.WithValue(ctx, agent.BuyerSessionMeta, current(c).sid)
	resp, err := a.agent.StartRun(ctx, &agentapi.StartRunReq{
		Principal: agentPrincipal(c), ConversationId: id, IdempotencyKey: string(c.GetHeader("Idempotency-Key")),
		Text: in.Text, PageContextJson: string(in.Context),
	})
	a.agentJSON(ctx, c, http.StatusAccepted, resp, err)
}

const agentApprovalKind = "automation"

func (a *appState) agentDecide(ctx context.Context, c *app.RequestContext) {
	id, err := agentID(c.Param("id"))
	var in struct {
		Version  int64  `json:"proposal_version"`
		Decision string `json:"decision"`
	}
	if err != nil || !decode(c, &in) || in.Version <= 0 {
		a.fail(ctx, c, errs.Invalid("预览决策参数不正确"))
		return
	}
	if in.Decision == "approve" {
		// 缺少事务能力的旧提案必须留在 pending，避免进入无法对账的 executing。
		resp, err := a.agent.GetProposal(ctx, &agentapi.ResourceReq{Principal: agentPrincipal(c), Id: id})
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		var p struct {
			Kind   string `json:"kind"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal([]byte(resp.GetJson()), &p); err != nil {
			a.fail(ctx, c, err)
			return
		}
		if p.Kind != agentApprovalKind && a.agentExecutionScope(p.Kind) == "" && (p.Status == "pending" || p.Status == "executing") {
			a.fail(ctx, c, agent.ApprovalUnavailable)
			return
		}
	}
	ctx = metainfo.WithValue(ctx, agent.BuyerSessionMeta, current(c).sid)
	ctx = metainfo.WithValue(ctx, agent.BuyerWriteKeyMeta, a.agentHTTP.writeKey)
	resp, err := a.agent.DecideProposal(ctx, &agentapi.DecisionReq{
		Principal: agentPrincipal(c), ProposalId: id, ProposalVersion: in.Version, Decision: in.Decision, UserCredential: agentCredential(c),
	})
	a.agentJSON(ctx, c, http.StatusOK, resp, err)
}

func (a *appState) agentPreviewCheckoutSubmit(ctx context.Context, c *app.RequestContext) {
	if a.agentExecutionScope(agent.CheckoutSubmitKind) == "" {
		a.fail(ctx, c, agent.ApprovalUnavailable)
		return
	}
	id, err := agentID(c.Param("id"))
	var in agentCheckoutPayload
	if err != nil || !decode(c, &in) || in.SessionID == "" {
		a.fail(ctx, c, errs.Invalid("结算预览参数不正确"))
		return
	}
	ctx = metainfo.WithValue(ctx, agent.BuyerSessionMeta, current(c).sid)
	ctx = metainfo.WithValue(ctx, agent.BuyerWriteKeyMeta, a.agentHTTP.writeKey)
	resp, err := a.agent.PreviewCheckoutSubmit(ctx, &agentapi.CheckoutSubmitPreviewReq{
		Principal: agentPrincipal(c), RunId: id, CheckoutSessionId: in.SessionID, UserCredential: agentCredential(c),
	})
	a.agentJSON(ctx, c, http.StatusCreated, resp, err)
}

func (a *appState) agentUpdateAutomation(ctx context.Context, c *app.RequestContext) {
	id, err := agentID(c.Param("id"))
	var in struct {
		Status string `json:"status"`
	}
	if err != nil || !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("托管任务参数不正确"))
		return
	}
	ctx = metainfo.WithValue(ctx, agent.BuyerSessionMeta, current(c).sid)
	resp, err := a.agent.UpdateAutomation(ctx, &agentapi.UpdateAutomationReq{Principal: agentPrincipal(c), Id: id, Status: in.Status})
	a.agentJSON(ctx, c, http.StatusOK, resp, err)
}

func (a *appState) agentFeedback(ctx context.Context, c *app.RequestContext) {
	var in struct {
		MessageID string  `json:"message_id"`
		Rating    string  `json:"rating"`
		Reason    *string `json:"reason"`
	}
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("反馈参数不正确"))
		return
	}
	id, err := agentID(in.MessageID)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	resp, err := a.agent.SubmitFeedback(ctx, &agentapi.FeedbackReq{Principal: agentPrincipal(c), MessageId: id, Rating: in.Rating, Reason: in.Reason})
	a.agentJSON(ctx, c, http.StatusOK, resp, err)
}

func (a *appState) agentEvents(ctx context.Context, c *app.RequestContext) {
	id, err := agentID(c.Param("id"))
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	cfg := a.agentHTTP
	if cfg.origin == nil {
		a.fail(ctx, c, errs.Degraded("agent"))
		return
	}
	// URL 只来自进程配置。客户端凭据、路径和身份头都不会转发。
	u := *cfg.origin
	u.Path = fmt.Sprintf("/internal/runs/%d/events", id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	who := current(c)
	subject := buyerPrincipal(who.uid)
	subject.BuyerSessionID = who.sid
	principal, err := json.Marshal(subject)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	req.Header.Set("Authorization", "Bearer "+cfg.key)
	req.Header.Set("X-Principal", string(principal))
	req.Header.Set("Accept", "text/event-stream")
	if cursor := c.GetHeader("Last-Event-ID"); len(cursor) != 0 {
		req.Header.Set("Last-Event-ID", string(cursor))
	}
	res, err := cfg.client.Do(req)
	if err != nil {
		a.log.WarnContext(ctx, "助手事件流连接失败", "err", err)
		a.fail(ctx, c, errs.Degraded("agent"))
		return
	}
	contentType, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || contentType != "text/event-stream" {
		if err := res.Body.Close(); err != nil {
			a.log.WarnContext(ctx, "关闭助手事件流失败", "err", err)
		}
		switch res.StatusCode {
		case http.StatusUnauthorized:
			a.fail(ctx, c, errs.Unauthenticated)
		case http.StatusBadRequest:
			a.fail(ctx, c, errs.Invalid("事件游标不正确"))
		case http.StatusNotFound:
			a.fail(ctx, c, errs.NotFound)
		case http.StatusGone:
			a.fail(ctx, c, errs.New(410, "EVENTS_EXPIRED", "事件流已过期，请查看会话记录"))
		default:
			a.log.WarnContext(ctx, "助手事件流返回异常", "status", res.StatusCode)
			a.fail(ctx, c, errs.Degraded("agent"))
		}
		return
	}
	setSSEHeaders(c)
	c.Response.ImmediateHeaderFlush = true
	c.SetBodyStream(res.Body, -1)
}

func setSSEHeaders(c *app.RequestContext) {
	c.SetContentType("text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
}
