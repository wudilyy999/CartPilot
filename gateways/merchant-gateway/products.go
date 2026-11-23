package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (g *gateway) registerProducts(r *route.RouterGroup) {
	write := func(h app.HandlerFunc) app.HandlerFunc {
		return g.require("products.edit", g.idempotent(staffSubject, h))
	}
	r.GET("/products", g.require("products.view", g.productList))
	r.GET("/products/skus", g.require("products.view", g.productSkus))
	r.GET("/products/:id", g.require("products.view", g.productEdit))
	r.POST("/products", write(g.saveProduct))
	r.PUT("/products/:id", write(g.saveProduct))
	r.POST("/products/:id/submit", write(g.submitProduct))
	r.POST("/products/batch/on-shelf", write(g.batchShelve))
	r.POST("/products/batch/off-shelf", g.require("products.off_shelf", g.idempotent(staffSubject, g.batchShelve)))
	r.POST("/products/batch/price", write(g.batchPrice))
}

func (g *gateway) productList(ctx context.Context, c *app.RequestContext) {
	page, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	shop := current(c).shop
	q, status := c.Query("q"), c.Query("status")
	rows, err := g.products.ListMerchantProducts(ctx, &product.MerchantProductsReq{ShopId: shop, Page: &page, PageSize: &size, Q: &q, Status: &status})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	var ids []int64
	for _, row := range rows.GetItems() {
		ids = append(ids, row.GetSkuIds()...)
	}
	stock, err := g.stockOf(ctx, shop, ids)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]map[string]any, 0, len(rows.GetItems()))
	for _, row := range rows.GetItems() {
		var available int64
		for _, sku := range row.GetSkuIds() {
			available += int64(stock[sku])
		}
		price := yuan(row.GetMinPriceCents())
		if row.GetMinPriceCents() != row.GetMaxPriceCents() {
			price += " – " + yuan(row.GetMaxPriceCents())
		}
		item := map[string]any{"id": id(row.GetId()), "title": row.GetTitle(), "image": row.GetImage(),
			"category": row.GetCategory(), "price_range": price, "stock": available, "sales": row.GetSales(),
			"status": row.GetStatus(), "updated_at": timestamp(row.GetUpdatedAtMs()), "pending_review": row.GetPendingReview(), "sku_count": len(row.GetSkuIds())}
		if row.IsSetRejectReason() {
			item["reject_reason"] = row.GetRejectReason()
		}
		items = append(items, item)
	}
	c.JSON(http.StatusOK, map[string]any{"items": items, "total": rows.GetTotal(), "counts": rows.GetCounts(), "page": page, "page_size": size})
}

func yuan(cents int64) string { return fmt.Sprintf("¥%d.%02d", cents/100, cents%100) }

func (g *gateway) productSkus(ctx context.Context, c *app.RequestContext) {
	raw := c.Query("ids")
	items := []map[string]any{}
	if raw == "" {
		c.JSON(http.StatusOK, itemList[map[string]any]{items})
		return
	}
	ids, err := parseIDs("ids", strings.Split(raw, ","))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	rows, err := g.products.ListMerchantSkus(ctx, &product.MerchantSkusReq{ShopId: current(c).shop, SpuIds: ids})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	for _, sku := range rows.GetItems() {
		items = append(items, map[string]any{"sku_id": id(sku.GetSkuId()), "product_id": id(sku.GetSpuId()),
			"title": sku.GetTitle(), "spec_label": sku.GetSpecLabel(), "price_cents": sku.GetPriceCents()})
	}
	c.JSON(http.StatusOK, itemList[map[string]any]{items})
}

type skuEdit struct {
	ID      string            `json:"id,omitempty"`
	Spec    map[string]string `json:"spec"`
	Price   int64             `json:"price_cents"`
	Stock   int32             `json:"stock"`
	Code    string            `json:"code"`
	WeightG *int32            `json:"weight_g,omitempty"`
}

