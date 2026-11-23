package main

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

func (g *gateway) registerShopCoupon(r *route.RouterGroup) {
	r.GET("/coupons/templates", g.require("marketing.view", g.shopCouponList))
	r.GET("/coupons/templates/:id/stats", g.require("marketing.view", g.shopCouponStats))
	r.POST("/coupons/templates", g.require("marketing.edit", g.idempotent(staffSubject, g.createShopCoupon)))
	r.POST("/coupons/templates/:id/stop", g.require("marketing.edit", g.idempotent(staffSubject, g.stopShopCoupon)))
}

func shopCouponRow(v *marketing.ShopTemplateRow, now int64) map[string]any {
	t := v.Template
	in := t.Input
	status := "active"
	switch {
	case t.Status == "ended":
		status = "stopped"
	case now >= in.ValidToMs:
		status = "expired"
	case now < in.ValidFromMs || t.Status == "draft":
		status = "scheduled"
	}
	value := in.Value
	if in.Type == "discount" {
		value /= 10
	}
	title := in.GetCampaignTitle()
	if title == "" {
		title = t.Title
	}
	products := make([]string, 0, len(in.GetProductIds()))
	for _, id := range in.GetProductIds() {
		products = append(products, strconv.FormatInt(id, 10))
	}
	return map[string]any{"id": strconv.FormatInt(t.Id, 10), "title": title, "kind": in.Type, "threshold_cents": in.ThresholdCents,
		"value": value, "total": in.Total, "claimed": t.Claimed, "used": v.Used, "per_user_limit": in.PerUserLimit,
		"valid_from": timestamp(in.ValidFromMs), "valid_to": timestamp(in.ValidToMs), "status": status, "product_ids": products}
}

func (g *gateway) shopCouponList(ctx context.Context, c *app.RequestContext) {
	page, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out, err := g.shopCoupons.ListShopTemplates(rpc.WithOperationsKey(ctx, g.shopMarketingKey), &marketing.ShopTemplatePage{ShopId: current(c).shop, Offset: (page - 1) * size, Limit: size})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	now := time.Now().UnixMilli()
	items := make([]map[string]any, 0, len(out.Items))
	for _, item := range out.Items {
		items = append(items, shopCouponRow(item, now))
	}
	c.JSON(http.StatusOK, map[string]any{"items": items, "total": out.Total, "page": page, "page_size": size})
}

func (g *gateway) createShopCoupon(ctx context.Context, c *app.RequestContext) {
	var body struct {
		Title        string    `json:"title"`
		Kind         string    `json:"kind"`
		Threshold    int64     `json:"threshold_cents"`
		Value        int64     `json:"value"`
		Total        int64     `json:"total"`
		PerUserLimit int32     `json:"per_user_limit"`
		From         time.Time `json:"valid_from"`
		To           time.Time `json:"valid_to"`
		Products     []string  `json:"product_ids"`
	}
	if !g.decode(ctx, c, &body) {
		return
	}
	products, err := parseIDs("product_ids", body.Products)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	// 页面以 0.1 折为单位发送整数，营销域以千分比计算实付。
	if body.Kind == "discount" {
		if body.Value < 1 || body.Value >= 100 {
			g.fail(ctx, c, errs.InvalidField("value", "折扣须大于 0 且小于 10 折"))
			return
		}
		body.Value *= 10
	}

	out, err := g.shopCoupons.CreateShopTemplate(rpc.WithOperationsKey(ctx, g.shopMarketingKey), &marketing.TemplateInput{
		Issuer: "shop", ShopId: current(c).shop, Type: body.Kind, ThresholdCents: body.Threshold, Value: body.Value,
		Total: body.Total, PerUserLimit: body.PerUserLimit, ValidFromMs: body.From.UnixMilli(), ValidToMs: body.To.UnixMilli(),
		ProductIds: products, CampaignTitle: new(strings.TrimSpace(body.Title)), OperationId: new(g.domainRequest(c, "coupon.create")[:32]),
	})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusCreated, shopCouponRow(out, time.Now().UnixMilli()))
}

func (g *gateway) stopShopCoupon(ctx context.Context, c *app.RequestContext) {
	id, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out, err := g.shopCoupons.StopShopTemplate(rpc.WithOperationsKey(ctx, g.shopMarketingKey), &marketing.ShopTemplateRef{ShopId: current(c).shop, Id: id})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, shopCouponRow(out, time.Now().UnixMilli()))
}

func (g *gateway) shopCouponStats(ctx context.Context, c *app.RequestContext) {
	id, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out, err := g.shopCoupons.GetShopTemplateStats(rpc.WithOperationsKey(ctx, g.shopMarketingKey), &marketing.ShopTemplateRef{ShopId: current(c).shop, Id: id})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	rate := 0.0
	if out.Claimed > 0 {
		rate = float64(out.Used) / float64(out.Claimed)
	}
	products := make([]string, 0, len(out.GetProductIds()))
	for _, id := range out.GetProductIds() {
		products = append(products, strconv.FormatInt(id, 10))
	}
	c.JSON(http.StatusOK, map[string]any{"claimed": out.Claimed, "used": out.Used, "use_rate": rate, "daily": out.Daily, "product_ids": products})
}
