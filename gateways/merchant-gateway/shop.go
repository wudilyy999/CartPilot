package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (g *gateway) registerShop(r *route.RouterGroup) {
	write := func(h app.HandlerFunc) app.HandlerFunc {
		return g.require("shop.manage", g.idempotent(staffSubject, h))
	}
	r.GET("/shop/profile", g.require("shop.manage", g.shopProfile))
	r.PUT("/shop/profile", write(g.shopProfile))
	r.GET("/shop/return-addresses", g.require("shop.manage|aftersale.decide", g.listAddresses))
	r.POST("/shop/return-addresses", write(g.saveAddress))
	r.PUT("/shop/return-addresses/:id", write(g.saveAddress))
	r.DELETE("/shop/return-addresses/:id", write(g.deleteAddress))
	r.GET("/shop/shipping-templates", g.require("products.view", g.listTemplates))
	r.POST("/shop/shipping-templates", write(g.saveTemplate))
	r.PUT("/shop/shipping-templates/:id", write(g.saveTemplate))
	r.DELETE("/shop/shipping-templates/:id", write(g.deleteTemplate))
	r.GET("/shop/staff", g.require("shop.manage", g.listStaff))
	r.POST("/shop/staff", write(g.inviteStaff))
	r.PUT("/shop/staff/:id", write(g.updateStaff))
	r.DELETE("/shop/staff/:id", write(g.removeStaff))
}

func (g *gateway) shopProfile(ctx context.Context, c *app.RequestContext) {
	shopID := current(c).shop
	metrics, err := g.catalog.GetShop(ctx, &product.GetReq{Id: shopID})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	var row *merchant.ShopProfile
	if c.IsGet() {
		row, err = g.merchant.GetShopProfile(ctx, &merchant.ByIdReq{Id: shopID})
	} else {
		var in struct {
			Name  string  `json:"name"`
			Intro string  `json:"intro"`
			Logo  *string `json:"logo"`
		}
		if !g.decode(ctx, c, &in) {
			return
		}
		if in.Logo != nil {
			if err := g.checkImage(ctx, shopID, *in.Logo); err != nil {
				g.fail(ctx, c, err)
				return
			}
		}
		row, err = g.merchant.UpdateShopProfile(ctx, &merchant.UpdateShopProfileReq{ShopId: shopID, Name: in.Name, Intro: in.Intro, LogoKey: in.Logo})
	}
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out := map[string]any{
		"id": id(row.GetId()), "name": row.GetName(), "wordmark": row.GetWordmark(), "intro": row.GetIntro(),
		"opened_at": timestamp(row.GetOpenedAtMs()),
		"rating":    metrics.GetRating(), "followers": metrics.GetFollowers(),
	}
	if row.IsSetLogoKey() {
		out["logo"] = row.GetLogoKey()
	}
	if row.IsSetPendingName() {
		out["pending_name"] = row.GetPendingName()
	}
	c.JSON(http.StatusOK, out)
}

type addressView struct {
	ID       string `json:"id,omitempty"`
	Receiver string `json:"receiver"`
	Phone    string `json:"phone"`
	Region   string `json:"region"`
	Detail   string `json:"detail"`
	Default  bool   `json:"is_default"`
}

func toAddress(a *merchant.ReturnAddress) addressView {
	return addressView{id(a.GetId()), a.GetReceiver(), a.GetPhone(), a.GetRegion(), a.GetDetail(), a.GetIsDefault()}
}

func (g *gateway) listAddresses(ctx context.Context, c *app.RequestContext) {
	rows, err := g.merchant.ListReturnAddresses(ctx, &merchant.ByIdReq{Id: current(c).shop})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out := make([]addressView, 0, len(rows.GetItems()))
	for _, a := range rows.GetItems() {
		out = append(out, toAddress(a))
	}
	c.JSON(http.StatusOK, itemList[addressView]{out})
}

