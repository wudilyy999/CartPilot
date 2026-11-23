package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/url"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/kitex/client/callopt"
	"github.com/cloudwego/kitex/pkg/kerrors"

	"github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics/logisticsservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment/paymentservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/paymock"
)

// mockOrders 记录买家网关发给 order 的请求，按测试需要返回固定结果。
type mockOrders struct {
	orderservice.Client
	created   []*order.CreateCheckoutReq
	updated   []*order.UpdateCheckoutReq
	placed    []*order.PlaceOrderReq
	placeErr  error
	trade     *order.TradeView
	byRequest *order.TradeResult_
	detail    *order.OrderDetail
	itemOrder *order.OrderSummary
	itemReq   *order.OrderItemRef
	list      *order.ListOrdersResp
	listReq   *order.ListOrdersReq
	cancels   []*order.CancelReq
	rebuyResp *order.RebuyResp
	quoted    []*order.QuotePriceReq
	detailErr error
}

func (m *mockOrders) view() *order.CheckoutView {
	coupon := int64(501)
	return &order.CheckoutView{Id: "CK1", Version: "v1", ExpiresAtMs: 1_800_000_000_000, Source: "cart",
		Shops: []*order.CheckoutShop{{ShopId: 3, ShopName: "快照店名", SubtotalCents: 9900, SelectedCouponId: &coupon,
			Coupons: []*order.CheckoutCoupon{{Id: 501, Title: "满99减10", DiscountCents: 1000, Applicable: true}},
			Lines:   []*order.CheckoutLine{{SkuId: 9, SpuId: 101, Title: "降噪耳机", SpecLabel: "黑", PriceCents: 9900, Quantity: 1, DiscountCents: 1000}}}},
		PlatformCoupons: []*order.CheckoutCoupon{}, Price: &order.PriceBreakdown{ItemsCents: 9900, ShopDiscountCents: 1000, PayableCents: 8900}}
}

func (m *mockOrders) CreateCheckout(_ context.Context, req *order.CreateCheckoutReq, _ ...callopt.Option) (*order.CheckoutView, error) {
	m.created = append(m.created, req)
	return m.view(), nil
}

func (m *mockOrders) UpdateCheckout(_ context.Context, req *order.UpdateCheckoutReq, _ ...callopt.Option) (*order.CheckoutView, error) {
	m.updated = append(m.updated, req)
	return m.view(), nil
}

func (m *mockOrders) PlaceOrder(_ context.Context, req *order.PlaceOrderReq, _ ...callopt.Option) (*order.TradeResult_, error) {
	m.placed = append(m.placed, req)
	if m.placeErr != nil {
		return nil, m.placeErr
	}
	return &order.TradeResult_{Created: true, Trade: &order.CreatedTrade{TradeNo: "T1", PayCents: 8900, PayDeadlineMs: 1_800_000_000_000,
		Orders: []*order.TradeOrder{{OrderNo: "O1", ShopId: 3, ShopName: "快照店名", PayCents: 8900}}}}, nil
}

func (m *mockOrders) GetByRequest(_ context.Context, req *order.ByRequestReq, _ ...callopt.Option) (*order.TradeResult_, error) {
	return m.byRequest, nil
}

func (m *mockOrders) GetTrade(_ context.Context, req *order.GetTradeReq, _ ...callopt.Option) (*order.TradeView, error) {
	if req.GetBuyerId() != 42 || m.trade == nil {
		return nil, errs.NotFound
	}
	return m.trade, nil
}

func (m *mockOrders) GetOrder(_ context.Context, req *order.OrderRef, _ ...callopt.Option) (*order.OrderDetail, error) {
	if m.detailErr != nil {
		return nil, m.detailErr
	}
	if req.GetBuyerId() != 42 || m.detail == nil {
		return nil, errs.NotFound
	}
	return m.detail, nil
}

