package main

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

const (
	stockInsightSource = "实时库存 · 近 30 天普通订单确认件数 · 商品当前售价"
	stockInsightLimit  = 10
	stockPageSize      = 500
	stockPageLimit     = 10
	maxExactCents      = 1<<53 - 1
)

type stockInsightFacts struct {
	data map[string]int64
	card *stockInsightCard
	at   time.Time
}

func (g *gateway) lowStockTool(ctx context.Context, c *app.RequestContext) {
	g.stockInsightTool(ctx, c, "inventory.read")
}

func (g *gateway) slowMoversTool(ctx context.Context, c *app.RequestContext) {
	g.stockInsightTool(ctx, c, "product.read")
}

func (g *gateway) stockInsightTool(ctx context.Context, c *app.RequestContext, scope string) {
	shop := current(c).shop
	pending := g.stockInsights.DoChan(id(shop)+":"+scope, func() (any, error) {
		// 同店同类的并发请求共享一次查询，首个浏览器断开不影响其余调用方。
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		f := stockInsightFacts{at: time.Now().UTC().Truncate(time.Millisecond)}
		var err error
		if scope == "inventory.read" {
			f.data, f.card, err = g.restockFacts(work, shop, f.at)
		} else {
			f.data, f.card, err = g.slowMoverFacts(work, shop, f.at)
		}
		return f, err
	})
	select {
	case <-ctx.Done():
		g.fail(ctx, c, ctx.Err())
	case shared := <-pending:
		if shared.Err != nil {
			g.fail(ctx, c, shared.Err)
			return
		}
		f := shared.Val.(stockInsightFacts)
		result := map[string]any{"data": f.data, "source": stockInsightSource, "verified_at": f.at}
		if f.card != nil {
			result["card"] = f.card
		}
		c.JSON(http.StatusOK, result)
	}
}

type stockInsightCard struct {
	Kind       string    `json:"kind"`
	Title      string    `json:"title"`
	Source     string    `json:"source"`
	VerifiedAt time.Time `json:"verified_at"`
	Total      int       `json:"total"`
	Items      any       `json:"items"`
}

// 两个服务都按会话店铺过滤；商品已下架、删除或尚未在库存同步的规格不计入。
func (g *gateway) scanStockInsights(ctx context.Context, shop int64, at time.Time, visit func(*inventory.ShopStockInsightRow, *product.MerchantSku) error) error {
	req := &inventory.ShopStockInsightReq{ShopId: shop, AsOfMs: at.UnixMilli(), Limit: stockPageSize}
	for i := 0; i < stockPageLimit; i++ {
		page, err := g.inventory.ListShopStockInsights(ctx, req)
		if err != nil {
			return err
		}
		ids := make([]int64, 0, len(page.GetItems()))
		for _, row := range page.GetItems() {
			ids = append(ids, row.GetSkuId())
		}
		meta, err := g.skuInfo(ctx, shop, ids)
		if err != nil {
			return err
		}
		for _, row := range page.GetItems() {
			if sku := meta[row.GetSkuId()]; sku != nil && sku.GetStatus() == "on_sale" {
				if err := visit(row, sku); err != nil {
					return err
				}
			}
		}
		if !page.GetHasMore() {
			return nil
		}
		req.AfterSkuId = ids[len(ids)-1]
	}
	return errs.Degraded("merchant_stock_scan_limit")
}

type restockFact struct {
	SKU        string  `json:"sku_id"`
	Product    string  `json:"product_id"`
	Title      string  `json:"title"`
	SpecLabel  string  `json:"spec_label"`
	Image      string  `json:"image"`
	Available  int64   `json:"available"`
	DailySales float64 `json:"daily_sales"`
	Suggested  int64   `json:"suggested"`
	Link       string  `json:"link"`

	skuID        int64
	salesAtPrice int64
}

