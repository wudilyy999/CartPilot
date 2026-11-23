package main

import (
	"context"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"
	"net/http"
	"time"
)

func (g *gateway) registerShopFlash(r *route.RouterGroup) {
	r.GET("/flash-sales/skus", g.require("marketing.edit", g.flashCandidates))
	r.GET("/flash-sales/sessions", g.require("marketing.view", g.shopFlashSessions))
	r.GET("/flash-sales/registrations", g.require("marketing.view", g.shopRegistrations))
	r.POST("/flash-sales/sessions/:id/registrations", g.require("marketing.edit", g.idempotent(staffSubject, g.submitFlash)))
}
func shopFlashSession(s *marketing.FlashSession) map[string]any {
	in := s.Input
	title := in.GetCampaignTitle()
	if title == "" {
		title = "秒杀场次 " + id(s.Id)
	}
	return map[string]any{"id": id(s.Id), "title": title, "starts_at": timestamp(in.StartAtMs), "ends_at": timestamp(in.EndAtMs), "register_deadline": timestamp(in.RegisterDeadlineMs)}
}
func registrationView(v *marketing.FlashRegistrationRow) map[string]any {
	label := v.Title
	if v.SpecLabel != "" {
		label += " · " + v.SpecLabel
	}
	return map[string]any{"id": id(v.Id), "session": shopFlashSession(v.Session), "session_id": id(v.Input.SessionId), "sku_label": label, "image": v.Image, "flash_price_cents": v.Input.FlashPriceCents, "quantity": v.Input.Total, "per_user_limit": v.Input.PerUserLimit, "status": v.Status, "reject_reason": v.RejectReason}
}
func (g *gateway) shopFlashSessions(ctx context.Context, c *app.RequestContext) {
	page, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out, err := g.shopCoupons.ListShopFlashSessions(rpc.WithOperationsKey(ctx, g.shopMarketingKey), &marketing.ShopTemplatePage{ShopId: current(c).shop, Limit: size, Offset: (page - 1) * size})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	now := time.Now().UnixMilli()
	items := make([]map[string]any, 0, len(out.Items))
	for _, v := range out.Items {
		row := shopFlashSession(v)
		row["open"] = now < v.Input.RegisterDeadlineMs
		row["registered"] = v.GetRegistered()
		items = append(items, row)
	}
	c.JSON(http.StatusOK, map[string]any{"server_time": timestamp(now), "items": items, "total": out.GetTotal(), "page": page, "page_size": size})
}
func (g *gateway) shopRegistrations(ctx context.Context, c *app.RequestContext) {
	page, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out, err := g.shopCoupons.ListShopFlashRegistrations(rpc.WithOperationsKey(ctx, g.shopMarketingKey), &marketing.ShopTemplatePage{ShopId: current(c).shop, Limit: size, Offset: (page - 1) * size})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]map[string]any, 0, len(out.Items))
	for _, v := range out.Items {
		items = append(items, registrationView(v))
	}
	c.JSON(http.StatusOK, map[string]any{"items": items, "total": out.Total, "page": page, "page_size": size})
}
func (g *gateway) submitFlash(ctx context.Context, c *app.RequestContext) {
	session, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	var in struct {
		SKU   string `json:"sku_id"`
		Price int64  `json:"flash_price_cents"`
		Qty   int32  `json:"quantity"`
		Limit int32  `json:"per_user_limit"`
	}
	in.Limit = 1
	if !g.decode(ctx, c, &in) {
		return
	}
	sku, err := parseID("sku_id", in.SKU)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	v, err := g.shopCoupons.SubmitShopFlash(rpc.WithOperationsKey(ctx, g.shopMarketingKey), &marketing.ShopFlashInput{RequestId: g.domainRequest(c, "flash.register"), Registration: &marketing.FlashRegistration{SessionId: session, ShopId: current(c).shop, SkuId: sku, FlashPriceCents: in.Price, Total: in.Qty, PerUserLimit: in.Limit}})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusCreated, registrationView(v))
}

func (g *gateway) flashCandidates(ctx context.Context, c *app.RequestContext) {
	page, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	shop := current(c).shop
	rows, err := g.products.ListFlashCandidates(rpc.WithMerchantKey(ctx, g.merchantProductKey), &product.FlashCandidateQuery{ShopId: shop, Q: c.Query("q"), Limit: size, Offset: (page - 1) * size})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	ids := make([]int64, 0, len(rows.Items))
	for _, v := range rows.Items {
		ids = append(ids, v.SkuId)
	}
	stock, err := g.stockOf(ctx, shop, ids)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]map[string]any, 0, len(ids))
	for _, v := range rows.Items {
		items = append(items, map[string]any{"sku_id": id(v.SkuId), "title": v.Title, "spec_label": v.SpecLabel, "price_cents": v.PriceCents, "available": stock[v.SkuId]})
	}
	c.JSON(http.StatusOK, map[string]any{"items": items, "total": rows.Total, "page": page, "page_size": size})
}
