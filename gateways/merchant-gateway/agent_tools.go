package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	agentcore "github.com/Zesadv7/voyacart-agent/services/agent"
)

func (g *gateway) registerAgentTools(h *server.Hertz, secret string) {
	tools := map[string]app.HandlerFunc{
		"list_shop_products":       g.agentCatalogTool,
		"get_shop_product":         g.agentCatalogTool,
		"get_inventory":            g.agentCatalogTool,
		"list_aftersale_deadlines": g.insightTool("aftersale.view", "aftersale.read", g.aftersaleDeadlineTool),
		"list_shipping_deadlines":  g.insightTool("orders.view", "order.read", g.shippingDeadlineTool),
		"list_low_stock":           g.insightTool("inventory.view", "inventory.read", g.lowStockTool),
		"list_slow_movers":         g.insightTool("products.view", "product.read", g.slowMoversTool),
	}
	h.POST("/internal/agent-delegations", g.internalAgent(secret, g.issueAgentDelegation))
	h.POST("/internal/agent-previews/:kind", g.internalAgent(secret, g.previewAgentChanges))
	h.POST("/internal/agent-executions/:kind", g.internalAgent(g.agentWriteKey, g.executeAgentChanges))
	h.POST("/internal/agent-executions/by-request", g.internalAgent(g.agentWriteKey, g.agentChangeReceipt))
	h.POST("/internal/agent-tools/:name", g.internalAgent(secret, func(ctx context.Context, c *app.RequestContext) {
		read, ok := tools[c.Param("name")]
		if !ok {
			g.fail(ctx, c, errs.Degraded("merchant_agent_tool"))
			return
		}
		read(ctx, c)
	}))
}

func (g *gateway) insightTool(permission, scope string, handler app.HandlerFunc) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var in struct {
			Authority agentcore.Authority        `json:"authority"`
			Args      map[string]json.RawMessage `json:"args"`
		}
		if !g.decodeAgentRequest(ctx, c, &in) {
			return
		}
		principal := in.Authority.Principal
		if principal.Validate() != nil || principal.Role != "merchant" || !principal.Has(scope) {
			g.fail(ctx, c, errs.PermissionDenied)
			return
		}
		if in.Args == nil || len(in.Args) != 0 {
			g.fail(ctx, c, errs.Invalid("主动提醒不接收额外的查询参数"))
			return
		}
		if principal.Act == "user" {
			g.require(permission, func(ctx context.Context, c *app.RequestContext) {
				who := current(c)
				if in.Authority.RunID != "" || who.staff != principal.ID || who.shop != principal.ShopID ||
					!slices.Contains(who.access.GetPermissions(), "assistant.use") {
					g.fail(ctx, c, errs.PermissionDenied)
					return
				}
				handler(ctx, c)
			})(ctx, c)
			return
		}
		who, err := g.authorizeAgentTool(ctx, credential(c), in.Authority, permission, scope)
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		c.Set(identityKey, who)
		handler(ctx, c)
	}
}

func (g *gateway) decodeAgentRequest(ctx context.Context, c *app.RequestContext, out any) bool {
	d := json.NewDecoder(bytes.NewReader(c.Request.Body()))
	d.DisallowUnknownFields()
	var trailing json.RawMessage
	if err := d.Decode(out); err != nil || d.Decode(&trailing) != io.EOF {
		g.fail(ctx, c, errs.Invalid("工具请求体格式不正确"))
		return false
	}
	return true
}

func (g *gateway) aftersaleDeadlineTool(ctx context.Context, c *app.RequestContext) {
	at := time.Now().UTC()
	cutoff := at.Add(12 * time.Hour).UnixMilli()
	page, err := g.aftersale.ListByShop(ctx, &aftersale.ListByShopReq{
		ShopId: current(c).shop, Statuses: []string{"requested", "returned"}, Page: 1, PageSize: 8, DeadlineBeforeMs: &cutoff,
	})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	const source = "售后服务"
	result := map[string]any{"data": map[string]any{}, "source": source, "verified_at": at}
	if len(page.Items) > 0 {
		items := make([]map[string]any, 0, len(page.Items))
		for _, v := range page.Items {
			automatic := ""
			if v.Status == "returned" {
				automatic = "到期自动确认收货"
			} else if v.Type == "refund_only" {
				automatic = "到期自动同意退款"
			}
			item := map[string]any{
				"as_no": v.AsNo, "title": v.Line.Title, "image": v.Line.Image, "type": v.Type, "stage": v.Status,
				"reason": v.Reason, "amount_cents": v.AmountCents, "deadline": timestamp(v.DeadlineAtMs),
				"link": "/aftersale/" + v.AsNo,
			}
			if automatic != "" {
				item["on_expire"] = automatic
			}
			items = append(items, item)
		}
		result["card"] = map[string]any{"kind": "aftersale_deadline", "title": "售后处理时限", "total": page.Total,
			"items": items, "source": source, "verified_at": at}
	}
	c.JSON(http.StatusOK, result)
}
