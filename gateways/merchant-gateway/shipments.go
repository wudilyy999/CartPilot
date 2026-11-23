package main

import (
	"context"
	"net/http"
	"strings"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

var shipmentCarriers = []struct{ code, label string }{
	{"sf", "顺丰速运"}, {"zto", "中通快递"}, {"jd", "京东物流"}, {"yto", "圆通速递"}, {"yd", "韵达快递"}, {"ems", "EMS"},
}

type shipmentInput struct {
	OrderNo string `json:"order_no"`
	Carrier string `json:"carrier"`
	Waybill string `json:"waybill_no"`
}

func (in shipmentInput) request(shop int64) (*order.ShipShopOrderReq, error) {
	for _, carrier := range shipmentCarriers {
		if in.Carrier == carrier.label || in.Carrier == carrier.code {
			return &order.ShipShopOrderReq{ShopId: shop, OrderNo: in.OrderNo, Carrier: carrier.code,
				WaybillNo: strings.ToUpper(strings.TrimSpace(in.Waybill))}, nil
		}
	}
	return nil, errs.InvalidField("carrier", "请选择支持的承运商")
}

func (g *gateway) shipOrder(ctx context.Context, c *app.RequestContext) {
	var in shipmentInput
	if !g.decode(ctx, c, &in) {
		return
	}
	in.OrderNo = c.Param("no")
	req, err := in.request(current(c).shop)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	if _, err := g.orders.ShipShopOrder(ctx, req); err != nil {
		if e, ok := errs.As(err); ok {
			g.fail(ctx, c, e)
		} else {
			// 传输失败无法确认事务是否已提交，同键只查原运单。
			g.fail(ctx, c, errs.OutcomeUnknown)
		}
		return
	}
	detail, err := g.orders.GetShopOrder(ctx, &order.ShopOrderRef{ShopId: req.ShopId, OrderNo: req.OrderNo})
	if err != nil {
		g.fail(ctx, c, errs.OutcomeUnknown)
		return
	}
	c.JSON(http.StatusOK, merchantOrderDetail(detail))
}

func (g *gateway) shipOrderInFlight(ctx context.Context, c *app.RequestContext) {
	var in shipmentInput
	if !g.decode(ctx, c, &in) {
		return
	}
	in.OrderNo = c.Param("no")
	req, err := in.request(current(c).shop)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	detail, err := g.orders.GetShopOrder(ctx, &order.ShopOrderRef{ShopId: req.ShopId, OrderNo: req.OrderNo})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	if detail.GetShipmentCarrier() == "" {
		g.fail(ctx, c, errs.IdempotencyInFlight)
		return
	}
	if detail.GetShipmentCarrier() != req.Carrier || detail.GetShipmentWaybillNo() != req.WaybillNo {
		g.fail(ctx, c, errs.Business("SHIPMENT_ORDER_CONFLICT", "该订单已使用其他承运商或运单号"))
		return
	}
	c.JSON(http.StatusOK, merchantOrderDetail(detail))
}

type batchShipmentResult struct {
	ID        string `json:"id"`
	OK        bool   `json:"ok"`
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
	Retryable bool   `json:"retryable,omitempty"`
}

func (g *gateway) batchShipOrders(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Items []shipmentInput `json:"items"`
	}
	if !g.decode(ctx, c, &in) {
		return
	}
	if len(in.Items) == 0 || len(in.Items) > 100 {
		g.fail(ctx, c, errs.InvalidField("items", "请选择 1–100 笔订单"))
		return
	}
	seen := make(map[string]bool, len(in.Items))
	for _, row := range in.Items {
		if row.OrderNo == "" || seen[row.OrderNo] {
			g.fail(ctx, c, errs.InvalidField("items", "订单号不能为空或重复"))
			return
		}
		seen[row.OrderNo] = true
	}
	shop := current(c).shop
	results := make([]batchShipmentResult, len(in.Items))
	var group sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i, row := range in.Items {
		slots <- struct{}{}
		group.Go(func() {
			defer func() { <-slots }()
			req, err := row.request(shop)
			if err == nil {
				_, err = g.orders.ShipShopOrder(ctx, req)
			}
			res := batchShipmentResult{ID: row.OrderNo, OK: err == nil}
			if err != nil {
				e, ok := errs.As(err)
				if !ok {
					e = errs.OutcomeUnknown
				}
				res.Code, res.Message, res.Retryable = e.Code, e.Message, e.Retryable || e.Status >= 500
			}
			results[i] = res
		})
	}
	group.Wait()
	for _, res := range results {
		if res.Retryable {
			// 不缓存结果未定的批次。订单服务已经用店铺、单号和运单保护每一行。
			c.Set("merchant.retryable", true)
			break
		}
	}
	c.JSON(http.StatusOK, map[string]any{"results": results})
}
