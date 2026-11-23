package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	agent "github.com/Zesadv7/voyacart-agent/services/agent"
)

func registerInternalRoutes(h *server.Hertz, a *appState) {
	h.POST("/internal/payments/notify/:channel", a.requestContext(a.paymentNotify))
	if a.agentHTTP.key == "" {
		return
	}
	internal := func(key string, next app.HandlerFunc) app.HandlerFunc {
		return a.requestContext(func(ctx context.Context, c *app.RequestContext) {
			if key == "" || subtle.ConstantTimeCompare(c.GetHeader("X-Internal-Authorization"), []byte("Bearer "+key)) != 1 {
				a.fail(ctx, c, errs.Unauthenticated)
				return
			}
			next(ctx, c)
		})
	}
	h.POST("/internal/agent-delegations", internal(a.agentHTTP.key, a.issueAgentDelegation))
	h.POST("/internal/agent-notifications", internal(a.agentHTTP.key, a.sendAgentNotice))
	h.POST("/internal/agent-tools/:name", internal(a.agentHTTP.key, a.agentTool))
	h.POST("/internal/agent-previews/:kind", internal(a.agentHTTP.key, a.agentPreview))
	h.POST("/internal/agent-executions/by-request", internal(a.agentHTTP.writeKey, a.agentExecutionReceipt))
	h.POST("/internal/agent-executions/:kind", internal(a.agentHTTP.writeKey, a.agentExecute))
}

type agentGrant struct {
	ID     int64    `json:"uid"`
	SID    string   `json:"sid"`
	Run    string   `json:"run_id"`
	Scopes []string `json:"scopes"`
}

func (a *appState) issueAgentDelegation(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Principal agent.Principal `json:"principal"`
		Run       string          `json:"run_id"`
		TTL       int64           `json:"ttl_seconds"`
	}
	if !decode(c, &in) || in.Run == "" || len(in.Run) > 40 || in.TTL <= 0 || in.TTL > 120 {
		a.fail(ctx, c, errs.Invalid("委托参数不正确"))
		return
	}
	p := in.Principal
	if p.Validate() != nil || p.Role != "buyer" || p.Act != "user" || p.BuyerSessionID == "" {
		a.fail(ctx, c, errs.AgentScopeDenied)
		return
	}
	alive, err := a.sessions.Alive(ctx, p.ID, p.BuyerSessionID)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	if !alive {
		a.fail(ctx, c, errs.Unauthenticated)
		return
	}
	grant := agentGrant{ID: p.ID, SID: p.BuyerSessionID, Run: in.Run}
	for _, scope := range buyerPrincipal(p.ID).Scopes {
		if p.Has(scope) {
			grant.Scopes = append(grant.Scopes, scope)
		}
	}
	raw, err := json.Marshal(grant)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	var nonce [32]byte
	rand.Read(nonce[:])
	token := base64.RawURLEncoding.EncodeToString(nonce[:])
	if err := a.rdb.Set(ctx, a.prefix+"agent:grant:"+token, raw, time.Duration(in.TTL)*time.Second).Err(); err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]string{"token": token})
}

func (a *appState) agentToolBuyer(ctx context.Context, raw string, authority agent.Authority, scope string) (int64, error) {
	if authority.Principal.Act == "user" && authority.RunID != "" {
		return 0, errs.Unauthenticated
	}
	return a.agentBuyer(ctx, raw, authority, scope)
}

func (a *appState) agentBuyer(ctx context.Context, raw string, authority agent.Authority, scope string) (int64, error) {
	p := authority.Principal
	if err := p.Validate(); err != nil || p.Role != "buyer" || !p.Has(scope) {
		return 0, errs.AgentScopeDenied
	}
	var uid int64
	var sid string
	switch p.Act {
	case "user":
		claims, err := a.verify.Verify(raw)
		if err != nil {
			return 0, errs.Unauthenticated
		}
		uid, sid = claims.UserID(), claims.SID
		if p.BuyerSessionID != "" && p.BuyerSessionID != sid {
			return 0, errs.AgentScopeDenied
		}
	case "agent":
		if len(raw) != 43 {
			return 0, errs.Unauthenticated
		}
		stored, err := a.rdb.Get(ctx, a.prefix+"agent:grant:"+raw).Bytes()
		if errors.Is(err, redis.Nil) {
			return 0, errs.Unauthenticated
		}
		if err != nil {
			return 0, err
		}
		var grant agentGrant
		if err := json.Unmarshal(stored, &grant); err != nil {
			return 0, err
		}
		if grant.Run != authority.RunID || !slices.Contains(grant.Scopes, scope) {
			return 0, errs.AgentScopeDenied
		}
		uid, sid = grant.ID, grant.SID
	}
	if uid != p.ID || !buyerPrincipal(uid).Has(scope) {
		return 0, errs.AgentScopeDenied
	}
	alive, err := a.sessions.Alive(ctx, uid, sid)
	if err != nil {
		return 0, err
	}
	if !alive {
		return 0, errs.Unauthenticated
	}
	return uid, nil
}

func (a *appState) sendAgentNotice(ctx context.Context, c *app.RequestContext) {
	var n agent.Notice
	if !decode(c, &n) || n.UserType != "buyer" || n.Type != "assistant" ||
		!strings.HasPrefix(n.IdempotencyKey, "agent-automation:") ||
		(n.Link != "" && (!strings.HasPrefix(n.Link, "/") || strings.HasPrefix(n.Link, "//") || strings.Contains(n.Link, "\\"))) {
		a.fail(ctx, c, errs.Invalid("助手通知参数不正确"))
		return
	}
	id, err := a.notices.Send(ctx, &notify.SendReq{
		UserType: "buyer", UserId: n.UserID, Type: n.Type, Title: n.Title, Body: n.Body,
		Link: optional(n.Link), IdempotencyKey: n.IdempotencyKey,
	})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]string{"id": idString(id)})
}

func (a *appState) agentTool(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Authority agent.Authority `json:"authority"`
		Args      json.RawMessage `json:"args"`
	}
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("工具参数不正确"))
		return
	}
	name := c.Param("name")
	for _, def := range agent.Registry() {
		if def.Role != "buyer" || def.Name != name || def.Kind != "" {
			continue
		}
		uid, err := a.agentToolBuyer(ctx, agentCredential(c), in.Authority, def.Scope)
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		if _, err := def.Schema.Validate(in.Args); err != nil {
			a.fail(ctx, c, err)
			return
		}
		out, err := a.readAgentTool(ctx, uid, name, in.Args)
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		c.JSON(http.StatusOK, out)
		return
	}
	a.fail(ctx, c, errs.AgentScopeDenied)
}