func (m *mockOrders) GetOrderByItem(_ context.Context, req *order.OrderItemRef, _ ...callopt.Option) (*order.OrderSummary, error) {
	m.itemReq = req
	if req.BuyerId != 42 || m.itemOrder == nil || req.OrderItemId != m.itemOrder.Lines[0].Id {
		return nil, errs.NotFound
	}
	return m.itemOrder, nil
}

func (m *mockOrders) ListOrders(_ context.Context, req *order.ListOrdersReq, _ ...callopt.Option) (*order.ListOrdersResp, error) {
	m.listReq = req
	return m.list, nil
}

func (m *mockOrders) CancelByBuyer(_ context.Context, req *order.CancelReq, _ ...callopt.Option) (*order.EmptyResult_, error) {
	m.cancels = append(m.cancels, req)
	m.detail.Summary.Status = "closed"
	return &order.EmptyResult_{Ok: true}, nil
}

func (m *mockOrders) Rebuy(_ context.Context, req *order.OrderRef, _ ...callopt.Option) (*order.RebuyResp, error) {
	return m.rebuyResp, nil
}

type mockPayments struct {
	paymentservice.Client
	created []*payment.CreatePaymentReq
	active  *payment.PaymentView
}

func (m *mockPayments) CreatePayment(_ context.Context, req *payment.CreatePaymentReq, _ ...callopt.Option) (*payment.CreatedPayment, error) {
	m.created = append(m.created, req)
	return &payment.CreatedPayment{PaymentNo: "P1", RedirectUrl: "http://pay/P1"}, nil
}

func (m *mockPayments) GetActiveByTrade(_ context.Context, req *payment.ByNoReq, _ ...callopt.Option) (*payment.PaymentView, error) {
	if m.active == nil {
		return nil, errs.NotFound
	}
	return m.active, nil
}

type mockShipments struct {
	logisticsservice.Client
}

func (mockShipments) GetByOrder(_ context.Context, req *logistics.ByOrderReq, _ ...callopt.Option) (*logistics.Shipment, error) {
	if req.GetOrderNo() != "O1" {
		return nil, errs.NotFound
	}
	return &logistics.Shipment{WaybillNo: "W1", Carrier: "顺丰", OrderNo: "O1", Status: "in_transit"}, nil
}

func (mockShipments) GetTracking(_ context.Context, req *logistics.ByWaybillReq, _ ...callopt.Option) (*logistics.TrackingResp, error) {
	return &logistics.TrackingResp{Shipment: &logistics.Shipment{WaybillNo: req.GetWaybillNo()}, Events: []*logistics.TrackEvent{
		{EventTimeMs: 1_000, EventCode: "picked", Description: "已揽收"},
		{EventTimeMs: 2_000, EventCode: "in_transit", Description: "到达转运中心"},
	}}, nil
}

func newTradeHarness(t *testing.T) (*cartHarness, *mockOrders, *mockPayments) {
	h := newCartHarness(t)
	orders, payments := &mockOrders{}, &mockPayments{}
	h.state.orders, h.state.payments, h.state.shipments = orders, payments, mockShipments{}
	return h, orders, payments
}

func decodeMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("响应解析失败: %v %s", err, raw)
	}
	return out
}

