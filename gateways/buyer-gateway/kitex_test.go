package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/kitex/server"

	"github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

// fakeOrderService 挂在真实 Kitex 服务端（rpc.ServerOptions）之后：只认买家 42，其他买家一律 NotFound，
// 用来验证业务错误经 TTHeader 跨进程回传后，网关仍能输出原状态码、错误码与 details。
type fakeOrderService struct {
	order.OrderService
	mu        sync.Mutex
	placeErr  error
	canceled  chan error
	trade     *order.TradeView
	detail    *order.OrderDetail
	rebuy     *order.RebuyResp
	reminded  int
	confirmed []string
	deleted   []string
}

// with 在锁内修改或读取桩的状态：服务端处理在 Kitex 的 goroutine 上，竞态检测器看不到经网络的先后关系。
func (f *fakeOrderService) with(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeOrderService) mine(buyer int64) error {
	if buyer != 42 {
		return errs.NotFound
	}
	return nil
}

func (f *fakeOrderService) PlaceOrder(ctx context.Context, req *order.PlaceOrderReq) (*order.TradeResult_, error) {
	if req.GetVersion() == "slow" {
		<-ctx.Done()
		f.canceled <- ctx.Err()
		return nil, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return nil, f.placeErr
}

func (f *fakeOrderService) GetByRequest(context.Context, *order.ByRequestReq) (*order.TradeResult_, error) {
	return nil, nil
}

func (f *fakeOrderService) GetCheckout(_ context.Context, req *order.CheckoutRef) (*order.CheckoutView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.mine(req.GetBuyerId()); err != nil {
		return nil, err
	}
	return (&mockOrders{}).view(), nil
}

func (f *fakeOrderService) GetTrade(_ context.Context, req *order.GetTradeReq) (*order.TradeView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.mine(req.GetBuyerId()); err != nil {
		return nil, err
	}
	// 返回副本：响应在锁外序列化，测试随后修改状态不能与之并发。
	trade := *f.trade
	return &trade, nil
}

func (f *fakeOrderService) GetOrder(_ context.Context, req *order.OrderRef) (*order.OrderDetail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.mine(req.GetBuyerId()); err != nil {
		return nil, err
	}
	detail, summary := *f.detail, *f.detail.Summary
	detail.Summary = &summary
	return &detail, nil
}

func (f *fakeOrderService) ConfirmReceipt(_ context.Context, req *order.OrderRef) (*order.EmptyResult_, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.mine(req.GetBuyerId()); err != nil {
		return nil, err
	}
	if f.detail.Summary.Status != "shipped" {
		return nil, errs.Conflict(f.detail.Summary.Status)
	}
	f.confirmed = append(f.confirmed, req.GetOrderNo())
	f.detail.Summary.Status = "completed"
	return &order.EmptyResult_{Ok: true}, nil
}

func (f *fakeOrderService) RemindShip(context.Context, *order.OrderRef) (*order.EmptyResult_, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reminded++
	if f.reminded > 1 {
		return nil, errs.Business("REMIND_TOO_FREQUENT", "今天已经提醒过商家了，明天可以再提醒").With("next_at_ms", 1_800_000_000_000)
	}
	return &order.EmptyResult_{Ok: true}, nil
}

func (f *fakeOrderService) DeleteOrder(_ context.Context, req *order.OrderRef) (*order.EmptyResult_, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, req.GetOrderNo())
	return &order.EmptyResult_{Ok: true}, nil
}

func (f *fakeOrderService) Rebuy(context.Context, *order.OrderRef) (*order.RebuyResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rebuy, nil
}

// fakeProductService：店铺都已冻结（NotFound），规格都已下架（NotFound）。
type fakeProductService struct{ product.ProductService }

func (*fakeProductService) GetShop(context.Context, *product.GetReq) (*product.Shop, error) {
	return nil, errs.NotFound
}

func (*fakeProductService) GetSku(context.Context, *product.GetReq) (*product.SkuSnapshot, error) {
	return nil, errs.NotFound
}

// startKitex 在回环地址启动真实 Kitex 服务端，返回监听地址。
func startKitex(t *testing.T, newServer func(net.Listener) server.Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	svr := newServer(ln)
	ran := make(chan error, 1)
	go func() { ran <- svr.Run() }()
	t.Cleanup(func() {
		if err := svr.Stop(); err != nil {
			t.Error(err)
		}
		if err := <-ran; err != nil {
			t.Error(err)
		}
	})
	return ln.Addr().String()
}

// newKitexTradeHarness 让网关经生产同款客户端选项（downstream）调用真实 Kitex 的 order 与 product。
func newKitexTradeHarness(t *testing.T) (*cartHarness, *fakeOrderService) {
	h, _, _ := newTradeHarness(t)
	orders := &fakeOrderService{canceled: make(chan error, 1)}
	orderAddr := startKitex(t, func(ln net.Listener) server.Server { return orderservice.NewServer(orders, rpc.ServerOptions(ln)...) })
	productAddr := startKitex(t, func(ln net.Listener) server.Server {
		return productservice.NewServer(&fakeProductService{}, rpc.ServerOptions(ln)...)
	})
	h.state.orders = orderservice.MustNewClient("order", downstream(orderAddr)...)
	h.state.products = productservice.MustNewClient("product", downstream(productAddr)...)
	return h, orders
}