func (g *gateway) saveAddress(ctx context.Context, c *app.RequestContext) {
	var in addressView
	if !g.decode(ctx, c, &in) {
		return
	}
	req := &merchant.SaveReturnAddressReq{
		ShopId: current(c).shop, Receiver: in.Receiver, Phone: in.Phone, Region: in.Region,
		Detail: in.Detail, IsDefault: in.Default,
	}
	status := http.StatusCreated
	if !c.IsPost() {
		target, err := parseID("id", c.Param("id"))
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		req.Id, status = &target, http.StatusOK
	}
	row, err := g.merchant.SaveReturnAddress(ctx, req)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(status, toAddress(row))
}

func (g *gateway) deleteAddress(ctx context.Context, c *app.RequestContext) {
	target, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	_, err = g.merchant.DeleteReturnAddress(ctx, &merchant.ShopItemReq{Id: target, ShopId: current(c).shop})
	g.respond(ctx, c, http.StatusNoContent, nil, err)
}

type shippingRules struct {
	FirstUnit  float64 `json:"first_unit"`
	FirstCents int64   `json:"first_cents"`
	ExtraUnit  float64 `json:"extra_unit"`
	ExtraCents int64   `json:"extra_cents"`
}

type shippingView struct {
	shippingRules
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	ChargeBy           string   `json:"charge_by"`
	FreeThresholdCents *int64   `json:"free_threshold_cents,omitempty"`
	ExcludedRegions    []string `json:"excluded_regions"`
	UsedBy             int32    `json:"used_by"`
}

func toTemplate(row *merchant.ShippingTemplate, used int32) (shippingView, error) {
	in := row.GetInput()
	out := shippingView{ID: id(row.GetId()), Name: in.GetName(), ChargeBy: in.GetChargeBy(), UsedBy: used, ExcludedRegions: []string{}}
	if out.ChargeBy == "quantity" {
		out.ChargeBy = "count"
	}
	if threshold := in.GetFreeThresholdCents(); threshold > 0 {
		out.FreeThresholdCents = &threshold
	}
	if err := json.Unmarshal([]byte(in.GetRules()), &out.shippingRules); err != nil {
		return out, err
	}
	if err := json.Unmarshal([]byte(in.GetExcludedRegions()), &out.ExcludedRegions); err != nil {
		return out, err
	}
	return out, nil
}

func (g *gateway) listTemplates(ctx context.Context, c *app.RequestContext) {
	shop := current(c).shop
	rows, err := g.merchant.ListShippingTemplates(ctx, &merchant.ByIdReq{Id: shop})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	ids := make([]int64, 0, len(rows.GetItems()))
	for _, row := range rows.GetItems() {
		ids = append(ids, row.GetId())
	}
	usage, err := g.products.CountTemplateUsage(ctx, &product.TemplateUsageReq{ShopId: shop, TemplateIds: ids})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out := make([]shippingView, 0, len(ids))
	for _, row := range rows.GetItems() {
		item, err := toTemplate(row, usage.GetUsedBy()[row.GetId()])
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		out = append(out, item)
	}
	c.JSON(http.StatusOK, itemList[shippingView]{out})
}