// 购物车结算只带已勾选的有效行；视图里 ID 为字符串、时间为 ISO、店铺取当前卡片。
func TestCheckoutFromCartUsesSelectedValidLines(t *testing.T) {
	h, orders, _ := newTradeHarness(t)
	h.carts.lines = []*cart.CartLine{
		{SkuId: 9, Quantity: 2, Selected: true, Valid: true},
		{SkuId: 10, Quantity: 1, Selected: false, Valid: true},
		{SkuId: 11, Quantity: 1, Selected: true, Valid: false},
	}
	w := h.do("POST", "/checkout/sessions", "chk-1", map[string]any{"source": "cart", "items": []map[string]any{{"sku_id": "10", "quantity": 9}}})
	if w.Code != 201 {
		t.Fatalf("创建结算 = %d %s", w.Code, w.Body.String())
	}
	items := orders.created[0].GetItems()
	if len(items) != 1 || items[0].GetSkuId() != 9 || items[0].GetQuantity() != 2 || orders.created[0].GetBuyerId() != 42 {
		t.Fatalf("结算商品应只来自已勾选有效行: %+v", orders.created[0])
	}
	body := decodeMap(t, w.Body.Bytes())
	shop := body["shops"].([]any)[0].(map[string]any)
	if body["expires_at"] != "2027-01-15T08:00:00.000Z" || shop["selected_coupon_id"] != "501" || shop["shop"].(map[string]any)["name"] != "旗舰店" {
		t.Fatalf("结算视图 = %s", w.Body.String())
	}
}

// 选券的 null 表示不用券（0），字符串为券 ID；店铺键为字符串 ID。
func TestPatchCheckoutCouponChoices(t *testing.T) {
	h, orders, _ := newTradeHarness(t)
	w := h.do("PATCH", "/checkout/sessions/CK1", "patch-1", map[string]any{
		"version": "v1", "shop_coupons": map[string]any{"3": nil, "4": "77"}, "platform_coupon_id": nil, "remarks": map[string]string{"3": "放门口"},
	})
	if w.Code != 200 {
		t.Fatalf("修改结算 = %d %s", w.Code, w.Body.String())
	}
	req := orders.updated[0]
	if req.GetShopCoupons()[3] != 0 || req.GetShopCoupons()[4] != 77 || req.PlatformCouponId == nil || req.GetPlatformCouponId() != 0 || req.GetRemarks()[3] != "放门口" {
		t.Fatalf("选券映射 = %+v", req)
	}
	untouched := h.do("PATCH", "/checkout/sessions/CK1", "patch-2", map[string]any{"version": "v1", "address_id": "8"})
	if untouched.Code != 200 || orders.updated[1].PlatformCouponId != nil || orders.updated[1].ShopCoupons != nil || orders.updated[1].GetAddressId() != 8 {
		t.Fatalf("没传的选项不能被改成不用券: %+v", orders.updated[1])
	}
	if bad := h.do("PATCH", "/checkout/sessions/CK1", "patch-3", map[string]any{"version": "v1", "shop_coupons": map[string]any{"x": nil}}); bad.Code != 400 {
		t.Fatalf("店铺键不合法应 400: %d", bad.Code)
	}
}

