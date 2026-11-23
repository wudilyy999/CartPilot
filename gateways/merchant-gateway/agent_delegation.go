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
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	agentcore "github.com/Zesadv7/voyacart-agent/services/agent"
)

func (g *gateway) internalAgent(secret string, next app.HandlerFunc) app.HandlerFunc {
	prefix := []byte("Bearer " + secret)
	return func(ctx context.Context, c *app.RequestContext) {
		if secret == "" || subtle.ConstantTimeCompare(c.GetHeader("X-Internal-Authorization"), prefix) != 1 {
			g.fail(ctx, c, errs.Unauthenticated)
			return
		}
		next(ctx, c)
	}
}

type merchantAgentGrant struct {
	StaffID int64    `json:"staff_id"`
	ShopID  int64    `json:"shop_id"`
	Session string   `json:"session_id"`
	Run     string   `json:"run_id"`
	Scopes  []string `json:"scopes"`
}

func (g *gateway) issueAgentDelegation(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Principal agentcore.Principal `json:"principal"`
		Run       string              `json:"run_id"`
		TTL       int64               `json:"ttl_seconds"`
	}
	if !g.decodeAgentRequest(ctx, c, &in) {
		return
	}
	if _, err := parseID("run_id", in.Run); err != nil || in.TTL < 1 || in.TTL > 210 {
		g.fail(ctx, c, errs.Invalid("助手委托的运行号或时长不合法"))
		return
	}
	p := in.Principal
	if p.Validate() != nil || p.Role != "merchant" || p.Act != "user" || p.MerchantSessionID == "" {
		g.fail(ctx, c, errs.AgentScopeDenied)
		return
	}
	access, err := g.agentStaff(ctx, p.ID, p.ShopID, p.MerchantSessionID)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	grant := merchantAgentGrant{StaffID: p.ID, ShopID: p.ShopID, Session: p.MerchantSessionID, Run: in.Run}
	currentScopes := agentScopes(access.GetPermissions())
	for _, scope := range []string{"order.read", "aftersale.read", "inventory.read", "product.read", "inventory.write", "product.write"} {
		if p.Has(scope) && slices.Contains(currentScopes, scope) {
			grant.Scopes = append(grant.Scopes, scope)
		}
	}
	raw, err := json.Marshal(grant)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	var nonce [32]byte
	rand.Read(nonce[:])
	token := base64.RawURLEncoding.EncodeToString(nonce[:])
	if err := g.redis.Set(ctx, g.prefix+"agent:merchant-grant:"+token, raw, time.Duration(in.TTL)*time.Second).Err(); err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]string{"token": token})
}

func (g *gateway) agentStaff(ctx context.Context, staff, shop int64, session string) (*merchant.StaffAccess, error) {
	alive, err := g.sessions.Alive(ctx, staff, session)
	if err != nil {
		return nil, err
	}
	if !alive {
		return nil, errs.Unauthenticated
	}
	access, err := g.merchant.GetStaffAccess(ctx, &merchant.StaffShopReq{AccountId: staff, ShopId: shop})
	if err != nil {
		return nil, err
	}
	if !slices.Contains(access.GetPermissions(), "assistant.use") {
		return nil, errs.AgentScopeDenied
	}
	return access, nil
}

func (g *gateway) authorizeAgentTool(ctx context.Context, token string, authority agentcore.Authority, permission, scope string) (identity, error) {
	if len(token) != 43 {
		return identity{}, errs.Unauthenticated
	}
	raw, err := g.redis.Get(ctx, g.prefix+"agent:merchant-grant:"+token).Bytes()
	if errors.Is(err, redis.Nil) {
		return identity{}, errs.Unauthenticated
	}
	if err != nil {
		return identity{}, err
	}
	var grant merchantAgentGrant
	if err := json.Unmarshal(raw, &grant); err != nil {
		return identity{}, err
	}
	p := authority.Principal
	if grant.StaffID != p.ID || grant.ShopID != p.ShopID || grant.Run != authority.RunID || !slices.Contains(grant.Scopes, scope) {
		return identity{}, errs.AgentScopeDenied
	}
	access, err := g.agentStaff(ctx, grant.StaffID, grant.ShopID, grant.Session)
	if err != nil {
		return identity{}, err
	}
	if !slices.Contains(access.GetPermissions(), permission) {
		return identity{}, errs.AgentScopeDenied
	}
	return identity{staff: grant.StaffID, shop: grant.ShopID, sid: grant.Session, access: access}, nil
}
