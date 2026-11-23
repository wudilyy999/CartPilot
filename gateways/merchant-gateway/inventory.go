package main

import (
	"context"
	"encoding/hex"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (g *gateway) registerInventory(r *route.RouterGroup) {
	r.GET("/inventory", g.require("inventory.view", g.inventoryList))
	r.GET("/inventory/:id/ledger", g.require("inventory.view", g.inventoryLedger))
	r.POST("/inventory/adjustments", g.require("inventory.adjust", g.idempotent(staffSubject, g.adjustInventory)))
	r.PUT("/inventory/:id/alert-threshold", g.require("inventory.adjust", g.idempotent(staffSubject, g.setInventoryThreshold)))
}

func pageArgs(c *app.RequestContext) (int32, int32, error) {
	page, err := strconv.ParseInt(c.DefaultQuery("page", "1"), 10, 32)
	if err != nil || page < 1 || page > 10000 {
		return 0, 0, errs.InvalidField("page", "页码须为 1 至 10000")
	}
	size, err := strconv.ParseInt(c.DefaultQuery("page_size", "20"), 10, 32)
	if err != nil || size < 1 || size > 100 {
		return 0, 0, errs.InvalidField("page_size", "每页须为 1 至 100 条")
	}
	return int32(page), int32(size), nil
}

type inventoryView struct {
	SKU       string `json:"sku_id"`
	Product   string `json:"product_id"`
	Title     string `json:"title"`
	Image     string `json:"image"`
	Spec      string `json:"spec_label"`
	Available int32  `json:"available"`
	Reserved  int32  `json:"reserved"`
	Sold      int32  `json:"sold"`
	Alert     int32  `json:"alert_threshold"`
}

func toInventory(s *inventory.ShopStockRow, meta *product.MerchantSku) inventoryView {
	return inventoryView{id(s.GetSkuId()), id(meta.GetSpuId()), meta.GetTitle(), meta.GetImage(), meta.GetSpecLabel(), s.GetAvailable(), s.GetReserved(), s.GetSold(), s.GetAlertThreshold()}
}

func (g *gateway) skuInfo(ctx context.Context, shop int64, ids []int64) (map[int64]*product.MerchantSku, error) {
	out := make(map[int64]*product.MerchantSku, len(ids))
	for part := range slices.Chunk(ids, 500) {
		rows, err := g.products.ListMerchantSkus(ctx, &product.MerchantSkusReq{ShopId: shop, SkuIds: part})
		if err != nil {
			return nil, err
		}
		for _, row := range rows.GetItems() {
			out[row.GetSkuId()] = row
		}
	}
	return out, nil
}

func (g *gateway) stockOf(ctx context.Context, shop int64, ids []int64) (map[int64]int32, error) {
	out := make(map[int64]int32, len(ids))
	for part := range slices.Chunk(ids, 500) {
		rows, err := g.inventory.ListShopStock(ctx, &inventory.ShopStockReq{ShopId: shop, SkuIds: part, Page: 1, PageSize: int32(len(part))})
		if err != nil {
			return nil, err
		}
		for _, row := range rows.GetItems() {
			out[row.GetSkuId()] = row.GetAvailable()
		}
	}
	return out, nil
}

func (g *gateway) inventoryList(ctx context.Context, c *app.RequestContext) {
	page, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	shop := current(c).shop
	req := &inventory.ShopStockReq{ShopId: shop, Page: page, PageSize: size, LowOnly: c.Query("low_only") == "1" || c.Query("low_only") == "true"}
	if q := strings.TrimSpace(c.Query("q")); q != "" {
		rows, err := g.products.ListMerchantSkus(ctx, &product.MerchantSkusReq{ShopId: shop, Q: &q})
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		req.SkuIds = make([]int64, 0, len(rows.GetItems()))
		for _, row := range rows.GetItems() {
			req.SkuIds = append(req.SkuIds, row.GetSkuId())
		}
	}
	rows, err := g.inventory.ListShopStock(ctx, req)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	ids := make([]int64, 0, len(rows.GetItems()))
	for _, row := range rows.GetItems() {
		ids = append(ids, row.GetSkuId())
	}
	meta, err := g.skuInfo(ctx, shop, ids)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]inventoryView, 0, len(ids))
	for _, row := range rows.GetItems() {
		// 商品和库存分别读取；规格已删除、库存事件仍在消费时不展示。
		if sku := meta[row.GetSkuId()]; sku != nil && sku.GetStatus() != "deleted" {
			items = append(items, toInventory(row, sku))
		}
	}
	c.JSON(http.StatusOK, map[string]any{"items": items, "total": rows.GetTotal(), "low_count": rows.GetLowCount(), "page": page, "page_size": size})
}