// 下单把网关幂等键原样传给 order；下游超时返回 504 且保留幂等键，同键重试不会落到新的请求号。
func TestPlaceOrderPassesIdempotencyKeyAndKeepsItOnTimeout(t *testing.T) {
	h, orders, _ := newTradeHarness(t)
	orders.placeErr = kerrors.ErrRPCTimeout.WithCause(context.DeadlineExceeded)
	w := h.do("POST", "/orders", "place-1", map[string]string{"checkout_session_id": "CK1", "version": "v1"})
	if w.Code != 504 || orders.placed[0].GetIdempotencyKey() != "place-1" || orders.placed[0].GetBuyerId() != 42 {
		t.Fatalf("超时 = %d %s %+v", w.Code, w.Body.String(), orders.placed)
	}
	if again := h.do("POST", "/orders", "place-1", map[string]string{"checkout_session_id": "CK1", "version": "v1"}); again.Code != 409 || len(orders.placed) != 1 {
		t.Fatalf("结果未知期间同键重试应 409 且不再下单: %d", again.Code)
	}
	if found := h.do("GET", "/orders/by-request/place-1", "", nil); found.Code != 200 || found.Body.String() != `{"status":"processing"}` {
		t.Fatalf("结果未知期间按请求号查询应为处理中 = %d %s", found.Code, found.Body.String())
	}
	if found := h.do("GET", "/orders/by-request/place-x", "", nil); found.Code != 200 || found.Body.String() != `{"status":"not_found"}` {
		t.Fatalf("从未提交的请求号 = %d %s", found.Code, found.Body.String())
	}
	orders.byRequest = &order.TradeResult_{Created: true, Trade: &order.CreatedTrade{TradeNo: "T1", PayCents: 8900, PayDeadlineMs: 1_800_000_000_000,
		Orders: []*order.TradeOrder{{OrderNo: "O1", ShopId: 3, ShopName: "快照店名", PayCents: 8900}}}}
	created := decodeMap(t, h.do("GET", "/orders/by-request/place-1", "", nil).Body.Bytes())
	if created["status"] != "created" || created["trade"].(map[string]any)["trade_no"] != "T1" {
		t.Fatalf("已建单查询 = %v", created)
	}
	orders.byRequest = nil
	orders.placeErr = nil
	ok := h.do("POST", "/orders", "place-2", map[string]string{"checkout_session_id": "CK1", "version": "v1"})
	body := decodeMap(t, ok.Body.Bytes())
	if ok.Code != 201 || body["trade_no"] != "T1" || body["pay_amount_cents"] != float64(8900) || body["orders"].([]any)[0].(map[string]any)["order_no"] != "O1" {
		t.Fatalf("下单 = %d %s", ok.Code, ok.Body.String())
	}
}

// 收银台与发起支付：金额取交易单应付，过了付款期限按已关闭处理；他人的交易单 404。
func TestCashierAndPaymentUseTradeAmount(t *testing.T) {
	h, orders, payments := newTradeHarness(t)
	h.state.paymockKey = []byte("fixture-confirmation-key-32-bytes")
	orders.trade = &order.TradeView{TradeNo: "T1", Status: "pending_payment", PayCents: 8900, PayDeadlineMs: time.Now().Add(10 * time.Minute).UnixMilli(),
		Orders: []*order.TradeOrder{{OrderNo: "O1", ShopName: "快照店名", PayCents: 8900}}}
	if w := h.do("GET", "/trades/T1/cashier", "", nil); w.Code != 200 || len(decodeMap(t, w.Body.Bytes())["channels"].([]any)) != 2 {
		t.Fatalf("收银台 = %d %s", w.Code, w.Body.String())
	}
	w := h.do("POST", "/trades/T1/payments", "pay-1", map[string]any{"channel": "mockpay_wallet", "amount_cents": 1})
	if w.Code != 201 || payments.created[0].GetAmountCents() != 8900 || payments.created[0].GetBuyerId() != 42 {
		t.Fatalf("发起支付应使用交易单金额: %d %s %+v", w.Code, w.Body.String(), payments.created)
	}
	redirect, err := url.Parse(decodeMap(t, w.Body.Bytes())["redirect_url"].(string))
	if err != nil || redirect.IsAbs() || redirect.Path != "/paymock/pay/P1" {
		t.Fatalf("模拟支付必须使用同源确认页: %v", redirect)
	}
	if trade, ok := paymock.ConfirmTrade(h.state.paymockKey, "P1", redirect.Query().Get("confirm"), time.Now()); !ok || trade != "T1" {
		t.Fatal("确认链接必须绑定该支付单和交易单")
	}
	if status := h.do("GET", "/trades/T1/payment-status", "", nil); decodeMap(t, status.Body.Bytes())["status"] != "created" {
		t.Fatalf("无支付单时状态 = %s", status.Body.String())
	}
	payments.active = &payment.PaymentView{PaymentNo: "P1", TradeNo: "T1", AmountCents: 8900, Status: "paying"}
	if status := decodeMap(t, h.do("GET", "/trades/T1/payment-status", "", nil).Body.Bytes()); status["status"] != "paying" || status["first_order_no"] != "O1" || status["resume_available"] != true {
		t.Fatalf("支付中状态 = %v", status)
	}
	orders.trade.PayDeadlineMs = time.Now().Add(-time.Second).UnixMilli()
	if w := h.do("GET", "/trades/T1/cashier", "", nil); w.Code != 422 || decodeMap(t, w.Body.Bytes())["code"] != "TRADE_CLOSED" {
		t.Fatalf("过期交易 = %d %s", w.Code, w.Body.String())
	}
	orders.trade.Status = "paid"
	if w := h.do("POST", "/trades/T1/payments", "pay-2", map[string]string{"channel": "mockpay_wallet"}); w.Code != 422 || len(payments.created) != 1 {
		t.Fatalf("已支付交易不能再发起支付: %d", w.Code)
	}
	orders.trade = nil
	if w := h.do("GET", "/trades/T9/cashier", "", nil); w.Code != 404 {
		t.Fatalf("他人交易单 = %d", w.Code)
	}
}

