package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bytedance/gopkg/cloud/metainfo"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/Zesadv7/voyacart-agent/api/gen/agent"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	agentcore "github.com/Zesadv7/voyacart-agent/services/agent"
)

func (g *gateway) registerAgent(r *route.RouterGroup) {
	read := func(h app.HandlerFunc) app.HandlerFunc { return g.require("assistant.use", h) }
	write := func(h app.HandlerFunc) app.HandlerFunc { return read(g.idempotent(staffSubject, h)) }
	r.POST("/agent/product-drafts", g.require("products.edit", g.productDraft))
	r.GET("/agent/product-drafts/:id", g.require("products.edit", g.productDraft))
	r.GET("/agent/status", read(g.agentStatus))
	r.GET("/agent/insights", read(g.agentInsights))
	r.GET("/agent/conversations", read(g.agentList))
	r.POST("/agent/conversations", write(g.createConversation))
	r.GET("/agent/conversations/:id", read(g.agentResource))
	r.POST("/agent/conversations/:id/runs", write(g.startRun))
	r.GET("/agent/runs/:id", read(g.agentResource))
	r.GET("/agent/runs/:id/events", read(g.agentEvents))
	r.POST("/agent/runs/:id/cancel", write(g.agentResource))
	r.GET("/agent/proposals", read(g.agentList))
	r.GET("/agent/proposals/:id", read(g.agentResource))
	r.POST("/agent/proposals/:id/decision", write(g.agentDecision))
	r.GET("/agent/automations", read(g.agentList))
}

func agentPrincipal(c *app.RequestContext) *agent.Principal {
	who := current(c)
	return &agent.Principal{Id: who.staff, ShopId: who.shop, Role: "merchant", Act: "user", Scopes: agentScopes(who.access.GetPermissions())}
}

// 仅转换已有权限的名称，不从助手访问权限派生自动化写权限。
func agentScopes(permissions []string) []string {
	scopes := make([]string, 0, len(permissions))
	for _, p := range permissions {
		switch p {
		case "assistant.use":
			scopes = append(scopes, p)
		case "products.view":
			scopes = append(scopes, "product.read")
		case "products.edit":
			scopes = append(scopes, "product.write")
		case "orders.view":
			scopes = append(scopes, "order.read")
		case "aftersale.view":
			scopes = append(scopes, "aftersale.read")
		case "inventory.view":
			scopes = append(scopes, "inventory.read")
		case "inventory.adjust":
			scopes = append(scopes, "inventory.write")
		case "data.view":
			scopes = append(scopes, "data.read")
		}
	}
	return scopes
}

func credential(c *app.RequestContext) string {
	return strings.TrimPrefix(string(c.GetHeader("Authorization")), "Bearer ")
}

func (g *gateway) agentResponse(ctx context.Context, c *app.RequestContext, status int, out *agent.JSONResp, err error) {
	if err != nil {
		if _, business := errs.As(err); !business {
			err = errs.Degraded("agent")
		}
		g.fail(ctx, c, err)
		return
	}
	if status == http.StatusNoContent {
		c.Status(status)
		return
	}
	payload := []byte(out.GetJson())
	if !json.Valid(payload) {
		g.fail(ctx, c, errs.Degraded("agent"))
		return
	}
	c.Data(status, "application/json", payload)
}

func (g *gateway) agentStatus(ctx context.Context, c *app.RequestContext) {
	_, err := g.agent.ListConversations(ctx, &agent.ListReq{Principal: agentPrincipal(c)})
	if err != nil {
		c.JSON(http.StatusOK, map[string]any{"available": false, "model_label": "", "reason": "助手服务暂时不可用"})
		return
	}
	kinds := []string{}
	for _, kind := range []string{"price_changes", "inventory_adjustments"} {
		_, scope := merchantWritePermission(kind)
		if g.agentWriteKey != "" && g.agentEffectsKey != "" && slices.Contains(agentPrincipal(c).GetScopes(), scope) {
			kinds = append(kinds, kind)
		}
	}
	c.JSON(http.StatusOK, map[string]any{"available": true, "model_label": g.agentModel, "approvable_proposal_kinds": kinds})
}

func (g *gateway) agentInsights(ctx context.Context, c *app.RequestContext) {
	p := agentPrincipal(c)
	page, token := c.Query("page"), credential(c)
	// 每次进入前仍校验登录和当前权限，只合并同员工、同店、同会话及同权限的在途请求。
	key := fmt.Sprintf("%d:%d:%s:%s:%s", p.GetId(), p.GetShopId(), current(c).sid, strings.Join(p.GetScopes(), ","), page)
	pending := g.agentReads.DoChan(key, func() (any, error) {
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		return g.agent.GetInsights(work, &agent.InsightsReq{Principal: p, Page: page, UserCredential: token})
	})
	select {
	case <-ctx.Done():
		g.fail(ctx, c, ctx.Err())
	case shared := <-pending:
		if shared.Err != nil {
			g.agentResponse(ctx, c, http.StatusOK, nil, shared.Err)
			return
		}
		g.agentResponse(ctx, c, http.StatusOK, shared.Val.(*agent.JSONResp), nil)
	}
}

func (g *gateway) agentList(ctx context.Context, c *app.RequestContext) {
	req := &agent.ListReq{Principal: agentPrincipal(c)}
	var out *agent.JSONResp
	var err error
	switch c.FullPath() {
	case routePrefix + "/agent/conversations":
		if cursor := c.Query("before_id"); cursor != "" {
			n, parseErr := parseID("before_id", cursor)
			if parseErr != nil {
				g.fail(ctx, c, parseErr)
				return
			}
			req.BeforeId = &n
		}
		out, err = g.agent.ListConversations(ctx, req)
	case routePrefix + "/agent/proposals":
		if status := c.Query("status"); status != "" {
			req.Status = &status
		}
		out, err = g.agent.ListProposals(ctx, req)
	case routePrefix + "/agent/automations":
		out, err = g.agent.ListAutomations(ctx, req)
	}
	g.agentResponse(ctx, c, http.StatusOK, out, err)
}