func errorBody(t *testing.T, raw []byte) (string, map[string]any, bool) {
	t.Helper()
	body := decodeMap(t, raw)
	details, _ := body["details"].(map[string]any)
	return body["code"].(string), details, body["retryable"].(bool)
}

func TestKitexCheckoutBusyPassesThroughBuyerGateway(t *testing.T) {
	orders := &fakeOrderService{}
	addr := startKitex(t, func(ln net.Listener) server.Server {
		return orderservice.NewServer(orders, rpc.ServerOptions(ln)...)
	})
	a := &appState{orders: orderservice.MustNewClient("order", downstream(addr)...), log: slog.Default()}

	for _, downstreamErr := range []*errs.Error{
		{Status: 503, Code: "CHECKOUT_BUSY", Message: "结算繁忙，本次请求尚未进入处理，请稍后用原请求重试", Retryable: true},
		errs.Degraded("checkout"),
		errs.OutcomeUnknown,
	} {
		t.Run(downstreamErr.Code, func(t *testing.T) {
			orders.with(func() { orders.placeErr = downstreamErr })
			c := app.NewContext(0)
			c.Set(identityKey, identity{uid: 42})
			c.Request.Header.SetMethod("POST")
			c.Request.SetRequestURI(routePrefix + "/orders")
			c.Request.Header.Set("Content-Type", "application/json")
			c.Request.Header.Set("Idempotency-Key", "checkout-busy-retry")
			c.Request.SetBodyString(`{"checkout_session_id":"CK1","version":"v1"}`)

			a.placeOrder(t.Context(), c)

			code, _, retryable := errorBody(t, c.Response.Body())
			if c.Response.StatusCode() != downstreamErr.Status || code != downstreamErr.Code || !retryable || !c.GetBool(retryableKey) {
				t.Fatalf("网关返回 %d %s，幂等层重试标志 %t", c.Response.StatusCode(), c.Response.Body(), c.GetBool(retryableKey))
			}
		})
	}
}

// 下单的业务错误跨进程回传：412/422/409 原样输出，details 与可重试标记不丢。
func TestKitexPlaceOrderErrorsKeepStatusAndDetails(t *testing.T) {
	h, orders := newKitexTradeHarness(t)
	cases := []struct {
		key    string
		err    error
		status int
		code   string
		detail string
	}{
		{"v", errs.VersionMismatch.With("current_version", "v2"), 412, "VERSION_MISMATCH", "current_version"},
		{"p", errs.Business("PRICE_CHANGED", "价格有变化").With("before_cents", 100).With("after_cents", 120), 422, "PRICE_CHANGED", "after_cents"},
		{"a", errs.Business("ADDRESS_REQUIRED", "请先选择收货地址"), 422, "ADDRESS_REQUIRED", ""},
		{"s", errs.New(409, "CHECKOUT_SUBMITTED", "这次结算已经提交过订单"), 409, "CHECKOUT_SUBMITTED", ""},
	}
	for _, tc := range cases {
		orders.with(func() { orders.placeErr = tc.err })
		w := h.do("POST", "/orders", "place-err-"+tc.key, map[string]string{"checkout_session_id": "CK1", "version": "v1"})
		code, details, _ := errorBody(t, w.Body.Bytes())
		if w.Code != tc.status || code != tc.code || (tc.detail != "" && details[tc.detail] == nil) {
			t.Fatalf("%s 跨进程后 = %d %s", tc.code, w.Code, w.Body.String())
		}
	}
	orders.with(func() { orders.placeErr = errs.IdempotencyInFlight })
	for range 2 {
		w := h.do("POST", "/orders", "place-busy", map[string]string{"checkout_session_id": "CK1", "version": "v1"})
		if code, _, retryable := errorBody(t, w.Body.Bytes()); w.Code != 409 || code != "IDEMPOTENCY_IN_PROGRESS" || !retryable {
			t.Fatalf("处理中应 409 且可重试（不被幂等层缓存）: %d %s", w.Code, w.Body.String())
		}
	}
}

