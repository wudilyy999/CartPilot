package main

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/shopmetrics"
)

func (g *gateway) dashboardToday(ctx context.Context, c *app.RequestContext) {
	shop := current(c).shop
	pending := g.dashboardReads.DoChan(id(shop), func() (any, error) {
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2200*time.Millisecond)
		defer cancel()
		return g.orders.GetShopPaidToday(work, &order.ShopPaidTodayReq{ShopId: shop})
	})
	var out *order.ShopPaidToday
	select {
	case <-ctx.Done():
		g.fail(ctx, c, ctx.Err())
		return
	case shared := <-pending:
		if shared.Err != nil {
			g.fail(ctx, c, shared.Err)
			return
		}
		out = shared.Val.(*order.ShopPaidToday)
	}
	trend := out.GetTrend()
	today, yesterday := trend[len(trend)-1], out.GetYesterdaySamePeriod()
	delta := func(value, base int64) any {
		if base == 0 {
			return nil
		}
		return float64(value-base) / float64(base)
	}
	var visitors, conversion, visitorDelta, conversionDelta any
	if slices.Contains(current(c).access.Permissions, "data.view") {
		asOf := time.UnixMilli(out.ReadAtMs).In(shopmetrics.Shanghai)
		midnight := time.Date(asOf.Year(), asOf.Month(), asOf.Day(), 0, 0, 0, 0, shopmetrics.Shanghai)
		var counts [2]int64
		for i := range counts {
			window := &shopstats.Window{ShopId: shop, FromMs: midnight.AddDate(0, 0, -i).UnixMilli(), UntilMs: asOf.AddDate(0, 0, -i).UnixMilli()}
			traffic, err := g.products.GetShopTraffic(rpc.WithMerchantKey(ctx, g.statsKey), window)
			if err != nil {
				g.fail(ctx, c, err)
				return
			}
			for _, v := range traffic.Items {
				counts[i] += v.Visitors
			}
		}
		rate := observedRatio(today.Orders, counts[0])
		previous := observedRatio(yesterday.Orders, counts[1])
		visitors, conversion, visitorDelta = counts[0], rate, delta(counts[0], counts[1])
		if rate != nil && previous != nil && *previous != 0 {
			conversionDelta = (*rate - *previous) / *previous
		}
	}
	c.JSON(http.StatusOK, map[string]any{
		"today": map[string]any{
			"pay_cents": today.GetPayCents(), "orders": today.GetOrders(),
			"visitors": visitors, "conversion": conversion,
			"compare": map[string]any{
				"pay_cents": delta(today.GetPayCents(), yesterday.GetPayCents()),
				"orders":    delta(today.GetOrders(), yesterday.GetOrders()),
				"visitors":  visitorDelta, "conversion": conversionDelta,
			},
		},
		"trend":      trend,
		"updated_at": timestamp(out.GetReadAtMs()),
	})
}
