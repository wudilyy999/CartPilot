package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (g *gateway) shippingDeadlineTool(ctx context.Context, c *app.RequestContext) {
	page, err := g.orders.ListShopOrders(ctx, &order.ShopOrdersReq{
		ShopId: current(c).shop, Status: "paid", Page: 1, PageSize: 8, Overdue: true,
	})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	if !page.IsSetPastDueCount() {
		g.fail(ctx, c, errs.Degraded("order_shipping_deadline"))
		return
	}
	const source = "订单服务"
	at := timestamp(page.GetReadAtMs())
	result := map[string]any{"data": map[string]int64{"overdue": page.GetPastDueCount()}, "source": source, "verified_at": at}
	if len(page.GetItems()) > 0 {
		items := make([]map[string]any, 0, len(page.GetItems()))
		for _, row := range page.GetItems() {
			o := row.GetSummary()
			lines := o.GetLines()
			summary, image := o.GetOrderNo(), ""
			if len(lines) > 0 {
				summary, image = lines[0].GetTitle(), lines[0].GetImage()
				if len(lines) > 1 {
					summary = fmt.Sprintf("%s 等 %d 种商品", summary, len(lines))
				}
			}
			var quantity int64
			for _, line := range lines {
				quantity += int64(line.GetQuantity())
			}
			item := map[string]any{
				"order_no": o.GetOrderNo(), "summary": summary, "image": image, "quantity": quantity,
				"deadline": timestamp(row.GetPaidAtMs() + (48 * time.Hour).Milliseconds()), "link": "/orders/" + o.GetOrderNo(),
			}
			switch o.GetAftersaleStatus() {
			case "in_progress":
				item["blocked"] = "请先处理订单正在进行的售后"
			case "refunded":
				item["blocked"] = "订单已退款，请核对售后状态"
			}
			items = append(items, item)
		}
		result["card"] = map[string]any{"kind": "ship_deadline", "title": "发货时限", "total": page.GetTotal(),
			"items": items, "source": source, "verified_at": at}
	}
	c.JSON(http.StatusOK, result)
}
