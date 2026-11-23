package main

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	api "github.com/Zesadv7/voyacart-agent/api/gen/agent"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idempotency"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	core "github.com/Zesadv7/voyacart-agent/services/agent"
	"github.com/cloudwego/hertz/pkg/app"
)

func (g *gateway) productDraft(ctx context.Context, c *app.RequestContext) {
	p := agentPrincipal(c)
	if !slices.Contains(p.Scopes, "assistant.use") {
		g.fail(ctx, c, errs.PermissionDenied)
		return
	}
	if g.agentWriteKey == "" {
		g.fail(ctx, c, errs.Degraded("agent"))
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ctx = rpc.WithMerchantKey(ctx, g.agentWriteKey)
	if string(c.Method()) == "GET" {
		out, err := g.agent.GetProductDraft(ctx, &api.ProductDraftRef{Principal: p, TaskId: c.Param("id")})
		g.agentResponse(ctx, c, 200, out, err)
		return
	}
	key := string(c.GetHeader("Idempotency-Key"))
	if err := validateIdempotencyKey(key); err != nil {
		g.fail(ctx, c, err)
		return
	}
	var body struct {
		SpuID       string            `json:"spu_id"`
		CategoryID  *string           `json:"category_id"`
		Title       *string           `json:"title"`
		Subtitle    *string           `json:"subtitle"`
		Description *string           `json:"description"`
		Attributes  map[string]string `json:"attributes"`
	}
	raw, err := c.Body()
	if err != nil || len(raw) > 32*1024 || json.Unmarshal(raw, &body) != nil {
		g.fail(ctx, c, errs.Invalid("草稿请求格式或大小无效"))
		return
	}
	in := core.ProductDraftInput{SpuID: body.SpuID, RequestFingerprint: idempotency.Fingerprint("POST", "/agent/product-drafts", raw)}
	if body.SpuID != "" {
		spu, err := parseID("spu_id", body.SpuID)
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		base, err := g.products.GetProductEdit(ctx, &product.ShopProductReq{ShopId: p.ShopId, Id: spu})
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		product := base.Input
		in.CategoryID, in.Title, in.Subtitle, in.Description, in.Attributes = id(product.CategoryId), product.Title, product.Subtitle, product.Description, product.Attributes
	}
	if body.CategoryID != nil {
		in.CategoryID = *body.CategoryID
	}
	if body.Title != nil {
		in.Title = *body.Title
	}
	if body.Subtitle != nil {
		in.Subtitle = *body.Subtitle
	}
	if body.Description != nil {
		in.Description = *body.Description
	}
	if body.Attributes != nil {
		in.Attributes = body.Attributes
	}
	cat, err := parseID("category_id", in.CategoryID)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	categories, err := g.catalog.GetCategories(ctx, &product.Empty{})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	idx := slices.IndexFunc(categories.Items, func(v *product.Category) bool { return v.Id == cat })
	if idx < 0 {
		g.fail(ctx, c, errs.InvalidField("category_id", "类目不存在"))
		return
	}
	in.Category, in.Template = categories.Items[idx].Name, categories.Items[idx].Attributes
	payload, err := json.Marshal(in)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out, err := g.agent.StartProductDraft(ctx, &api.ProductDraftReq{Principal: p, IdempotencyKey: key, InputJson: string(payload)})
	g.agentResponse(ctx, c, http.StatusAccepted, out, err)
}