type productContent struct {
	Title       string             `json:"title"`
	Brand       *string            `json:"brand"`
	Category    string             `json:"category_id"`
	Subtitle    string             `json:"subtitle"`
	Description string             `json:"description"`
	Images      []string           `json:"images"`
	Attributes  map[string]string  `json:"attributes"`
	Dims        []*product.SpecDim `json:"spec_dims"`
	SKUs        []skuEdit          `json:"skus"`
	Template    string             `json:"shipping_template_id"`
}

func productSKUIds(row *product.ProductEdit) []int64 {
	out := make([]int64, 0, len(row.GetInput().GetSkus()))
	for _, sku := range row.GetInput().GetSkus() {
		out = append(out, sku.GetId())
	}
	return out
}

func toProduct(row *product.ProductEdit, stock map[int64]int32) map[string]any {
	in := row.GetInput()
	skus := make([]skuEdit, 0, len(in.GetSkus()))
	for _, sku := range in.GetSkus() {
		skus = append(skus, skuEdit{ID: id(sku.GetId()), Spec: sku.GetSpec(), Price: sku.GetPriceCents(), Stock: stock[sku.GetId()], Code: sku.GetCode(), WeightG: sku.WeightG})
	}
	out := map[string]any{"id": id(row.GetId()), "version": row.GetVersion(), "status": row.GetStatus(),
		"title": in.GetTitle(), "brand": in.GetBrand(), "category_id": id(in.GetCategoryId()), "subtitle": in.GetSubtitle(),
		"description": in.GetDescription(), "images": in.GetImages(), "attributes": in.GetAttributes(),
		"spec_dims": in.GetSpecDims(), "skus": skus, "shipping_template_id": id(in.GetShippingTemplateId())}
	if row.IsSetRejectReason() {
		out["reject_reason"] = row.GetRejectReason()
	}
	if pending := row.GetPendingReview(); pending != nil {
		out["pending_review"] = map[string]any{"title": pending.GetTitle(), "category_id": id(pending.GetCategoryId()), "submitted_at": timestamp(pending.GetSubmittedAtMs())}
	}
	return out
}

func (g *gateway) productEdit(ctx context.Context, c *app.RequestContext) {
	productID, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	shop := current(c).shop
	row, err := g.products.GetProductEdit(ctx, &product.ShopProductReq{ShopId: shop, Id: productID})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	stock, err := g.stockOf(ctx, shop, productSKUIds(row))
	g.respond(ctx, c, http.StatusOK, toProduct(row, stock), err)
}

type productWrite struct {
	Row     *product.ProductEdit
	Status  int
	Retired []int64
	Changes map[int64]int32
	BizNo   string
	Actor   string
}

func (g *gateway) saveProduct(ctx context.Context, c *app.RequestContext) {
	who := current(c)
	var work productWrite
	if raw := c.GetString("merchant.committed"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &work); err != nil {
			g.fail(ctx, c, err)
			return
		}
	} else {
		var err error
		work, err = g.writeProduct(ctx, c)
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		payload, err := json.Marshal(work)
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		if err := c.Value("merchant.commit").(func([]byte) error)(payload); err != nil {
			g.fail(ctx, c, err)
			return
		}
	}

	skus := work.Row.GetInput().GetSkus()
	initial := make([]*inventory.StockInit, 0, len(skus))
	for _, sku := range skus {
		initial = append(initial, &inventory.StockInit{SkuId: sku.GetId(), Available: sku.GetStock()})
	}
	if _, err := g.inventory.SyncSkus(ctx, &inventory.SyncSkusReq{ShopId: who.shop, Items: initial, RetiredSkuIds: work.Retired}); err != nil {
		g.fail(ctx, c, err)
		return
	}
	for sku, delta := range work.Changes {
		_, err := g.inventory.AdjustStock(ctx, &inventory.AdjustStockReq{ShopId: who.shop, SkuId: sku,
			Delta: delta, Reason: "商品编辑", BizNo: work.BizNo, Operator: work.Actor})
		if err != nil {
			if business, ok := errs.As(err); ok && business.Status < 500 {
				err = business.With("product_saved", true).With("sku_id", id(sku))
			}
			g.fail(ctx, c, err)
			return
		}
	}
	stock, err := g.stockOf(ctx, who.shop, productSKUIds(work.Row))
	g.respond(ctx, c, work.Status, toProduct(work.Row, stock), err)
}

