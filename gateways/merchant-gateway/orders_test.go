package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

type shippingRPC struct {
	orderservice.Client
	mu     sync.Mutex
	writes map[string]order.ShipShopOrderReq
}

func (r *shippingRPC) ShipShopOrder(_ context.Context, req *order.ShipShopOrderReq, _ ...callopt.Option) (*order.EmptyResult_, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes[req.GetOrderNo()] = *req
	switch req.GetOrderNo() {
	case "O-other":
		return nil, errs.NotFound
	case "O-timeout":
		return nil, context.DeadlineExceeded
	default:
		return &order.EmptyResult_{Ok: true}, nil
	}
}

func (r *shippingRPC) GetShopOrder(_ context.Context, req *order.ShopOrderRef, _ ...callopt.Option) (*order.ShopOrderDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	in, ok := r.writes[req.GetOrderNo()]
	if !ok || req.GetShopId() != in.GetShopId() {
		return nil, errs.NotFound
	}
	return &order.ShopOrderDetail{Row: &order.ShopOrderRow{Summary: &order.OrderSummary{OrderNo: req.GetOrderNo(), Status: "shipped"}},
		ReceiverMasked: &order.CheckoutAddress{}, Price: &order.PriceBreakdown{},
		ShipmentCarrier: &in.Carrier, ShipmentWaybillNo: &in.WaybillNo}, nil
}

func TestMerchantShipmentScopeAndBatchOutcomes(t *testing.T) {
	r := &shippingRPC{writes: map[string]order.ShipShopOrderReq{}}
	g := &gateway{orders: r, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	g.register(server.New()) // 检查静态批量路径能与单号路径共存。
	h := server.New()
	bound := func(handler app.HandlerFunc) app.HandlerFunc {
		return func(ctx context.Context, c *app.RequestContext) {
			c.Set(identityKey, identity{staff: 7, shop: 91})
			handler(ctx, c)
		}
	}
	h.POST(routePrefix+"/orders/:no/shipment", bound(g.shipOrder))
	h.POST(routePrefix+"/replay/:no/shipment", bound(g.shipOrderInFlight))
	h.POST(routePrefix+"/orders/shipments/batch", bound(g.batchShipOrders))
	const single = `{"order_no":"O-forged","shop_id":92,"carrier":"顺丰速运","waybill_no":" sf12345678 "}`
	if res := request(t, h, "POST", "/orders/O-own/shipment", "", "key", single, 200); !strings.Contains(res, `"waybill_no":"SF12345678"`) {
		t.Fatal(res)
	}
	if req := r.writes["O-own"]; len(r.writes) != 1 || req.ShopId != 91 || req.Carrier != "sf" {
		t.Fatal("单笔发货应使用会话店铺和路由单号")
	}
	conflict := strings.Replace(single, "sf12345678", "sf87654321", 1)
	if res := request(t, h, "POST", "/replay/O-own/shipment", "", "key", conflict, 422); !strings.Contains(res, "SHIPMENT_ORDER_CONFLICT") {
		t.Fatal(res)
	}
	const batch = `{"items":[{"order_no":"O-ok","carrier":"中通快递","waybill_no":"ZT12345678"},{"order_no":"O-other","carrier":"EMS","waybill_no":"EM12345678"},{"order_no":"O-timeout","carrier":"ems","waybill_no":"EM87654321"}]}`
	out := request(t, h, "POST", "/orders/shipments/batch", "", "batch", batch, 200)
	for _, expected := range []string{`"id":"O-ok","ok":true`, `"id":"O-other","ok":false,"code":"NOT_FOUND"`, `"code":"OUTCOME_UNKNOWN"`, `"retryable":true`} {
		if !strings.Contains(out, expected) {
			t.Fatalf("缺失 %q：%s", expected, out)
		}
	}
	for _, req := range r.writes {
		if req.GetShopId() != 91 {
			t.Fatal("批量发货必须按会话店铺执行")
		}
	}
}
