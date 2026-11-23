package main

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	agent "github.com/Zesadv7/voyacart-agent/services/agent"
)

func (a *appState) readAgentTool(ctx context.Context, uid int64, name string, raw json.RawMessage) (agent.ToolResult, error) {
	type fields = map[string]any
	out := agent.ToolResult{Source: "Voyacart 平台", VerifiedAt: time.Now().UTC()}
	var in struct {
		SPU       string              `json:"spu_id"`
		SPUs      []string            `json:"spu_ids"`
		Order     string              `json:"order_no"`
		OrderItem string              `json:"order_item_id"`
		ShopIDs   []string            `json:"shop_ids"`
		Status    string              `json:"status"`
		Cursor    string              `json:"cursor"`
		Filter    string              `json:"filter"`
		Q         string              `json:"q"`
		Min       *int64              `json:"price_min_cents"`
		Max       *int64              `json:"price_max_cents"`
		InStock   *bool               `json:"in_stock"`
		Page      *int32              `json:"page"`
		Items     []checkoutItemInput `json:"items"`
		Coupons   []string            `json:"coupon_ids"`
		Templates []string            `json:"template_ids"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return out, errs.Invalid("工具参数不正确")
	}
	var data any
	var card fields
	switch name {
	case "search_products":
		r, err := a.searchProducts(ctx, &product.SearchReq{Q: &in.Q, PriceMinCents: in.Min, PriceMaxCents: in.Max, InStock: in.InStock, Page: in.Page})
		if err != nil {
			return out, err
		}
		items := make([]productCardView, 0, len(r.Items))
		for _, it := range r.Items {
			items = append(items, toCard(it))
		}
		data = fields{"items": items, "total": r.Total, "page": r.Page, "page_size": r.PageSize}
		out.Products, err = json.Marshal(items)
		if err != nil {
			return out, err
		}
	case "get_product", "list_similar_products", "get_reviews":
		id, err := agentID(in.SPU)
		if err != nil {
			return out, err
		}
		if name == "get_reviews" {
			r, err := a.products.ListReviews(ctx, &product.ListReviewsReq{Id: id, Filter: optional(in.Filter)})
			if err != nil {
				return out, err
			}
			items := make([]reviewView, 0, len(r.Items))
			for _, item := range r.Items {
				items = append(items, toReview(item))
			}
			data = fields{"items": items, "average": r.Average, "count": r.Count}
			break
		}
		p, err := a.products.GetProduct(ctx, &product.GetReq{Id: id})
		if err != nil {
			return out, err
		}
		if name == "list_similar_products" {
			items := []fields{}
			pageSize := int32(48)
			for page := int32(1); ; page++ {
				r, err := a.searchProducts(ctx, &product.SearchReq{CategoryId: &p.CategoryId, Page: &page, PageSize: &pageSize})
				if err != nil {
					return out, err
				}
				for _, peer := range r.Items {
					if peer.Id != id {
						items = append(items, fields{"spu_id": idString(peer.Id), "title": peer.Title, "image": peer.Image,
							"category": p.CategoryName, "status": "on_sale", "min_price_cents": peer.PriceCents,
							"rating": peer.Rating, "review_count": peer.ReviewCount, "has_photo": peer.Image != ""})
					}
				}
				if int64(page)*int64(r.PageSize) >= int64(r.Total) {
					break
				}
				if page == 50 {
					return out, errs.Degraded("agent_similar_products")
				}
			}
			data = fields{"items": items}
			break
		}
		if len(p.Skus) == 0 {
			return out, errs.NotFound
		}
		ids := make([]int64, len(p.Skus))
		for i, sku := range p.Skus {
			ids[i] = sku.Id
		}
		stock, err := a.stocks.GetStock(ctx, &inventory.ListSkusReq{SkuIds: ids})
		if err != nil {
			return out, err
		}
		available := make(map[int64]int32, len(stock.Items))
		for _, item := range stock.Items {
			available[item.SkuId] = item.Available
		}
		skus := make([]fields, 0, len(ids))
		price := p.Skus[0].PriceCents
		for _, sku := range p.Skus {
			spec := make([]string, 0, len(p.SpecDims))
			for _, dim := range p.SpecDims {
				if value := sku.Spec[dim.Name]; value != "" {
					spec = append(spec, value)
				}
			}
			price = min(price, sku.PriceCents)
			skus = append(skus, fields{"sku_id": idString(sku.Id), "spec_label": strings.Join(spec, " · "), "available": available[sku.Id]})
		}
		image := ""
		if len(p.Images) > 0 {
			image = p.Images[0]
		}
		data = fields{"spu_id": idString(id), "shop_id": idString(p.Shop.Id), "title": p.Title, "image": image,
			"status": "on_sale", "category": p.CategoryName, "min_price_cents": price, "rating": p.Rating,
			"review_count": p.ReviewCount, "has_photo": image != "", "skus": skus}
	case "compare_products":
		ids := make([]int64, 0, len(in.SPUs))
		for _, raw := range in.SPUs {
			id, err := agentID(raw)
			if err != nil || slices.Contains(ids, id) {
				return out, errs.Invalid("对比商品编号不正确或重复")
			}
			ids = append(ids, id)
		}
		r, err := a.products.CompareProducts(ctx, &product.CompareReq{SpuIds: ids})
		if err != nil {
			return out, err
		}
		items := make([]productCardView, 0, len(r.Products))
		pick := 0
		for i, it := range r.Products {
			items = append(items, toCard(it))
			if it.PriceCents < items[pick].PriceCents {
				pick = i
			}
		}
		data = fields{"products": items, "rows": r.Rows}
		card = fields{"kind": "compare", "title": "同类商品对比", "products": items, "rows": r.Rows,
			"pick": pick, "pick_reason": "本组当前最低价"}
	case "view_cart":
		r, err := a.loadCart(ctx, uid, "", false)
		if err != nil {
			return out, err
		}
		items := []fields{}
		for _, group := range r.Groups {
			for _, it := range group.Lines {
				items = append(items, fields{"sku_id": it.SkuID, "spu_id": it.ProductID, "shop_id": group.Shop.ID,
					"price_cents": it.PriceCents, "quantity": it.Quantity, "selected": it.Selected})
			}
		}
		data = fields{"items": items}
	case "quote_price":
		if len(in.Coupons) > 0 || len(in.Templates) > 0 {
			return out, errs.Degraded("agent_coupon_simulation")
		}
		items, err := checkoutItems(in.Items)
		if err != nil {
			return out, err
		}
		r, err := a.orders.QuotePrice(ctx, &order.QuotePriceReq{BuyerId: uid, Items: items})
		if err != nil {
			return out, err
		}
		data = fields{"price": toPrice(r)}
	case "list_coupons":
		r, err := a.readAgentCoupons(ctx, uid, in.SPU, in.ShopIDs)
		if err != nil {
			return out, err
		}
		data = r
	case "get_order", "get_tracking":
		r, err := a.orders.GetOrder(ctx, &order.OrderRef{BuyerId: uid, OrderNo: in.Order})
		if err != nil {
			return out, err
		}
		s := r.GetSummary()
		if name == "get_order" {
			items := make([]fields, 0, len(s.Lines))
			for _, item := range s.Lines {
				items = append(items, fields{"order_item_id": idString(item.Id), "title": item.Title, "image": item.Image})
			}
			data = fields{"order_no": s.OrderNo, "status": s.Status, "shop_name": s.ShopName, "paid_at": isoPtr(r.PaidAtMs), "items": items}
			break
		}
		ship, err := a.shipment(ctx, s.OrderNo)
		if err != nil {
			return out, err
		}
		if ship == nil || len(ship.Events) == 0 {
			return out, errs.NotFound
		}
		at, err := time.Parse(time.RFC3339, ship.Events[0].Time)
		if err != nil {
			return out, err
		}
		card = fields{"kind": "tracking", "title": "物流轨迹", "order_no": s.OrderNo, "carrier": ship.Carrier, "waybill_no": ship.WaybillNo,
			"status": ship.Events[0].Status, "quiet_hours": max(int64(time.Since(at).Hours()), 0), "events": ship.Events}
		data = card
	case "list_orders":
		r, err := a.orders.ListOrders(ctx, &order.ListOrdersReq{BuyerId: uid, Status: optional(in.Status), Cursor: optional(in.Cursor), Limit: orderPageSize})
		if err != nil {
			return out, err
		}
		items := make([]fields, 0, len(r.Items))
		for _, entry := range r.Items {
			for _, s := range entry.Orders {
				items = append(items, fields{"order_no": s.OrderNo, "trade_no": s.TradeNo, "status": s.Status,
					"shop_name": s.ShopName, "pay_cents": s.PayCents, "created_at": isoTime(s.CreatedAtMs)})
			}
		}
		data = fields{"items": items, "next_cursor": r.NextCursor, "has_more": r.HasMore}
	case "check_aftersale_eligibility":
		id, err := agentID(in.OrderItem)
		if err != nil {
			return out, err
		}
		sum, line, err := a.findOrderLine(ctx, uid, id)
		if err != nil {
			return out, err
		}
		latest, err := a.latestAftersales(ctx, uid, []*order.OrderLine{line})
		if err != nil {
			return out, err
		}
		types, amount, deadline := eligibility(sum, line)
		if last := latest[id]; last != nil && !finishedAftersale[last.Status] {
			types = []string{}
		}
		card = fields{"kind": "aftersale_quote", "title": "售后资格", "order_no": sum.OrderNo,
			"item":       fields{"title": line.Title, "image": line.Image, "spec_label": line.SpecLabel, "quantity": line.Quantity},
			"paid_cents": line.PayCents, "refunded_cents": line.RefundedCents,
			"max_refund_cents": max(amount, 0), "types": types, "deadline": deadline}
		data = card
	case "list_addresses":
		r, err := a.users.ListAddresses(ctx, &user.UserRef{UserId: uid})
		if err != nil {
			return out, err
		}
		items := make([]fields, 0, len(r.Items))
		for _, it := range r.Items {
			items = append(items, fields{"id": idString(it.Id), "region": it.Region, "is_default": it.IsDefault})
		}
		data = fields{"items": items}
	default:
		return out, errs.New(http.StatusServiceUnavailable, "TOOL_UNAVAILABLE", "该平台工具暂未接入")
	}
	var err error
	if card != nil {
		card["source"], card["verified_at"] = out.Source, out.VerifiedAt
		out.Card, err = json.Marshal(card)
		if err != nil {
			return out, err
		}
	}
	out.Data, err = json.Marshal(data)
	return out, err
}

func (a *appState) readAgentCoupons(ctx context.Context, uid int64, spu string, shops []string) (any, error) {
	if spu != "" {
		id, err := agentID(spu)
		if err != nil {
			return nil, err
		}
		r, err := a.products.GetProduct(ctx, &product.GetReq{Id: id})
		if err != nil {
			return nil, err
		}
		shops = append(shops, idString(r.Shop.Id))
	}
	filter := make([]*int64, 0, len(shops)+1)
	if len(shops) == 0 {
		filter = append(filter, nil)
	}
	for _, raw := range shops {
		id, err := agentID(raw)
		if err != nil {
			return nil, err
		}
		filter = append(filter, &id)
	}
	available := []*marketing.AvailableTemplate{}
	seen := map[int64]bool{}
	for _, shop := range filter {
		q := &marketing.ListAvailableReq{UserId: uid, ShopId: shop, Limit: 50}
		for {
			r, err := a.promos.ListAvailable(ctx, q)
			if err != nil {
				return nil, err
			}
			for _, it := range r.Items {
				t := it.Template
				if !seen[t.Id] && it.Mine < t.Input.PerUserLimit && t.Claimed < t.Input.Total {
					available = append(available, it)
					seen[t.Id] = true
				}
			}
			if !r.HasMore {
				break
			}
			q.Offset += q.Limit
		}
	}
	views, err := a.templateViews(ctx, available)
	if err != nil {
		return nil, err
	}
	claimable := make([]map[string]any, 0, len(views))
	for _, v := range views {
		shopID, shopName := "", ""
		if v.ShopID != nil {
			shopID, shopName = *v.ShopID, *v.ShopName
		}
		claimable = append(claimable, map[string]any{"template_id": v.ID, "title": v.Title, "issuer": v.Issuer,
			"shop_id": shopID, "shop_name": shopName, "threshold_cents": v.ThresholdCents})
	}
	q := &marketing.ListMineReq{UserId: uid, Status: "unused", Limit: 50}
	owned := []map[string]any{}
	for {
		r, err := a.promos.ListMine(ctx, q)
		if err != nil {
			return nil, err
		}
		for _, it := range r.Items {
			owned = append(owned, map[string]any{"id": idString(it.Coupon.Id), "template_id": idString(it.Template.Id),
				"title": it.Template.Title, "expires_at": isoTime(it.Coupon.ExpiresAtMs)})
		}
		if !r.HasMore {
			break
		}
		q.Cursor = r.NextCursor
	}
	return map[string]any{"claimable": claimable, "owned": owned}, nil
}