func (g *gateway) writeProduct(ctx context.Context, c *app.RequestContext) (productWrite, error) {
	who := current(c)
	work := productWrite{Status: http.StatusCreated, Changes: map[int64]int32{}, BizNo: g.domainRequest(c, "products.edit"), Actor: who.access.GetStaffName()}
	var in struct {
		productContent
		Version *int64 `json:"version"`
	}
	if err := c.BindJSON(&in); err != nil {
		return work, errs.Invalid("请求体格式不正确")
	}
	if len(in.Images) > 9 {
		return work, errs.InvalidField("images", "商品最多 9 张图片")
	}
	for _, image := range in.Images {
		if err := g.checkImage(ctx, who.shop, image); err != nil {
			return work, err
		}
	}
	category, err := parseID("category_id", in.Category)
	if err != nil {
		return work, err
	}
	template, err := parseID("shipping_template_id", in.Template)
	if err != nil {
		return work, err
	}
	t, err := g.merchant.GetShippingTemplate(ctx, &merchant.ByIdReq{Id: template})
	if err != nil && !errs.Is(err, errs.NotFound) {
		return work, err
	}
	if errs.Is(err, errs.NotFound) || t.GetInput().GetShopId() != who.shop {
		return work, errs.InvalidField("shipping_template_id", "运费模板不存在或已删除")
	}
	productInput := &product.ProductInput{Title: in.Title, CategoryId: category, Subtitle: in.Subtitle,
		Description: in.Description, Images: in.Images, Attributes: in.Attributes, SpecDims: in.Dims, ShippingTemplateId: template}
	req := &product.SaveProductReq{ShopId: who.shop, Input: productInput, Actor: work.Actor}
	if in.Brand != nil {
		productInput.Brand = *in.Brand
	}
	var oldIDs []int64
	var prev *product.ProductEdit
	if !c.IsPost() {
		target, err := parseID("id", c.Param("id"))
		if err != nil {
			return work, err
		}
		if in.Version == nil || *in.Version < 1 {
			return work, errs.InvalidField("version", "请提供商品版本")
		}
		req.Id, req.Version, work.Status = &target, *in.Version, http.StatusOK
		prev, err = g.products.GetProductEdit(ctx, &product.ShopProductReq{ShopId: who.shop, Id: target})
		if err != nil {
			return work, err
		}
		if prev.GetVersion() != req.Version {
			return work, errs.VersionMismatch.With("current_version", prev.GetVersion())
		}
		oldIDs = productSKUIds(prev)
		if in.Brand == nil {
			productInput.Brand = prev.GetInput().GetBrand()
		}
	}
	oldStock, err := g.stockOf(ctx, who.shop, oldIDs)
	if err != nil {
		return work, err
	}
	keep := map[int64]bool{}
	oldWeights := map[int64]int32{}
	if prev != nil && t.GetInput().GetChargeBy() == "weight" {
		for _, sku := range prev.GetInput().GetSkus() {
			oldWeights[sku.GetId()] = sku.GetWeightG()
		}
	}
	for i, s := range in.SKUs {
		sku := &product.SkuInput{Spec: s.Spec, PriceCents: s.Price, Stock: s.Stock, Code: s.Code, WeightG: s.WeightG}
		if s.ID != "" {
			n, err := parseID(fmt.Sprintf("skus.%d.id", i), s.ID)
			if err != nil {
				return work, err
			}
			sku.Id = &n
			keep[n] = true
			if old, exists := oldStock[n]; exists && s.Stock != old {
				work.Changes[n] = s.Stock - old
			} else if !exists && prev != nil {
				// 尚未消费建库存事件时，以商品初始库存为基准。
				for _, old := range prev.GetInput().GetSkus() {
					if old.GetId() == n && s.Stock != old.GetStock() {
						work.Changes[n] = s.Stock - old.GetStock()
					}
				}
			}
		}
		weight := oldWeights[sku.GetId()]
		if s.WeightG != nil {
			weight = *s.WeightG
		}
		if t.GetInput().GetChargeBy() == "weight" && weight <= 0 {
			return work, errs.InvalidField(fmt.Sprintf("skus.%d.weight_g", i), "按重量计费的商品须填写此规格的重量")
		}
		productInput.Skus = append(productInput.Skus, sku)
	}
	for _, n := range oldIDs {
		if !keep[n] {
			work.Retired = append(work.Retired, n)
		}
	}
	work.Row, err = g.products.SaveProduct(ctx, req)
	return work, err
}