func (g *gateway) restockFacts(ctx context.Context, shop int64, at time.Time) (map[string]int64, *stockInsightCard, error) {
	var soldOut int64
	var items []restockFact
	err := g.scanStockInsights(ctx, shop, at, func(row *inventory.ShopStockInsightRow, sku *product.MerchantSku) error {
		available, threshold, sold := int64(row.GetAvailable()), int64(row.GetAlertThreshold()), row.GetConfirmedUnits()
		// 先用原始件数判断是否够卖 7 天，展示时再将日均销量四舍五入到一位。
		if available > threshold && available*30 >= sold*7 {
			return nil
		}
		if available == 0 {
			soldOut++
		}
		q := sku.GetCode()
		if strings.TrimSpace(q) == "" {
			q = sku.GetTitle()
		}
		items = append(items, restockFact{
			SKU: id(row.GetSkuId()), Product: id(sku.GetSpuId()), Title: sku.GetTitle(),
			SpecLabel: sku.GetSpecLabel(), Image: sku.GetImage(), Available: available,
			DailySales: math.Round(float64(sold)*10/30) / 10, Suggested: max(sold, threshold*2) - available,
			Link:  "/inventory?q=" + url.QueryEscape(q),
			skuID: row.GetSkuId(), salesAtPrice: sold * sku.GetPriceCents(),
		})
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	data := map[string]int64{"sold_out": soldOut}
	if len(items) == 0 {
		return data, nil, nil
	}
	slices.SortFunc(items, func(a, b restockFact) int {
		if (a.Available == 0) != (b.Available == 0) {
			return cmp.Compare(a.Available, b.Available)
		}
		return cmp.Or(cmp.Compare(b.salesAtPrice, a.salesAtPrice), cmp.Compare(a.skuID, b.skuID))
	})
	return data, &stockInsightCard{
		Kind: "restock", Title: "补货清单", Source: stockInsightSource, VerifiedAt: at,
		Total: len(items), Items: items[:min(stockInsightLimit, len(items))],
	}, nil
}

type slowMoverFact struct {
	Product         string `json:"product_id"`
	Title           string `json:"title"`
	Image           string `json:"image"`
	Sales30d        int64  `json:"sales_30d"`
	Available       int64  `json:"available"`
	CoverDays       *int64 `json:"cover_days"`
	StockValueCents int64  `json:"stock_value_cents"`
	Link            string `json:"link"`

	spuID int64
}

func (g *gateway) slowMoverFacts(ctx context.Context, shop int64, at time.Time) (map[string]int64, *stockInsightCard, error) {
	products := map[int64]*slowMoverFact{}
	err := g.scanStockInsights(ctx, shop, at, func(row *inventory.ShopStockInsightRow, sku *product.MerchantSku) error {
		spu := sku.GetSpuId()
		v := products[spu]
		if v == nil {
			v = &slowMoverFact{spuID: spu, Product: id(spu), Title: sku.GetTitle(), Image: sku.GetImage(), Link: "/products/" + id(spu) + "/edit"}
			products[spu] = v
		}
		available := int64(row.GetAvailable())
		v.Available += available
		v.Sales30d += row.GetConfirmedUnits()
		cents := available * sku.GetPriceCents()
		if cents > maxExactCents-v.StockValueCents {
			return errs.Degraded("merchant_stock_value_range")
		}
		v.StockValueCents += cents
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	var value int64
	var items []*slowMoverFact
	for _, v := range products {
		// 周转用商品全部在售规格汇总；过线用原始比例，无销量时保留 JSON null。
		scaledStock := v.Available * 30
		if v.Available == 0 || scaledStock <= 45*v.Sales30d {
			continue
		}
		if v.Sales30d > 0 {
			days := (scaledStock + v.Sales30d - 1) / v.Sales30d
			v.CoverDays = &days
		}
		if v.StockValueCents > maxExactCents-value {
			return nil, nil, errs.Degraded("merchant_stock_value_range")
		}
		value += v.StockValueCents
		items = append(items, v)
	}
	data := map[string]int64{"stock_value_cents": value}
	if len(items) == 0 {
		return data, nil, nil
	}
	slices.SortFunc(items, func(a, b *slowMoverFact) int {
		return cmp.Or(cmp.Compare(b.StockValueCents, a.StockValueCents), cmp.Compare(a.spuID, b.spuID))
	})
	return data, &stockInsightCard{
		Kind: "slow_movers", Title: "周转慢的商品", Source: stockInsightSource, VerifiedAt: at,
		Total: len(items), Items: items[:min(stockInsightLimit, len(items))],
	}, nil
}
