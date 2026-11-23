package main

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (g *gateway) registerAftersale(r *route.RouterGroup) {
	r.GET("/aftersales", g.require("aftersale.view", g.aftersaleList))
	r.GET("/aftersales/:no", g.require("aftersale.view", g.aftersaleDetail))
	for _, action := range []string{"approve", "reject", "confirm-return"} {
		r.POST("/aftersales/:no/"+action, g.require("aftersale.decide", g.idempotent(staffSubject, g.aftersaleDecide)))
	}
}

var aftersaleGroups = map[string][]string{
	"pending": {"requested"}, "returning": {"approved", "returning"}, "to_confirm": {"returned"},
	"escalated": {"escalated"}, "done": {"refunding", "refunded", "rejected", "ruled", "closed", "cancelled"},
}

func saleRow(row *aftersale.Aftersale) map[string]any {
	out := map[string]any{
		"as_no": row.GetAsNo(), "order_no": row.GetOrderNo(), "type": row.GetType(), "status": row.GetStatus(),
		"item_title": row.GetLine().GetTitle(), "image": row.GetLine().GetImage(), "amount_cents": row.GetAmountCents(),
		"reason": row.GetReason(), "created_at": timestamp(row.GetCreatedAtMs()),
	}
	if v := row.GetShippingRefundCents(); v > 0 {
		out["shipping_refund_cents"] = v
	}
	if at := row.GetDeadlineAtMs(); at > 0 {
		out["deadline_at"] = timestamp(at)
	}
	return out
}

func (g *gateway) aftersaleList(ctx context.Context, c *app.RequestContext) {
	page, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	status := c.Query("status")
	statuses := []string{}
	if status != "" {
		var ok bool
		statuses, ok = aftersaleGroups[status]
		if !ok {
			g.fail(ctx, c, errs.InvalidField("status", "无效的售后状态组"))
			return
		}
	}
	rows, err := g.aftersale.ListByShop(ctx, &aftersale.ListByShopReq{ShopId: current(c).shop, Statuses: statuses, Page: page, PageSize: size})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	counts := map[string]int64{}
	for group, states := range aftersaleGroups {
		counts[group] = 0
		for _, state := range states {
			counts[group] += rows.GetCounts()[state]
		}
	}
	items := make([]map[string]any, 0, len(rows.GetItems()))
	for _, row := range rows.GetItems() {
		items = append(items, saleRow(row))
	}
	c.JSON(http.StatusOK, map[string]any{"items": items, "counts": counts, "total": rows.GetTotal(), "page": page, "page_size": size})
}

func (g *gateway) aftersaleOrderStatus(ctx context.Context, row *aftersale.Aftersale, shop int64) (string, error) {
	// 买家 ID 仅来自已通过店铺归属检查的售后单，不接受浏览器传入，也不输出买家标识。
	ord, err := g.orders.GetOrder(ctx, &order.OrderRef{OrderNo: row.GetOrderNo(), BuyerId: row.GetBuyerId()})
	if errs.Is(err, errs.NotFound) {
		return "", nil // 买家侧删除订单时，商家仍可处理其售后。
	}
	if err != nil {
		return "", err
	}
	if ord.GetSummary().GetShopId() != shop {
		return "", errs.NotFound
	}
	return ord.GetSummary().GetStatus(), nil
}

func saleDetail(row *aftersale.Aftersale, orderStatus string) map[string]any {
	out := saleRow(row)
	out["quantity"] = row.GetQuantity()
	if orderStatus != "" {
		out["order_status"] = orderStatus
	}
	line := row.GetLine()
	out["line"] = map[string]any{"title": line.GetTitle(), "image": line.GetImage(), "spec_label": line.GetSpecLabel(),
		"price_cents": line.GetPriceCents(), "quantity": line.GetQuantity(), "pay_cents": line.GetPayCents()}
	if desc := row.GetDescription(); desc != "" {
		out["description"] = desc
	}
	if addr := row.GetReturnAddress(); addr != "" {
		out["return_address"] = addr
	}
	if no := row.GetReturnWaybillNo(); no != "" {
		out["return_waybill"] = strings.TrimSpace(row.GetReturnCarrier() + " " + no)
	}
	actions := []string{}
	switch row.GetStatus() {
	case "requested":
		action := "approve_refund"
		if row.GetType() == "return_refund" {
			action = "approve_return"
		}
		actions = append(actions, action, "reject")
	case "returned":
		actions = append(actions, "confirm_return")
	}
	out["actions"] = actions
	logs := make([]map[string]any, 0, len(row.GetLogs()))
	for _, entry := range row.GetLogs() {
		log := map[string]any{"time": timestamp(entry.GetAtMs()), "actor": entry.GetActor(), "action": entry.GetAction()}
		if entry.GetNote() != "" {
			log["note"] = entry.GetNote()
		}
		logs = append(logs, log)
	}
	out["logs"] = logs
	return out
}

func (g *gateway) aftersaleDetail(ctx context.Context, c *app.RequestContext) {
	req := &aftersale.ShopReq{AsNo: c.Param("no"), ShopId: current(c).shop}
	row, err := g.aftersale.GetForShop(ctx, req)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	status, err := g.aftersaleOrderStatus(ctx, row, req.ShopId)
	g.respond(ctx, c, http.StatusOK, saleDetail(row, status), err)
}

func (g *gateway) aftersaleDecide(ctx context.Context, c *app.RequestContext) {
	req := &aftersale.ShopReq{AsNo: c.Param("no"), ShopId: current(c).shop}
	row, err := g.aftersale.GetForShop(ctx, req)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	status, err := g.aftersaleOrderStatus(ctx, row, req.ShopId)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	switch action := c.FullPath()[strings.LastIndex(c.FullPath(), "/")+1:]; action {
	case "approve":
		if row.GetType() == "return_refund" {
			var in struct {
				AddressID string `json:"return_address_id"`
			}
			if !g.decode(ctx, c, &in) {
				return
			}
			n, err := parseID("return_address_id", in.AddressID)
			if err != nil {
				g.fail(ctx, c, err)
				return
			}
			addresses, err := g.merchant.ListReturnAddresses(ctx, &merchant.ByIdReq{Id: req.ShopId})
			if err != nil {
				g.fail(ctx, c, err)
				return
			}
			for _, a := range addresses.GetItems() {
				if a.GetId() == n {
					snapshot := strings.Join([]string{a.GetReceiver(), a.GetPhone(), a.GetRegion(), a.GetDetail()}, " ")
					req.ReturnAddress = &snapshot
					break
				}
			}
			if req.ReturnAddress == nil {
				g.fail(ctx, c, errs.NotFound)
				return
			}
		}
		row, err = g.aftersale.Approve(ctx, req)
	case "reject":
		var in struct {
			Reason string `json:"reason"`
		}
		if !g.decode(ctx, c, &in) {
			return
		}
		req.Reason = &in.Reason
		row, err = g.aftersale.Reject(ctx, req)
	case "confirm-return":
		var in struct {
			Restock *bool `json:"restock"`
		}
		if !g.decode(ctx, c, &in) {
			return
		}
		if in.Restock == nil {
			g.fail(ctx, c, errs.InvalidField("restock", "请选择退货是否回补可售库存"))
			return
		}
		req.Restock = in.Restock
		row, err = g.aftersale.ConfirmReturn(ctx, req)
	}
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, saleDetail(row, status))
}