func (g *gateway) createConversation(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Title string `json:"title"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	out, err := g.agent.CreateConversation(ctx, &agent.CreateConversationReq{Principal: agentPrincipal(c), Title: in.Title})
	g.agentResponse(ctx, c, http.StatusCreated, out, err)
}

func (g *gateway) startRun(ctx context.Context, c *app.RequestContext) {
	n, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	var in struct {
		Text    string          `json:"text"`
		Context json.RawMessage `json:"context"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	if len(in.Context) == 0 {
		in.Context = []byte("{}")
	}
	ctx = metainfo.WithValue(ctx, agentcore.MerchantSessionMeta, current(c).sid)
	out, err := g.agent.StartRun(ctx, &agent.StartRunReq{
		Principal: agentPrincipal(c), ConversationId: n, IdempotencyKey: g.domainRequest(c, "agent.run"),
		Text: in.Text, PageContextJson: string(in.Context),
	})
	g.agentResponse(ctx, c, http.StatusAccepted, out, err)
}

func (g *gateway) agentDecision(ctx context.Context, c *app.RequestContext) {
	n, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	var in struct {
		Version  int64  `json:"proposal_version"`
		Decision string `json:"decision"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	ctx = metainfo.WithValue(ctx, agentcore.MerchantSessionMeta, current(c).sid)
	ctx = metainfo.WithValue(ctx, agentcore.MerchantWriteKeyMeta, g.agentWriteKey)
	out, err := g.agent.DecideProposal(ctx, &agent.DecisionReq{Principal: agentPrincipal(c), ProposalId: n, ProposalVersion: in.Version,
		Decision: in.Decision, UserCredential: credential(c)})
	g.agentResponse(ctx, c, http.StatusOK, out, err)
}

func (g *gateway) agentResource(ctx context.Context, c *app.RequestContext) {
	n, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	req := &agent.ResourceReq{Principal: agentPrincipal(c), Id: n}
	var out *agent.JSONResp
	status := http.StatusOK
	switch c.FullPath() {
	case routePrefix + "/agent/conversations/:id":
		out, err = g.agent.GetConversation(ctx, req)
	case routePrefix + "/agent/runs/:id":
		out, err = g.agent.GetRun(ctx, req)
	case routePrefix + "/agent/runs/:id/cancel":
		out, err = g.agent.CancelRun(ctx, req)
	case routePrefix + "/agent/proposals/:id":
		out, err = g.agent.GetProposal(ctx, req)
	}
	g.agentResponse(ctx, c, status, out, err)
}

var streamCursor = regexp.MustCompile(`^[0-9]{1,20}-[0-9]{1,20}$`)
var streamEvent = regexp.MustCompile(`^[a-z_.]{1,64}$`)

func (g *gateway) agentEvents(ctx context.Context, c *app.RequestContext) {
	n, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	after := string(c.GetHeader("Last-Event-ID"))
	if after != "" && !streamCursor.MatchString(after) {
		g.fail(ctx, c, errs.InvalidField("Last-Event-ID", "事件游标不合法"))
		return
	}
	req := &agent.EventsReq{Principal: agentPrincipal(c), RunId: n, After: after, BlockMs: 1000}
	first, err := g.agent.ReadEvents(ctx, req)
	if err != nil {
		g.agentResponse(ctx, c, 0, nil, err)
		return
	}
	who := current(c)
	streamCtx, cancel := context.WithDeadline(ctx, who.expires)
	reader, writer := io.Pipe()
	c.Response.Header.Set("Content-Type", "text/event-stream")
	c.Response.Header.Set("X-Accel-Buffering", "no")
	c.Response.SetBodyStream(reader, -1)
	go func() {
		defer cancel()
		defer writer.Close()
		for page := first; streamCtx.Err() == nil; {
			if len(page.GetEvents()) == 0 && !page.GetDone() {
				if _, err := io.WriteString(writer, ": ping\n\n"); err != nil {
					return
				}
			}
			for _, event := range page.GetEvents() {
				var compact bytes.Buffer
				if !streamCursor.MatchString(event.GetId()) || !streamEvent.MatchString(event.GetType()) ||
					json.Compact(&compact, []byte(event.GetDataJson())) != nil {
					g.log.ErrorContext(streamCtx, "助手事件格式不合法")
					return
				}
				if _, err := fmt.Fprintf(writer, "id: %s\nevent: %s\ndata: %s\n\n", event.GetId(), event.GetType(), compact.Bytes()); err != nil {
					return
				}
				req.After = event.GetId()
			}
			if page.GetDone() {
				return
			}
			alive, err := g.sessions.Alive(streamCtx, who.staff, who.sid)
			if err != nil || !alive {
				return
			}
			access, err := g.merchant.GetStaffAccess(streamCtx, &merchant.StaffShopReq{AccountId: who.staff, ShopId: who.shop})
			if err != nil || !slices.Contains(access.GetPermissions(), "assistant.use") {
				return
			}
			req.Principal.Scopes = agentScopes(access.GetPermissions())
			page, err = g.agent.ReadEvents(streamCtx, req)
			if err != nil {
				g.log.WarnContext(streamCtx, "助手事件流已断开")
				return
			}
		}
	}()
}