// 回查与点击之间单据可能已结束；恢复入口只读取现有支付单，不能调用支付创建。
func TestResumePayingMockPaymentDoesNotCreate(t *testing.T) {
	deadline := time.Now().Add(2 * time.Minute).Truncate(time.Second)
	orders := &mockOrders{trade: &order.TradeView{TradeNo: "T1", Status: "pending_payment", PayCents: 8900, PayDeadlineMs: deadline.UnixMilli()}}
	payments := &mockPayments{active: &payment.PaymentView{TradeNo: "T1", PaymentNo: "P1", Status: "paying", AmountCents: 8900}}
	a := &appState{orders: orders, payments: payments, paymockKey: []byte("fixture-confirmation-key-32-bytes"), log: observe.NewLogger(io.Discard, "test", slog.LevelError)}
	hz := server.New()
	uid := int64(42)
	hz.POST("/trades/:no/payments", func(ctx context.Context, c *app.RequestContext) {
		c.Set(identityKey, identity{uid: uid})
		a.createPayment(ctx, c)
	})
	do := func(body map[string]string) *ut.ResponseRecorder {
		return ut.PerformRequest(hz.Engine, "POST", "/trades/T1/payments", jsonBody(t, body), ut.Header{Key: "Content-Type", Value: "application/json"})
	}
	req := map[string]string{"resume_payment_no": "P1"}
	w := do(req)
	if w.Code != 200 {
		t.Fatalf("有效原单未恢复: %d %s", w.Code, w.Body.String())
	}
	link, err := url.Parse(decodeMap(t, w.Body.Bytes())["redirect_url"].(string))
	if err != nil || link.Host != "" || link.Scheme != "" || link.Path != "/paymock/pay/P1" {
		t.Fatalf("恢复跳转必须指向同源原支付单: %v %v", link, err)
	}
	proof := link.Query().Get("confirm")
	if trade, ok := paymock.ConfirmTrade(a.paymockKey, "P1", proof, deadline.Add(-time.Second)); !ok || trade != "T1" {
		t.Fatal("凭证必须绑定原支付单和交易单")
	}
	if _, ok := paymock.ConfirmTrade(a.paymockKey, "P1", proof, deadline); ok {
		t.Fatal("凭证不能晚于交易截止时间")
	}
	if got := do(map[string]string{"resume_payment_no": "P2"}); got.Code != 409 {
		t.Fatalf("不能给另一张支付单重签: %d", got.Code)
	}
	payments.active.Status = "closed"
	if got := do(req); got.Code != 409 {
		t.Fatalf("不能恢复已关闭支付单: %d", got.Code)
	}
	payments.active = nil
	if got := do(req); got.Code != 409 {
		t.Fatalf("没有原单时不能新建: %d", got.Code)
	}
	uid = 43
	if got := do(req); got.Code != 404 {
		t.Fatalf("买家不能恢复他人交易: %d", got.Code)
	}
	if len(payments.created) != 0 {
		t.Fatal("恢复路径调用了创建支付")
	}
}

