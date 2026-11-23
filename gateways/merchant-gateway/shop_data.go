package main

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"golang.org/x/sync/errgroup"

	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/shopmetrics"
)

type shopDataDay struct {
	Date       string   `json:"date"`
	Pay        int64    `json:"pay_cents"`
	Orders     int64    `json:"orders"`
	Visitors   int64    `json:"visitors"`
	Average    int64    `json:"avg_order_cents"`
	RefundRate *float64 `json:"refund_rate"`
}

func shopWindow(shop int64, fromRaw, toRaw string, now time.Time) (*shopstats.Window, time.Time, time.Time, error) {
	today := now.In(shopmetrics.Shanghai)
	if toRaw == "" {
		toRaw = today.Format(time.DateOnly)
	}
	to, e2 := time.ParseInLocation(time.DateOnly, toRaw, shopmetrics.Shanghai)
	if fromRaw == "" {
		fromRaw = to.AddDate(0, 0, -29).Format(time.DateOnly)
	}
	from, e1 := time.ParseInLocation(time.DateOnly, fromRaw, shopmetrics.Shanghai)
	if e1 != nil || e2 != nil || from.UnixMilli() <= 0 || to.Before(from) || to.After(today) || to.Sub(from) >= shopmetrics.MaxDays*24*time.Hour {
		return nil, from, to, errs.Invalid("请选择不晚于今日、最多 92 个自然日的日期区间")
	}
	end := min(to.AddDate(0, 0, 1).UnixMilli(), now.UnixMilli())
	return &shopstats.Window{ShopId: shop, FromMs: from.UnixMilli(), UntilMs: end}, from, to, nil
}

func metricRatio(n, d int64) float64 {
	if d == 0 {
		return 0
	}
	return float64(n) / float64(d)
}

func observedRatio(n, d int64) *float64 {
	if d == 0 {
		return nil
	}
	return new(float64(n) / float64(d))
}

func (g *gateway) shopTrends(ctx context.Context, c *app.RequestContext) {
	w, from, to, err := shopWindow(current(c).shop, c.Query("from"), c.Query("to"), time.Now())
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	var paid *shopstats.PaidDays
	var refunds *shopstats.RefundDays
	var visits *shopstats.Traffic
	work, groupCtx := errgroup.WithContext(ctx)
	work.Go(func() error {
		v, err := g.orders.GetShopPaidDays(rpc.WithMerchantKey(groupCtx, g.statsKey), w)
		paid = v
		return err
	})
	work.Go(func() error {
		v, err := g.aftersale.GetShopRefundDays(rpc.WithMerchantKey(groupCtx, g.statsKey), w)
		refunds = v
		return err
	})
	work.Go(func() error {
		v, err := g.products.GetShopTraffic(rpc.WithMerchantKey(groupCtx, g.statsKey), w)
		visits = v
		return err
	})
	if err := work.Wait(); err != nil {
		g.fail(ctx, c, err)
		return
	}
	days := make([]shopDataDay, 0, int(to.Sub(from)/(24*time.Hour))+1)
	idx := map[string]int{}
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		key := d.Format(time.DateOnly)
		idx[key] = len(days)
		days = append(days, shopDataDay{Date: key})
	}
	var pay, count, uv, returned int64
	for _, v := range paid.Items {
		day := &days[idx[v.Date]]
		day.Pay, day.Orders = v.PayCents, v.Orders
		day.RefundRate = observedRatio(0, day.Pay)
		day.Average = int64(math.Round(metricRatio(day.Pay, day.Orders)))
		pay += day.Pay
		count += day.Orders
	}
	for _, v := range refunds.Items {
		day := &days[idx[v.Date]]
		day.RefundRate = observedRatio(v.Cents, day.Pay)
		returned += v.Cents
	}
	sources := map[string]int64{}
	for _, v := range visits.Items {
		days[idx[v.Date]].Visitors += v.Visitors
		sources[v.Source] += v.Visitors
		uv += v.Visitors
	}
	type sourceCount struct {
		Source   string `json:"source"`
		Visitors int64  `json:"visitors"`
	}
	breakdown := make([]sourceCount, 0, len(sources))
	for name, n := range sources {
		breakdown = append(breakdown, sourceCount{shopmetrics.SourceLabel(name), n})
	}
	slices.SortFunc(breakdown, func(a, b sourceCount) int {
		return cmp.Or(cmp.Compare(b.Visitors, a.Visitors), cmp.Compare(a.Source, b.Source))
	})
	c.JSON(http.StatusOK, map[string]any{"items": days, "sources": breakdown, "summary": map[string]any{"orders": count, "pay_cents": pay, "avg_order_cents": int64(math.Round(metricRatio(pay, count))), "visitors": uv, "conversion": observedRatio(count, uv), "refund_rate": observedRatio(returned, pay)}})
}

func (g *gateway) shopRanking(ctx context.Context, c *app.RequestContext) {
	w, _, _, err := shopWindow(current(c).shop, c.Query("from"), c.Query("to"), time.Now())
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out, err := g.orders.GetShopProductRanking(rpc.WithMerchantKey(ctx, g.statsKey), &shopstats.RankQuery{Window: w, By: c.DefaultQuery("by", "pay_cents")})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]map[string]any, 0, len(out.Items))
	for _, v := range out.Items {
		items = append(items, map[string]any{"product_id": id(v.SpuId), "title": v.Title, "image": v.Image, "pay_cents": v.PayCents, "sales": v.Sales})
	}
	c.JSON(http.StatusOK, map[string]any{"items": items})
}
