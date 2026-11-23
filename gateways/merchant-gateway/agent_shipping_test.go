package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
)

type shippingDeadlineRPC struct {
	orderservice.Client
	req *order.ShopOrdersReq
}

func (r *shippingDeadlineRPC) ListShopOrders(_ context.Context, req *order.ShopOrdersReq, _ ...callopt.Option) (*order.ShopOrdersPage, error) {
	r.req = req
	verified := time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC)
	late := int64(1)
	return &order.ShopOrdersPage{
		Total: 2, PastDueCount: &late, ReadAtMs: verified.UnixMilli(), Items: []*order.ShopOrderRow{{
			PaidAtMs: verified.Add(-50 * time.Hour).UnixMilli(), BuyerMasked: "测试收货人",
			Summary: &order.OrderSummary{OrderNo: "O-own", AftersaleStatus: "in_progress", Lines: []*order.OrderLine{
				{Title: "测试商品", Quantity: 2},
			}},
		}},
	}, nil
}

func TestShippingDeadlineToolUsesCurrentShopAndOmitsRecipient(t *testing.T) {
	orders := &shippingDeadlineRPC{}
	g := testGateway(t, &stockInsightAccessRPC{perms: []string{"orders.view", "assistant.use"}})
	g.orders = orders
	h := server.New()
	g.registerAgentTools(h, "internal-test-key")
	token := testToken(t, g, 70, 102)
	const body = `{"authority":{"principal":{"id":"70","role":"merchant","shop_id":"102","act":"user","scopes":["assistant.use","order.read"]}},"args":{}}`
	call := func(requestBody, internalHeader string, want int) string {
		t.Helper()
		res := ut.PerformRequest(h.Engine, "POST", "/internal/agent-tools/list_shipping_deadlines",
			&ut.Body{Body: strings.NewReader(requestBody), Len: len(requestBody)},
			ut.Header{Key: "Content-Type", Value: "application/json"},
			ut.Header{Key: "Authorization", Value: "Bearer " + token},
			ut.Header{Key: "X-Internal-Authorization", Value: internalHeader},
		)
		if res.Code != want {
			t.Fatalf("状态 %d，预期 %d：%s", res.Code, want, res.Body.String())
		}
		return res.Body.String()
	}
	call(body, "", 401)
	call(strings.Replace(body, `"102"`, `"101"`, 1), "Bearer internal-test-key", 403)
	if orders.req != nil {
		t.Fatal("无有效的内部授权或会话店铺时不查询订单")
	}
	out := call(body, "Bearer internal-test-key", 200)
	if req := orders.req; req.GetShopId() != 102 || req.GetStatus() != "paid" || !req.GetOverdue() || req.GetPageSize() != 8 {
		t.Fatalf("商家发货查询范围不正确：%+v", req)
	}
	for _, value := range []string{`"overdue":1`, `"total":2`, `"quantity":2`, `"deadline":"2026-11-18T06:00:00.000Z"`, "请先处理订单正在进行的售后"} {
		if !strings.Contains(out, value) {
			t.Fatalf("提醒缺少 %s：%s", value, out)
		}
	}
	if strings.Contains(out, "测试收货人") {
		t.Fatal("主动提醒不应返回收货人")
	}
}