func detailFixture(status string, completed time.Time) *order.OrderDetail {
	completedMs := completed.UnixMilli()
	return &order.OrderDetail{
		Summary: &order.OrderSummary{OrderNo: "O1", TradeNo: "T1", ShopId: 3, ShopName: "快照店名", Status: status, AftersaleStatus: "none", PayCents: 8900,
			CreatedAtMs: 1_000, CompletedAtMs: &completedMs,
			Lines: []*order.OrderLine{{Id: 7, SkuId: 9, SpuId: 101, Title: "降噪耳机", SpecLabel: "黑", PriceCents: 9900, Quantity: 1, PayCents: 8900}}},
		Address:   &order.CheckoutAddress{Receiver: "林雾", PhoneMasked: "138****5678", Region: "上海", Detail: "世纪大道 1 号"},
		Price:     &order.PriceBreakdown{ItemsCents: 9900, ShopDiscountCents: 1000, PayableCents: 8900},
		Discounts: []*order.OrderDiscount{{Kind: "shop_coupon", AmountCents: 1000}},
		Timeline:  []*order.OrderTimeline{{Status: "pending_payment", AtMs: 1_000}},
	}
}

// 详情：完成 15 天内有未评价行给出评价入口，物流轨迹最新在前；状态名为中文。
func TestOrderDetailActionsAndTracking(t *testing.T) {
	h, orders, _ := newTradeHarness(t)
	orders.detail = detailFixture("completed", time.Now().Add(-time.Hour))
	w := h.do("GET", "/orders/O1", "", nil)
	body := decodeMap(t, w.Body.Bytes())
	if w.Code != 200 || body["discounts"].([]any)[0].(map[string]any)["label"] != "店铺优惠券" || body["address"].(map[string]any)["phone_masked"] != "138****5678" {
		t.Fatalf("详情 = %d %s", w.Code, w.Body.String())
	}
	actions, _ := json.Marshal(body["actions"])
	if string(actions) != `["review","track","aftersale","rebuy","delete"]` {
		t.Fatalf("完成订单操作 = %s", actions)
	}
	events := body["shipment"].(map[string]any)["events"].([]any)
	if events[0].(map[string]any)["status"] != "运输中" || events[1].(map[string]any)["status"] != "已揽收" {
		t.Fatalf("轨迹应最新在前: %v", events)
	}
	orders.detail = detailFixture("completed", time.Now().Add(-16*24*time.Hour))
	body = decodeMap(t, h.do("GET", "/orders/O1", "", nil).Body.Bytes())
	if actions, _ := json.Marshal(body["actions"]); string(actions) != `["track","aftersale","rebuy","delete"]` {
		t.Fatalf("超过评价期不再给评价入口: %s", actions)
	}
	orders.detail = detailFixture("paid", time.Now())
	orders.detail.Summary.CompletedAtMs = nil
	body = decodeMap(t, h.do("GET", "/orders/O1", "", nil).Body.Bytes())
	if _, ok := body["shipment"]; ok || body["lines"].([]any)[0].(map[string]any)["refundable"] != true {
		t.Fatalf("待发货订单 = %v", body)
	}
	if w := h.do("GET", "/orders/O1/tracking", "", nil); w.Code != 200 {
		t.Fatalf("轨迹 = %d %s", w.Code, w.Body.String())
	}
	orders.detail.Summary.OrderNo = "O2"
	if w := h.do("GET", "/orders/O2/tracking", "", nil); w.Code != 404 {
		t.Fatalf("未发货轨迹 = %d", w.Code)
	}
}