// 网关超时：返回 504 结果未知，order 处理器按传过去的截止时间被取消；期间按请求号查询为处理中。
func TestKitexPlaceOrderTimeoutCancelsServer(t *testing.T) {
	h, orders := newKitexTradeHarness(t)
	start := time.Now()
	w := h.do("POST", "/orders", "place-slow", map[string]string{"checkout_session_id": "CK1", "version": "slow"})
	if code, _, _ := errorBody(t, w.Body.Bytes()); w.Code != 504 || code != "OUTCOME_UNKNOWN" || time.Since(start) > rpcTimeout+2*time.Second {
		t.Fatalf("超时 = %d %s，耗时 %v", w.Code, w.Body.String(), time.Since(start))
	}
	select {
	case cause := <-orders.canceled:
		if cause != context.DeadlineExceeded {
			t.Fatalf("order 处理器取消原因 = %v", cause)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("order 处理器没有随网关超时取消")
	}
	if found := h.do("GET", "/orders/by-request/place-slow", "", nil); found.Body.String() != `{"status":"processing"}` {
		t.Fatalf("结果未知期间查询 = %s", found.Body.String())
	}
}

// 订单路径跨进程：店铺冻结用快照店名兜底；确认收货、催发货、删除、支付状态与全部下架的再来一单；他人的单据一律 404。
func TestKitexOrderPathsAndOwnership(t *testing.T) {
	h, orders := newKitexTradeHarness(t)
	orders.with(func() {
		orders.detail = detailFixture("shipped", time.Now())
		orders.detail.Summary.CompletedAtMs = nil
	})
	w := h.do("POST", "/orders/O1/confirm-receipt", "confirm-1", nil)
	body := decodeMap(t, w.Body.Bytes())
	var confirmed int
	orders.with(func() { confirmed = len(orders.confirmed) })
	if w.Code != 200 || body["status"] != "completed" || body["shop"].(map[string]any)["name"] != "快照店名" || confirmed != 1 {
		t.Fatalf("确认收货 = %d %s", w.Code, w.Body.String())
	}
	again := h.do("POST", "/orders/O1/confirm-receipt", "confirm-2", nil)
	if _, details, _ := errorBody(t, again.Body.Bytes()); again.Code != 409 || details["current_status"] != "completed" {
		t.Fatalf("重复确认收货 = %d %s", again.Code, again.Body.String())
	}
	if w := h.do("POST", "/orders/O1/remind-ship", "remind-1", nil); w.Code != 200 || w.Body.String() != `{"reminded":true}` {
		t.Fatalf("催发货 = %d %s", w.Code, w.Body.String())
	}
	w = h.do("POST", "/orders/O1/remind-ship", "remind-2", nil)
	if code, details, _ := errorBody(t, w.Body.Bytes()); w.Code != 422 || code != "REMIND_TOO_FREQUENT" || details["next_at_ms"] != float64(1_800_000_000_000) {
		t.Fatalf("频繁催发货 = %d %s", w.Code, w.Body.String())
	}
	w = h.do("DELETE", "/orders/O1", "delete-1", nil)
	var deleted []string
	orders.with(func() { deleted = append(deleted, orders.deleted...) })
	if w.Code != 204 || len(deleted) != 1 || deleted[0] != "O1" {
		t.Fatalf("删除订单 = %d %v", w.Code, deleted)
	}

	orders.with(func() {
		orders.trade = &order.TradeView{TradeNo: "T1", Status: "paid", PayCents: 8900, PayDeadlineMs: time.Now().Add(time.Minute).UnixMilli(), Orders: []*order.TradeOrder{{OrderNo: "O1"}}}
	})
	if status := decodeMap(t, h.do("GET", "/trades/T1/payment-status", "", nil).Body.Bytes()); status["status"] != "succeeded" || status["first_order_no"] != "O1" {
		t.Fatalf("已支付状态 = %v", status)
	}
	orders.with(func() { orders.trade.Status = "closed" })
	if status := decodeMap(t, h.do("GET", "/trades/T1/payment-status", "", nil).Body.Bytes()); status["status"] != "closed" {
		t.Fatalf("已关闭状态 = %v", status)
	}

	h.carts.lines = []*cart.CartLine{{SkuId: 30, Quantity: 2, Selected: true, Valid: true}}
	orders.with(func() {
		orders.rebuy = &order.RebuyResp{Items: []*order.RebuyItem{{SkuId: 9, Quantity: 1, Title: "降噪耳机"}, {SkuId: 12, Quantity: 1, Title: "停售杯子"}}}
	})
	w = h.do("POST", "/orders/O1/rebuy", "rebuy-all-gone", nil)
	body = decodeMap(t, w.Body.Bytes())
	added, _ := json.Marshal(body["added"])
	skipped, _ := json.Marshal(body["skipped"])
	if w.Code != 200 || string(added) != `[]` || string(skipped) != `["降噪耳机","停售杯子"]` || body["count"] != float64(2) || len(h.carts.added) != 0 {
		t.Fatalf("全部下架的再来一单 = %d %s", w.Code, w.Body.String())
	}

	h.as(43)
	for _, path := range []string{"/trades/T1/cashier", "/trades/T1/payment-status", "/orders/O1", "/checkout/sessions/CK1"} {
		w := h.do("GET", path, "", nil)
		if code, _, _ := errorBody(t, w.Body.Bytes()); w.Code != 404 || code != "NOT_FOUND" {
			t.Fatalf("他人的 %s = %d %s", path, w.Code, w.Body.String())
		}
	}
	if w := h.do("POST", "/orders/O1/confirm-receipt", "confirm-other", nil); w.Code != 404 {
		t.Fatalf("他人确认收货 = %d %s", w.Code, w.Body.String())
	}
}
