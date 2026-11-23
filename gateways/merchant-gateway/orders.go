package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/Zesadv7/voyacart-agent/api/gen/logistics"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
)

func (g *gateway) registerOrders(r *route.RouterGroup) {
	r.GET("/orders", g.require("orders.view", g.orderList))
	r.GET("/orders/:no", g.require("orders.view", g.orderDetail))
	r.POST("/orders/:no/receiver-reveal", g.require("orders.reveal", g.revealReceiver))
	r.POST("/orders/:no/shipment", g.require("orders.ship", g.idempotent(staffSubject, g.shipOrder, g.shipOrderInFlight)))
	r.POST("/orders/shipments/batch", g.require("orders.ship", g.idempotent(staffSubject, g.batchShipOrders)))
}

func (g *gateway) revealReceiver(ctx context.Context, c *app.RequestContext) {
	if err := validateIdempotencyKey(string(c.GetHeader("Idempotency-Key"))); err != nil {
		g.fail(ctx, c, err)
		return
	}
	who := current(c)
	// 订单域保存配额和审计回执，网关的 Redis 不缓存完整收货资料。
	out, err := g.orders.RevealShopReceiver(ctx, &order.RevealShopReceiverReq{
		StaffId: who.staff, ShopId: who.shop, OrderNo: c.Param("no"),
		RequestKey: g.domainRequest(c, "orders.reveal"), RequestId: observe.RequestID(ctx),
	})
	g.respond(ctx, c, http.StatusOK, out, err)
}

func (g *gateway) orderList(ctx context.Context, c *app.RequestContext) {
	page, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	req := &order.ShopOrdersReq{ShopId: current(c).shop, Page: page, PageSize: size, Status: c.Query("status"), Query: c.Query("q")}
	for _, field := range []struct {
		key string
		ms  *int64
	}{{"from", &req.FromMs}, {"to", &req.ToMs}} {
		if raw := c.Query(field.key); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				g.fail(ctx, c, errs.InvalidField(field.key, "日期须含时区"))
				return
			}
			*field.ms = t.UnixMilli()
		}
	}
	switch c.Query("overdue") {
	case "":
	case "1":
		req.Overdue = true
	default:
		g.fail(ctx, c, errs.InvalidField("overdue", "无效的临期筛选值"))
		return
	}

	list, err := g.orders.ListShopOrders(ctx, req)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]map[string]any, 0, len(list.GetItems()))
	for _, row := range list.GetItems() {
		sum := row.GetSummary()
		out := merchantOrderHeader(row, list.GetReadAtMs())
		var quantity int64
		for _, line := range sum.GetLines() {
			quantity += int64(line.GetQuantity())
		}
		itemSummary, image := "", ""
		if lines := sum.GetLines(); len(lines) > 0 {
			itemSummary, image = lines[0].GetTitle(), lines[0].GetImage()
			if len(lines) > 1 {
				itemSummary = fmt.Sprintf("%s 等 %d 种商品", itemSummary, len(lines))
			}
		}
		out["buyer_masked"], out["item_summary"], out["image"], out["quantity"], out["pay_cents"] =
			row.GetBuyerMasked(), itemSummary, image, quantity, sum.GetPayCents()
		items = append(items, out)
	}
	c.JSON(http.StatusOK, map[string]any{
		"items": items, "total": list.GetTotal(), "page": page, "page_size": size, "counts": list.GetCounts(),
		"overdue_count": list.GetOverdueCount(), "view_updated_at": timestamp(list.GetReadAtMs()),
		"past_due_count": list.PastDueCount,
	})
}

func merchantOrderHeader(row *order.ShopOrderRow, asOf int64) map[string]any {
	sum := row.GetSummary()
	out := map[string]any{
		"order_no": sum.GetOrderNo(), "status": sum.GetStatus(), "aftersale": sum.GetAftersaleStatus(),
		"created_at": timestamp(sum.GetCreatedAtMs()), "overdue_risk": false,
	}
	if at := row.GetPaidAtMs(); at > 0 {
		out["paid_at"] = timestamp(at)
		if sum.GetStatus() == "paid" {
			deadline := at + (48 * time.Hour).Milliseconds()
			out["ship_deadline"] = timestamp(deadline)
			out["overdue_risk"] = deadline <= asOf+(12*time.Hour).Milliseconds()
		}
	}
	return out
}