func (g *gateway) submitProduct(ctx context.Context, c *app.RequestContext) {
	productID, err := parseID("id", c.Param("id"))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	var in struct {
		Version int64 `json:"version"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	shop := current(c).shop
	prev, err := g.products.GetProductEdit(ctx, &product.ShopProductReq{ShopId: shop, Id: productID})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	stock, err := g.stockOf(ctx, shop, productSKUIds(prev))
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	row, err := g.products.SubmitProduct(ctx, &product.SubmitProductReq{ShopId: shop, Id: productID, Version: in.Version})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, toProduct(row, stock))
}

func (g *gateway) batchShelve(ctx context.Context, c *app.RequestContext) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	if len(in.IDs) == 0 || len(in.IDs) > 200 {
		g.fail(ctx, c, errs.InvalidField("ids", "每次处理 1 至 200 件商品"))
		return
	}
	ids, err := parseIDs("ids", in.IDs)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	shop := current(c).shop
	req := &product.BatchShelveReq{ShopId: shop, SpuIds: ids, OnSale: strings.HasSuffix(c.FullPath(), "/on-shelf")}
	if req.OnSale {
		// 按商品读取全部规格，避免 ListMerchantSkus 的 500 条上限漏算某件商品。
		for _, n := range ids {
			row, err := g.products.GetProductEdit(ctx, &product.ShopProductReq{ShopId: shop, Id: n})
			if errs.Is(err, errs.NotFound) {
				continue // 领域批量接口会返回这一条的 NOT_FOUND。
			}
			if err != nil {
				g.fail(ctx, c, err)
				return
			}
			stock, err := g.stockOf(ctx, shop, productSKUIds(row))
			if err != nil {
				g.fail(ctx, c, err)
				return
			}
			for _, available := range stock {
				if available > 0 {
					req.InStockSpuIds = append(req.InStockSpuIds, n)
					break
				}
			}
		}
	}
	res, err := g.products.BatchShelve(ctx, req)
	g.productBatchResult(ctx, c, res, err)
}

func (g *gateway) batchPrice(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Items []struct {
			SKU   string `json:"sku_id"`
			Price int64  `json:"price_cents"`
		} `json:"items"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	who := current(c)
	req := &product.BatchPriceReq{ShopId: who.shop, Actor: who.access.GetStaffName()}
	for i, s := range in.Items {
		n, err := parseID(fmt.Sprintf("items.%d.sku_id", i), s.SKU)
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		req.Items = append(req.Items, &product.PriceItem{SkuId: n, PriceCents: s.Price})
	}
	res, err := g.products.BatchPrice(ctx, req)
	g.productBatchResult(ctx, c, res, err)
}

func (g *gateway) productBatchResult(ctx context.Context, c *app.RequestContext, rows *product.BatchResults, err error) {
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]map[string]any, 0, len(rows.GetResults()))
	for _, row := range rows.GetResults() {
		item := map[string]any{"id": id(row.GetId()), "ok": row.GetOk()}
		if row.IsSetCode() {
			item["code"] = row.GetCode()
		}
		if row.IsSetMessage() {
			item["message"] = row.GetMessage()
		}
		items = append(items, item)
	}
	c.JSON(http.StatusOK, map[string]any{"results": items})
}