func (g *gateway) saveTemplate(ctx context.Context, c *app.RequestContext) {
	shop := current(c).shop
	var in shippingView
	if !g.decode(ctx, c, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n < 1 || n > 30 {
		g.fail(ctx, c, errs.InvalidField("name", "请输入 1 至 30 字的模板名称"))
		return
	}
	if in.ChargeBy == "count" {
		in.ChargeBy = "quantity"
	} else if in.ChargeBy != "weight" {
		g.fail(ctx, c, errs.InvalidField("charge_by", "请选择计费方式"))
		return
	}
	if in.FirstUnit <= 0 || in.ExtraUnit <= 0 || in.FirstCents < 0 || in.ExtraCents < 0 {
		g.fail(ctx, c, errs.Invalid("首续单位必须大于零，运费不能为负"))
		return
	}
	var threshold int64
	if in.FreeThresholdCents != nil {
		threshold = *in.FreeThresholdCents
	}
	rules, err := json.Marshal(in.shippingRules)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	regions, err := json.Marshal(append([]string{}, in.ExcludedRegions...))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	req := &merchant.SaveShippingTemplateReq{Input: &merchant.ShippingTemplateInput{
		ShopId: shop, Name: &in.Name, ChargeBy: in.ChargeBy, Rules: string(rules),
		ExcludedRegions: string(regions), FreeThresholdCents: threshold,
	}}
	status := http.StatusCreated
	var used int32
	if !c.IsPost() {
		target, err := parseID("id", c.Param("id"))
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		// 先查展示用计数。不能因为写入后的展示查询失败而重复新增或修改。
		counts, err := g.products.CountTemplateUsage(ctx, &product.TemplateUsageReq{ShopId: shop, TemplateIds: []int64{target}})
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		used = counts.GetUsedBy()[target]
		req.Id, status = &target, http.StatusOK
	}
	row, err := g.merchant.SaveShippingTemplate(ctx, req)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out, err := toTemplate(row, used)
	g.respond(ctx, c, status, out, err)
}

func (g *gateway) deleteTemplate(ctx context.Context, c *app.RequestContext) {
	target, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	shop := current(c).shop
	row, err := g.merchant.GetShippingTemplate(ctx, &merchant.ByIdReq{Id: target})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	// product 首次退役会登记模板归属，调用前必须确认 merchant 中的真实归属。
	if row.GetInput().GetShopId() != shop {
		g.fail(ctx, c, errs.NotFound)
		return
	}
	if _, err := g.products.RetireShippingTemplate(ctx, &product.TemplateReq{Id: target, ShopId: shop}); err != nil {
		g.fail(ctx, c, err)
		return
	}
	_, err = g.merchant.DeleteShippingTemplate(ctx, &merchant.ShopItemReq{Id: target, ShopId: shop})
	g.respond(ctx, c, http.StatusNoContent, nil, err)
}

type staffView struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	PhoneMasked    string `json:"phone_masked"`
	Role           string `json:"role"`
	JoinedAt       string `json:"joined_at"`
	LastLoginAt    string `json:"last_login_at,omitempty"`
	ActivationCode string `json:"activation_code,omitempty"`
}

func toStaff(row *merchant.ShopStaff) staffView {
	return staffView{id(row.GetAccountId()), row.GetName(), row.GetPhoneMasked(), row.GetRole(), optionalTimestamp(row.GetJoinedAtMs()), optionalTimestamp(row.GetLastLoginAtMs()), ""}
}

func (g *gateway) listStaff(ctx context.Context, c *app.RequestContext) {
	rows, err := g.merchant.ListShopStaff(ctx, &merchant.ListShopStaffReq{ShopId: current(c).shop})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]staffView, 0, len(rows.GetItems()))
	for _, row := range rows.GetItems() {
		items = append(items, toStaff(row))
	}
	c.JSON(http.StatusOK, itemList[staffView]{items})
}

func (g *gateway) inviteStaff(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Phone string `json:"phone"`
		Name  string `json:"name"`
		Role  string `json:"role"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	who := current(c)
	row, err := g.merchant.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: who.shop, OperatorAccountId: who.staff, Phone: in.Phone, Name: in.Name, Role: in.Role})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out := toStaff(row)
	out.ActivationCode = row.GetActivationCode()
	c.JSON(http.StatusCreated, out)
}

func (g *gateway) updateStaff(ctx context.Context, c *app.RequestContext) {
	target, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	var in struct {
		Role string `json:"role"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	who := current(c)
	row, err := g.merchant.SetStaffRole(ctx, &merchant.SetStaffRoleReq{ShopId: who.shop, OperatorAccountId: who.staff, AccountId: target, Role: in.Role})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, toStaff(row))
}

func (g *gateway) removeStaff(ctx context.Context, c *app.RequestContext) {
	target, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	who := current(c)
	_, err = g.merchant.RemoveStaff(ctx, &merchant.RemoveStaffReq{ShopId: who.shop, OperatorAccountId: who.staff, AccountId: target})
	g.respond(ctx, c, http.StatusNoContent, nil, err)
}
