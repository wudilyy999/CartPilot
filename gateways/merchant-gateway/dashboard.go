package main

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

type dashboardTodo struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Count  int64  `json:"count"`
	Link   string `json:"link"`
	Urgent bool   `json:"urgent"`
}

func (g *gateway) dashboardTodos(ctx context.Context, c *app.RequestContext) {
	who := current(c)
	perms := who.access.GetPermissions()
	todos := make([]dashboardTodo, 0, 6)
	const pageSize int32 = 1 // 只用服务端汇总；列表 RPC 要求页大小至少为 1。
	if slices.Contains(perms, "orders.view") {
		page, err := g.orders.ListShopOrders(ctx, &order.ShopOrdersReq{
			ShopId: who.shop, Status: "paid", Page: 1, PageSize: pageSize,
		})
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		// 与订单页 overdue=1 一致，临期和已超时的待发货单都计入。
		todos = append(todos,
			dashboardTodo{"to_ship", "待发货", page.GetCounts()["paid"], "/orders?status=paid", false},
			dashboardTodo{"ship_overdue", "发货临期或超时", page.GetOverdueCount(), "/orders?status=paid&overdue=1", true},
		)
	}
	if slices.Contains(perms, "aftersale.view") {
		// Total 只看临期的待处理售后；Counts 仍是全店各状态总数。
		before := time.Now().Add(12*time.Hour).UnixMilli() - 1
		page, err := g.aftersale.ListByShop(ctx, &aftersale.ListByShopReq{
			ShopId: who.shop, Statuses: []string{"requested", "returned"}, Page: 1, PageSize: pageSize, DeadlineBeforeMs: &before,
		})
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		counts := page.GetCounts()
		todos = append(todos, dashboardTodo{"aftersale", "待处理售后", counts["requested"] + counts["returned"], "/aftersale", page.GetTotal() > 0})
	}
	if slices.Contains(perms, "inventory.view") {
		page, err := g.inventory.ListShopStock(ctx, &inventory.ShopStockReq{
			ShopId: who.shop, LowOnly: true, Page: 1, PageSize: pageSize,
		})
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		todos = append(todos, dashboardTodo{"stock_low", "库存预警", int64(page.GetLowCount()), "/inventory?low_only=1", false})
	}
	if slices.Contains(perms, "products.view") {
		page, err := g.products.ListMerchantProducts(ctx, &product.MerchantProductsReq{
			ShopId: who.shop, Status: new("rejected"), Page: new(int32(1)), PageSize: new(pageSize),
		})
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		todos = append(todos, dashboardTodo{"rejected", "审核驳回", int64(page.GetTotal()), "/products?status=rejected", false})
	}
	if slices.Contains(perms, "finance.view") {
		page, err := g.settlement.ListShopWithdrawals(ctx, &settlement.ShopWithdrawalsReq{ShopId: who.shop, Page: 1, PageSize: pageSize})
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		if !page.IsSetPendingReviewCount() {
			g.fail(ctx, c, errs.Degraded("settlement_withdrawal_count"))
			return
		}
		todos = append(todos, dashboardTodo{"withdraw_review", "提现审核中", page.GetPendingReviewCount(), "/finance?tab=withdrawals", false})
	}
	c.JSON(http.StatusOK, struct {
		Todos []dashboardTodo `json:"todos"`
	}{Todos: todos})
}