func (g *gateway) domainRequest(c *app.RequestContext, kind string) string {
	return g.domainRequestKey(c, kind, string(c.GetHeader("Idempotency-Key")))
}

func (g *gateway) domainRequestKey(c *app.RequestContext, kind, key string) string {
	// 不把员工、店铺或可能含敏感数据的终端请求号暴露在业务流水里。
	return hex.EncodeToString(g.box.Digest(kind + ":" + staffSubject(c) + ":" + key))
}

func (g *gateway) adjustInventory(ctx context.Context, c *app.RequestContext) {
	var in struct {
		SKU    string `json:"sku_id"`
		Delta  int32  `json:"delta"`
		Reason string `json:"reason"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	sku, err := parseID("sku_id", in.SKU)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	who := current(c)
	meta, err := g.skuInfo(ctx, who.shop, []int64{sku})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	if meta[sku] == nil || meta[sku].GetStatus() == "deleted" {
		g.fail(ctx, c, errs.NotFound)
		return
	}
	row, err := g.inventory.AdjustStock(ctx, &inventory.AdjustStockReq{
		ShopId: who.shop, SkuId: sku, Delta: in.Delta, Reason: in.Reason,
		BizNo: g.domainRequest(c, "inventory.adjust"), Operator: who.access.GetStaffName(),
	})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusCreated, map[string]any{"item": toInventory(row.GetRow(), meta[sku])})
}

func (g *gateway) setInventoryThreshold(ctx context.Context, c *app.RequestContext) {
	sku, err := parseID("sku_id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	var in struct {
		Threshold *int32 `json:"alert_threshold"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	if in.Threshold == nil {
		g.fail(ctx, c, errs.InvalidField("alert_threshold", "请输入库存预警阈值"))
		return
	}
	shop := current(c).shop
	meta, err := g.skuInfo(ctx, shop, []int64{sku})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	if meta[sku] == nil || meta[sku].GetStatus() == "deleted" {
		g.fail(ctx, c, errs.NotFound)
		return
	}
	row, err := g.inventory.SetAlertThreshold(ctx, &inventory.AlertThresholdReq{ShopId: shop, SkuId: sku, Threshold: *in.Threshold})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, toInventory(row, meta[sku]))
}

func (g *gateway) inventoryLedger(ctx context.Context, c *app.RequestContext) {
	sku, err := parseID("sku_id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	req := &inventory.LedgerReq{ShopId: current(c).shop, SkuId: sku, Limit: 20}
	if raw := c.Query("cursor"); raw != "" {
		n, err := parseID("cursor", raw)
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		req.Cursor = &n
	}
	rows, err := g.inventory.ListLedger(ctx, req)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]map[string]any, 0, len(rows.GetItems()))
	for _, row := range rows.GetItems() {
		kind := row.GetBizType()
		switch kind {
		case "reserve", "release", "confirm":
			kind = "order_" + kind
		case "flash_return":
			kind = "flash_allocate"
		}
		item := map[string]any{"id": id(row.GetId()), "time": timestamp(row.GetCreatedAtMs()), "biz_type": kind,
			"biz_no": row.GetBizNo(), "delta_available": row.GetDeltaAvailable(), "delta_reserved": row.GetDeltaReserved(), "operator": row.GetOperator()}
		if row.GetReason() != "" {
			item["reason"] = row.GetReason()
		}
		items = append(items, item)
	}
	out := map[string]any{"items": items, "has_more": rows.GetHasMore()}
	if rows.GetHasMore() {
		out["next_cursor"] = id(rows.GetItems()[len(items)-1].GetId())
	}
	c.JSON(http.StatusOK, out)
}