func (g *gateway) orderDetail(ctx context.Context, c *app.RequestContext) {
	detail, err := g.orders.GetShopOrder(ctx, &order.ShopOrderRef{ShopId: current(c).shop, OrderNo: c.Param("no")})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out := merchantOrderDetail(detail)
	if carrier := detail.GetShipmentCarrier(); carrier != "" {
		tracking, err := g.logistics.GetTracking(ctx, &logistics.ByWaybillReq{Carrier: carrier, WaybillNo: detail.GetShipmentWaybillNo()})
		if err != nil && !errs.Is(err, errs.NotFound) {
			g.fail(ctx, c, errs.Degraded("order_tracking"))
			return
		}
		if err == nil {
			if tracking.GetShipment().GetOrderNo() != c.Param("no") {
				g.fail(ctx, c, errs.Degraded("order_tracking"))
				return
			}
			events := make([]map[string]string, 0, len(tracking.GetEvents()))
			for _, event := range tracking.GetEvents() {
				events = append(events, map[string]string{"time": timestamp(event.GetEventTimeMs()), "status": event.GetEventCode(),
					"description": event.GetDescription()})
			}
			out["shipment"].(map[string]any)["events"] = events
		}
	}
	c.JSON(http.StatusOK, out)
}

func merchantOrderDetail(detail *order.ShopOrderDetail) map[string]any {
	row := detail.GetRow()
	sum := row.GetSummary()
	out := merchantOrderHeader(row, time.Now().UnixMilli())
	lines := make([]map[string]any, 0, len(sum.GetLines()))
	var refunded int64
	for _, line := range sum.GetLines() {
		refunded += line.GetRefundedCents()
		lines = append(lines, map[string]any{
			"id": id(line.GetId()), "sku_id": id(line.GetSkuId()), "product_id": id(line.GetSpuId()), "title": line.GetTitle(),
			"image": line.GetImage(), "spec_label": line.GetSpecLabel(), "price_cents": line.GetPriceCents(),
			"quantity": line.GetQuantity(), "pay_cents": line.GetPayCents(), "refundable": line.GetRefundedCents() < line.GetPayCents(),
			"reviewed": line.GetReviewed(),
		})
	}
	timeline := make([]map[string]string, 0, len(detail.GetTimeline()))
	for _, event := range detail.GetTimeline() {
		timeline = append(timeline, map[string]string{"status": event.GetStatus(), "time": timestamp(event.GetAtMs())})
	}
	out["trade_no"], out["lines"], out["timeline"] = sum.GetTradeNo(), lines, timeline
	out["remark"], out["close_reason"], out["refunded_cents"] = detail.GetRemark(), detail.GetCloseReason(), refunded
	carriers := make([]string, 0, len(shipmentCarriers))
	for _, carrier := range shipmentCarriers {
		carriers = append(carriers, carrier.label)
		if carrier.code == detail.GetShipmentCarrier() {
			out["shipment"] = map[string]any{"carrier": carrier.label, "waybill_no": detail.GetShipmentWaybillNo(), "events": []any{}}
		}
	}
	out["notes"], out["carriers"] = []any{}, carriers
	receiver := detail.GetReceiverMasked()
	out["receiver"] = map[string]string{"name": receiver.GetReceiver(), "phone_masked": receiver.GetPhoneMasked(), "address_masked": "***"}
	price := detail.GetPrice()
	out["price"] = map[string]int64{
		"items_cents": price.GetItemsCents(), "shop_discount_cents": price.GetShopDiscountCents(),
		"platform_discount_cents": price.GetPlatformDiscountCents(), "shipping_cents": price.GetShippingCents(),
		"payable_cents": price.GetPayableCents(), "commission_cents": detail.GetCommissionCents(),
		"platform_subsidy_cents": detail.GetPlatformSubsidyCents(),
		"settle_cents":           price.GetPayableCents() + detail.GetPlatformSubsidyCents() - detail.GetCommissionCents() - refunded,
	}
	return out
}
