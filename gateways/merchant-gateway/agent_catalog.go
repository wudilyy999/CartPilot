package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	agentcore "github.com/Zesadv7/voyacart-agent/services/agent"
)

// 助手先查询正式规格 ID 与售价、库存，再生成只读提案。
func (g *gateway) agentCatalogTool(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Authority agentcore.Authority `json:"authority"`
		Args      json.RawMessage     `json:"args"`
	}
	if !g.decodeAgentRequest(ctx, c, &in) {
		return
	}
	name := c.Param("name")
	permission, scope := "products.view", "product.read"
	if name == "get_inventory" {
		permission, scope = "inventory.view", "inventory.read"
	}
	p := in.Authority.Principal
	if p.Validate() != nil || p.Role != "merchant" || p.Act != "agent" || !p.Has(scope) {
		g.fail(ctx, c, errs.AgentScopeDenied)
		return
	}
	who, err := g.authorizeAgentTool(ctx, credential(c), in.Authority, permission, scope)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	var data any
	source := "商品服务"
	switch name {
	case "list_shop_products":
		var args struct {
			Q      *string `json:"q"`
			Status *string `json:"status"`
		}
		if json.Unmarshal(in.Args, &args) != nil {
			g.fail(ctx, c, errs.Invalid("商品查询参数不合法"))
			return
		}
		var rows *product.MerchantProductsResp
		rows, err = g.products.ListMerchantProducts(ctx, &product.MerchantProductsReq{ShopId: who.shop, Q: args.Q, Status: args.Status, Page: new(int32(1)), PageSize: new(int32(20))})
		if err == nil {
			items := make([]map[string]any, 0, len(rows.GetItems()))
			for _, row := range rows.GetItems() {
				ids := make([]string, 0, len(row.GetSkuIds()))
				for _, sku := range row.GetSkuIds() {
					ids = append(ids, id(sku))
				}
				items = append(items, map[string]any{"spu_id": id(row.GetId()), "title": row.GetTitle(), "status": row.GetStatus(), "sku_ids": ids, "min_price_cents": row.GetMinPriceCents(), "max_price_cents": row.GetMaxPriceCents()})
			}
			data = map[string]any{"items": items, "total": rows.GetTotal()}
		}
	case "get_shop_product":
		var args struct {
			SPU string `json:"spu_id"`
		}
		if json.Unmarshal(in.Args, &args) != nil {
			g.fail(ctx, c, errs.Invalid("商品查询参数不合法"))
			return
		}
		spu, parseErr := parseID("spu_id", args.SPU)
		if parseErr != nil {
			g.fail(ctx, c, parseErr)
			return
		}
		var rows *product.MerchantSkusResp
		rows, err = g.products.ListMerchantSkus(ctx, &product.MerchantSkusReq{ShopId: who.shop, SpuIds: []int64{spu}})
		if err == nil {
			if len(rows.GetItems()) == 0 {
				g.fail(ctx, c, errs.NotFound)
				return
			}
			items := make([]map[string]any, 0, len(rows.GetItems()))
			for _, sku := range rows.GetItems() {
				items = append(items, map[string]any{"sku_id": id(sku.GetSkuId()), "title": sku.GetTitle(), "spec_label": sku.GetSpecLabel(), "price_cents": sku.GetPriceCents(), "status": sku.GetStatus()})
			}
			data = map[string]any{"spu_id": args.SPU, "skus": items}
		}
	case "get_inventory":
		var args struct {
			SKU string `json:"sku_id"`
		}
		if json.Unmarshal(in.Args, &args) != nil {
			g.fail(ctx, c, errs.Invalid("库存查询参数不合法"))
			return
		}
		req := &inventory.ShopStockReq{ShopId: who.shop, Page: 1, PageSize: 20}
		if args.SKU != "" {
			sku, parseErr := parseID("sku_id", args.SKU)
			if parseErr != nil {
				g.fail(ctx, c, parseErr)
				return
			}
			req.SkuIds = []int64{sku}
		}
		var rows *inventory.ShopStockResp
		rows, err = g.inventory.ListShopStock(ctx, req)
		if err == nil {
			items := make([]map[string]any, 0, len(rows.GetItems()))
			for _, row := range rows.GetItems() {
				items = append(items, map[string]any{"sku_id": id(row.GetSkuId()), "available": row.GetAvailable(), "reserved": row.GetReserved(), "sold": row.GetSold(), "alert_threshold": row.GetAlertThreshold()})
			}
			data = map[string]any{"items": items, "total": rows.GetTotal()}
		}
		source = "库存服务"
	}
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"data": data, "source": source, "verified_at": time.Now().UTC()})
}
