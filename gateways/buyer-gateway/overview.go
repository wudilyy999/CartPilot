package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/agent"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

func (a *appState) getProfile(ctx context.Context, c *app.RequestContext) {
	p, err := a.users.GetProfile(ctx, &user.UserRef{UserId: current(c).uid})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, toProfile(p))
}

func (a *appState) overview(ctx context.Context, c *app.RequestContext) {
	uid, principal := current(c).uid, agentPrincipal(c)
	ctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	var out struct {
		Profile profile `json:"profile"`
		Orders  struct {
			Pending  *int64 `json:"pending_payment"`
			Paid     *int64 `json:"paid"`
			Shipped  *int64 `json:"shipped"`
			ToReview *int64 `json:"to_review"`
			Returns  *int64 `json:"aftersale"`
		} `json:"order_counts"`
		Coupons   *int64 `json:"coupon_count"`
		Favorites *int64 `json:"favorite_count"`
		History   *int64 `json:"history_count"`
		Unread    *int64 `json:"unread_messages"`
		Proposals *int64 `json:"pending_proposals"`
	}
	var wg sync.WaitGroup
	var profileErr error
	wg.Go(func() {
		p, err := a.users.GetProfile(ctx, &user.UserRef{UserId: uid})
		if err != nil {
			profileErr = err
			return
		}
		out.Profile = toProfile(p)
	})
	count := func(dst **int64, name string, fn func() (int64, error)) {
		wg.Go(func() {
			n, err := fn()
			if err != nil {
				a.log.WarnContext(ctx, "个人中心部分计数不可用", "feature", name, "err", err)
				return
			}
			*dst = &n
		})
	}
	for status, dst := range map[string]**int64{
		"pending_payment": &out.Orders.Pending, "paid": &out.Orders.Paid, "shipped": &out.Orders.Shipped, "to_review": &out.Orders.ToReview,
	} {
		count(dst, status, func() (int64, error) {
			q := &order.ListOrdersReq{BuyerId: uid, Status: &status, Limit: 50}
			var total int64
			for ctx.Err() == nil {
				page, err := a.orders.ListOrders(ctx, q)
				if err != nil {
					return 0, err
				}
				// order 已把同交易单的待付款店铺单合并成一项。
				total += int64(len(page.Items))
				if !page.HasMore {
					return total, nil
				}
				q.Cursor = page.NextCursor
			}
			return 0, ctx.Err()
		})
	}
	count(&out.Orders.Returns, "aftersale", func() (int64, error) {
		q := &aftersale.ListByBuyerReq{BuyerId: uid, Status: "active"}
		var total int64
		for ctx.Err() == nil {
			page, err := a.aftersales.ListByBuyer(ctx, q)
			if err != nil {
				return 0, err
			}
			total += int64(len(page.Items))
			if !page.HasMore {
				return total, nil
			}
			q.Cursor = page.NextCursor
		}
		return 0, ctx.Err()
	})
	count(&out.Coupons, "coupons", func() (int64, error) {
		res, err := a.promos.ListMine(ctx, &marketing.ListMineReq{UserId: uid, Status: "unused", Limit: 1})
		if err != nil {
			return 0, err
		}
		return int64(res.GetCounts().GetUnused()), nil
	})
	count(&out.Favorites, "favorites", func() (int64, error) { return a.rdb.ZCard(ctx, a.favKey(uid)).Result() })
	count(&out.History, "history", func() (int64, error) { return a.rdb.ZCard(ctx, a.histKey(uid)).Result() })
	count(&out.Unread, "unread_messages", func() (int64, error) {
		res, err := a.notices.UnreadCount(ctx, &notify.CountReq{UserType: "buyer", UserId: uid})
		if err != nil {
			return 0, err
		}
		return int64(res.GetUnread()), nil
	})
	if a.agent != nil {
		count(&out.Proposals, "pending_proposals", func() (int64, error) {
			res, err := a.agent.ListProposals(ctx, &agent.ListReq{Principal: principal, Status: optional("pending")})
			if err != nil {
				return 0, err
			}
			var p struct {
				Total *int64 `json:"total"`
			}
			if err := json.Unmarshal([]byte(res.GetJson()), &p); err != nil {
				return 0, err
			}
			if p.Total == nil {
				return 0, errors.New("agent 未返回提案总数")
			}
			return *p.Total, nil
		})
	}
	wg.Wait()
	if profileErr != nil {
		a.fail(ctx, c, profileErr)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (a *appState) reviewEligibility(ctx context.Context, c *app.RequestContext) {
	itemID, err := agentID(c.Query("order_item_id"))
	if err != nil {
		a.fail(ctx, c, errs.InvalidField("order_item_id", "订单行编号不正确"))
		return
	}
	uid := current(c).uid
	sum, line, err := a.findOrderLine(ctx, uid, itemID)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	reviewed := line.GetReviewed()
	if sum.GetStatus() == "completed" && !reviewed {
		state, err := a.products.GetReviewSubmissionState(rpc.WithBuyerKey(ctx, a.buyerReviewKey), &product.ReviewSubmissionRef{BuyerId: uid, OrderItemId: itemID})
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		reviewed = state.GetSubmitted()
	}
	shops, err := a.shopBriefs(ctx, map[int64]string{sum.ShopId: sum.ShopName})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	shop := shops[sum.ShopId]
	view := toOrderSummary(sum, shop).Lines[0]
	view.Reviewed = reviewed
	res := map[string]any{"line": view, "order_no": sum.OrderNo, "shop": shop, "reviewed": reviewed, "allowed": canReviewOrder(sum) && !reviewed, "submission_available": true}
	if sum.CompletedAtMs != nil {
		deadline := time.UnixMilli(sum.GetCompletedAtMs()).UTC().Add(reviewWindow)
		res["deadline"] = deadline
	}
	c.JSON(http.StatusOK, res)
}
