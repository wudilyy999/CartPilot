package main

import (
	"context"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"
	"net/http"
)

func (g *gateway) registerReviews(r *route.RouterGroup) {
	r.GET("/reviews", g.require("reviews.view", g.shopReviews))
	for _, action := range []string{"reply", "appeal"} {
		r.POST("/reviews/:id/"+action, g.require("reviews."+action, g.idempotent(staffSubject, g.writeReview(action))))
	}
}
func shopReviewRow(v *product.ShopReview) map[string]any {
	row := map[string]any{"id": id(v.Id), "product_title": v.ProductTitle, "image": v.Image, "spec": v.Spec, "author": v.Author, "rating": v.Rating, "content": v.Content, "created_at": timestamp(v.CreatedAtMs)}
	if v.Reply != nil {
		row["reply"] = *v.Reply
	}
	if v.AppealStatus != nil {
		row["appeal_status"] = *v.AppealStatus
	}
	return row
}
func (g *gateway) shopReviews(ctx context.Context, c *app.RequestContext) {
	page, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	req := &product.ShopReviewsReq{ShopId: current(c).shop, Rating: c.Query("rating"), Limit: size, Offset: (page - 1) * size}
	switch c.Query("replied") {
	case "":
	case "0":
		req.Replied = new(false)
	case "1":
		req.Replied = new(true)
	default:
		g.fail(ctx, c, errs.InvalidField("replied", "需要 0 或 1"))
		return
	}
	out, err := g.products.ListShopReviews(rpc.WithMerchantKey(ctx, g.merchantProductKey), req)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]map[string]any, 0, len(out.Items))
	for _, v := range out.Items {
		items = append(items, shopReviewRow(v))
	}
	c.JSON(http.StatusOK, map[string]any{"page": page, "page_size": size, "total": out.Total, "items": items, "counts": out.Counts})
}
func (g *gateway) writeReview(action string) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		review, err := parseID("id", c.Param("id"))
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		var body struct {
			Content string `json:"content"`
			Reason  string `json:"reason"`
		}
		if !g.decode(ctx, c, &body) {
			return
		}
		text := body.Content
		if action == "appeal" {
			text = body.Reason
		}
		out, err := g.products.WriteShopReview(rpc.WithMerchantKey(ctx, g.merchantProductKey), &product.ShopReviewWrite{ShopId: current(c).shop, Id: review, Action: action, Text: text, RequestId: g.domainRequest(c, "review."+action)})
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		c.JSON(http.StatusOK, shopReviewRow(out))
	}
}