// 列表：合并的待付款条目带截止时间，状态筛选与游标原样下传，每页 10 个条目。
func TestListOrdersMapsEntries(t *testing.T) {
	h, orders, _ := newTradeHarness(t)
	deadline := int64(1_800_000_000_000)
	next := "1.T1."
	orders.list = &order.ListOrdersResp{HasMore: true, NextCursor: &next, Items: []*order.OrderEntry{{Key: "T1", TradeNo: "T1", Merged: true, PayCents: 8900, PayDeadlineMs: &deadline,
		Orders: []*order.OrderSummary{detailFixture("pending_payment", time.Now()).Summary}}}}
	w := h.do("GET", "/orders?status=pending_payment&cursor=abc", "", nil)
	body := decodeMap(t, w.Body.Bytes())
	entry := body["items"].([]any)[0].(map[string]any)
	if w.Code != 200 || entry["pay_deadline"] != "2027-01-15T08:00:00.000Z" || body["next_cursor"] != next || entry["orders"].([]any)[0].(map[string]any)["shop"].(map[string]any)["id"] != "3" {
		t.Fatalf("列表 = %d %s", w.Code, w.Body.String())
	}
	if orders.listReq.GetStatus() != "pending_payment" || orders.listReq.GetCursor() != "abc" || orders.listReq.GetLimit() != orderPageSize || orders.listReq.GetBuyerId() != 42 {
		t.Fatalf("下传参数 = %+v", orders.listReq)
	}
	h.do("GET", "/orders?status=all", "", nil)
	if orders.listReq.Status != nil {
		t.Fatal("全部订单不应带状态筛选")
	}
}

// 取消返回取消后的摘要；再买一单按当前可买上限加购，下架的列入 skipped。
func TestCancelAndRebuy(t *testing.T) {
	h, orders, _ := newTradeHarness(t)
	orders.detail = detailFixture("pending_payment", time.Now())
	w := h.do("POST", "/orders/O1/cancel", "cancel-1", map[string]string{"reason": "不想要了"})
	if w.Code != 200 || decodeMap(t, w.Body.Bytes())["status"] != "closed" || orders.cancels[0].GetReason() != "不想要了" {
		t.Fatalf("取消 = %d %s", w.Code, w.Body.String())
	}
	h.products.missing = map[int64]bool{12: true}
	orders.rebuyResp = &order.RebuyResp{Items: []*order.RebuyItem{{SkuId: 9, Quantity: 8, Title: "降噪耳机"}, {SkuId: 12, Quantity: 1, Title: "停售杯子"}}}
	w = h.do("POST", "/orders/O1/rebuy", "rebuy-1", nil)
	body := decodeMap(t, w.Body.Bytes())
	added, _ := json.Marshal(body["added"])
	skipped, _ := json.Marshal(body["skipped"])
	if w.Code != 200 || string(added) != `["降噪耳机"]` || string(skipped) != `["停售杯子"]` {
		t.Fatalf("再买一单 = %d %s", w.Code, w.Body.String())
	}
	if req := h.carts.added[0]; req.GetItem().GetPurchaseLimit() != 5 || req.GetItem().GetPriceCents() != 9900 {
		t.Fatalf("加购应使用权威价格与可买上限: %+v", req)
	}
}

func TestCheckoutIgnoresClientProductPriceAndScope(t *testing.T) {
	h, orders, _ := newTradeHarness(t)
	w := h.do("POST", "/checkout/sessions", "checkout-scope", map[string]any{
		"source": "buy_now", "items": []map[string]any{{"sku_id": "9", "quantity": 2, "spu_id": "101", "shop_id": "7", "price_cents": 1, "shop_discount_cents": 9999}},
		"product_ids": []string{"101"},
	})
	if w.Code != 201 {
		t.Fatalf("结算请求：%d %s", w.Code, w.Body.String())
	}
	req := orders.created[0]
	if len(req.GetItems()) != 1 || req.GetItems()[0].GetSkuId() != 9 || req.GetItems()[0].GetQuantity() != 2 {
		t.Fatalf("客户端伪造字段干扰商品快照输入：%+v", req)
	}
}
