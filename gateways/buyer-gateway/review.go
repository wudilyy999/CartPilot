package main

import (
	"context"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

func (a *appState) submitReview(ctx context.Context, c *app.RequestContext) {
	key := string(c.GetHeader("Idempotency-Key"))
	if key == "" {
		a.fail(ctx, c, errs.MissingIdempotency)
		return
	}
	var input struct {
		OrderItemID string `json:"order_item_id"`
		Rating      int32  `json:"rating"`
		Content     string `json:"content"`
		Anonymous   bool   `json:"anonymous"`
	}
	if !decode(c, &input) {
		a.fail(ctx, c, errs.Invalid("请检查评价信息"))
		return
	}
	itemID, err := agentID(input.OrderItemID)
	if err != nil {
		a.fail(ctx, c, errs.InvalidField("order_item_id", "订单行编号不正确"))
		return
	}
	result, err := a.products.SubmitReview(rpc.WithBuyerKey(ctx, a.buyerReviewKey), &product.ReviewSubmissionReq{
		BuyerId: current(c).uid, OrderItemId: itemID, Rating: input.Rating,
		Content: input.Content, Anonymous: input.Anonymous, IdempotencyKey: key,
	})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusCreated, map[string]any{"id": idString(result.Id), "status": result.Status})
}
