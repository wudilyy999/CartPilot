package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/api/gen/cart/cartservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/kitex/client/callopt"
	"github.com/cloudwego/kitex/pkg/kerrors"
)

// mockCarts 以内存行模拟 cart 服务，记录每类写请求。
type mockCarts struct {
	cartservice.Client
	addErr      error
	added       []*cart.AddReq
	lines       []*cart.CartLine
	setQty      []*cart.SetQtyReq
	selects     []*cart.SelectReq
	changes     []*cart.ChangeSkuReq
	changeMoves bool // 为 true 时 ChangeSku 像 cart 服务一样删除旧行并新增目标行（目标行原本不存在）
	removals    []*cart.RemoveReq
	validity    []*cart.ValidityReq
	cleared     int
}

func (client *mockCarts) line(sku int64) *cart.CartLine {
	for _, line := range client.lines {
		if line.GetSkuId() == sku {
			return line
		}
	}
	return nil
}

func (client *mockCarts) Add(ctx context.Context, req *cart.AddReq, options ...callopt.Option) (*cart.AddResp, error) {
	client.added = append(client.added, req)
	if client.addErr != nil {
		return nil, client.addErr
	}
	it := req.GetItem()
	line := client.line(it.GetSkuId())
	if line == nil {
		line = &cart.CartLine{SkuId: it.GetSkuId(), SpuId: it.GetSpuId(), ShopId: it.GetShopId(), PriceAtAddCents: it.GetPriceCents(), Selected: true, Valid: true}
		client.lines = append(client.lines, line)
	}
	wanted := line.Quantity + it.GetQuantity()
	line.Quantity = min(wanted, it.GetPurchaseLimit())
	return &cart.AddResp{Quantity: line.Quantity, Count: line.Quantity, Capped: line.Quantity < wanted}, nil
}

func (client *mockCarts) Count(ctx context.Context, req *cart.ByUserReq, options ...callopt.Option) (*cart.CountResp, error) {
	var n int32
	for _, line := range client.lines {
		n += line.GetQuantity()
	}
	return &cart.CountResp{Count: n}, nil
}

func (client *mockCarts) GetCart(ctx context.Context, req *cart.ByUserReq, options ...callopt.Option) (*cart.CartResp, error) {
	return &cart.CartResp{Items: client.lines}, nil
}

func (client *mockCarts) SetQuantity(ctx context.Context, req *cart.SetQtyReq, options ...callopt.Option) (*cart.Empty, error) {
	client.setQty = append(client.setQty, req)
	client.line(req.GetSkuId()).Quantity = req.GetQuantity()
	return &cart.Empty{}, nil
}

func (client *mockCarts) Select(ctx context.Context, req *cart.SelectReq, options ...callopt.Option) (*cart.Empty, error) {
	client.selects = append(client.selects, req)
	return &cart.Empty{}, nil
}

func (client *mockCarts) ChangeSku(ctx context.Context, req *cart.ChangeSkuReq, options ...callopt.Option) (*cart.ChangeSkuResp, error) {
	client.changes = append(client.changes, req)
	if client.changeMoves {
		from, it := client.line(req.GetFromSkuId()), req.GetItem()
		client.lines = slices.DeleteFunc(client.lines, func(line *cart.CartLine) bool { return line == from })
		client.lines = append(client.lines, &cart.CartLine{SkuId: it.GetSkuId(), SpuId: it.GetSpuId(), ShopId: it.GetShopId(), Quantity: it.GetQuantity(), PriceAtAddCents: it.GetPriceCents(), Selected: from.GetSelected(), Valid: true})
	}
	return &cart.ChangeSkuResp{Quantity: req.GetItem().GetQuantity()}, nil
}

func (client *mockCarts) Remove(ctx context.Context, req *cart.RemoveReq, options ...callopt.Option) (*cart.Empty, error) {
	client.removals = append(client.removals, req)
	return &cart.Empty{}, nil
}

func (client *mockCarts) SetValidity(ctx context.Context, req *cart.ValidityReq, options ...callopt.Option) (*cart.Empty, error) {
	client.validity = append(client.validity, req)
	for _, sku := range req.GetSkuIds() {
		client.line(sku).Valid = req.GetValid()
	}
	return &cart.Empty{}, nil
}

func (client *mockCarts) ClearInvalid(ctx context.Context, req *cart.ByUserReq, options ...callopt.Option) (*cart.Empty, error) {
	client.cleared++
	kept := client.lines[:0]
	for _, line := range client.lines {
		if line.GetValid() {
			kept = append(kept, line)
		}
	}
	client.lines = kept
	return &cart.Empty{}, nil
}

// mockStocks 模拟 inventory 可售数；未列出的 SKU 视为没有库存行。
type mockStocks struct {
	inventoryservice.Client
	available  map[int64]int32
	restock    []int64
	subscribed []*inventory.SubscribeReq
}

func (client *mockStocks) GetStock(ctx context.Context, req *inventory.ListSkusReq, options ...callopt.Option) (*inventory.GetStockResp, error) {
	items := []*inventory.StockView{}
	for _, sku := range req.GetSkuIds() {
		if n, ok := client.available[sku]; ok {
			state := "in_stock"
			if n <= 0 {
				state = "out"
			}
			items = append(items, &inventory.StockView{SkuId: sku, Available: n, StockState: state})
		}
	}
	return &inventory.GetStockResp{Items: items}, nil
}

type cartHarness struct {
	t        *testing.T
	signer   *auth.Signer
	state    *appState
	carts    *mockCarts
	products *mockProducts
	stocks   *mockStocks
	header   ut.Header
}

func newCartHarness(t *testing.T) *cartHarness {
	t.Helper()
	rdb, prefix := testkit.Redis(t)
	_, _, signer, verifier := generateKeys(t)
	products := &mockProducts{}
	state := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, &mockUsers{}, products)
	h := &cartHarness{t: t, signer: signer, state: state, carts: &mockCarts{}, products: products, stocks: &mockStocks{available: map[int64]int32{9: 100, 10: 100}}}
	state.carts, state.stocks = h.carts, h.stocks
	sid, _, err := state.sessions.Create(context.Background(), 42, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	h.header = ut.Header{Key: "Authorization", Value: "Bearer " + accessToken(t, signer, 42, sid)}
	return h
}

// as 切换为另一个买家的登录态，用于越权用例。
func (h *cartHarness) as(uid int64) {
	h.t.Helper()
	sid, _, err := h.state.sessions.Create(context.Background(), uid, "test", "127.0.0.1")
	if err != nil {
		h.t.Fatal(err)
	}
	h.header = ut.Header{Key: "Authorization", Value: "Bearer " + accessToken(h.t, h.signer, uid, sid)}
}

func (h *cartHarness) do(method, path, key string, body any, extra ...ut.Header) *ut.ResponseRecorder {
	h.t.Helper()
	headers := append([]ut.Header{h.header, {Key: "Content-Type", Value: "application/json"}}, extra...)
	if key != "" {
		headers = append(headers, ut.Header{Key: "Idempotency-Key", Value: key})
	}
	var payload *ut.Body
	if body != nil {
		payload = jsonBody(h.t, body)
	}
	return ut.PerformRequest(newTestApp(h.state).Engine, method, routePrefix+path, payload, headers...)
}

func decodeCart(t *testing.T, w *ut.ResponseRecorder) cartView {
	t.Helper()
	var view cartView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatalf("购物车视图解析失败: %v %s", err, w.Body.String())
	}
	return view
}

func TestCartUsesAuthenticatedBuyerAndAuthoritativePrice(t *testing.T) {
	h := newCartHarness(t)
	var first string
	for range 2 {
		response := h.do("POST", "/cart/items", "add-cart", map[string]any{"sku_id": "9", "quantity": 2, "user_id": "999", "price_cents": 1, "purchase_limit": 999})
		if response.Code != 201 {
			t.Fatalf("加购响应=%d %s", response.Code, response.Body.String())
		}
		if first == "" {
			first = response.Body.String()
		} else if response.Body.String() != first {
			t.Fatalf("重放响应不一致: %s / %s", first, response.Body.String())
		}
	}
	if first != `{"count":2,"quantity":2}` {
		t.Fatalf("加购响应体=%s", first)
	}
	if len(h.carts.added) != 1 {
		t.Fatalf("重试产生%d次加购", len(h.carts.added))
	}
	req := h.carts.added[0]
	if req.GetUserId() != 42 || req.GetItem().GetPriceCents() != 9900 || req.GetItem().GetPurchaseLimit() != 5 || req.GetItem().GetShopId() != 3 {
		t.Fatalf("信任了客户端伪造信息: %+v", req)
	}
	response := h.do("POST", "/cart/select", "empty-select", map[string]any{"sku_ids": []string{}, "selected": true})
	if response.Code != 400 {
		t.Fatalf("空列表不能扩大成全选: %d", response.Code)
	}
	response = ut.PerformRequest(newTestApp(h.state).Engine, "GET", routePrefix+"/cart/count", nil)
	if response.Code != 401 {
		t.Fatalf("未登录可读取购物车: %d", response.Code)
	}
}

// 超出限购按上限加入并给出说明（不再 422）；可售库存比限购小时以库存为上限；无库存与下架给出对应业务码。
func TestCartAddCapsAndRejectsUnavailable(t *testing.T) {
	h := newCartHarness(t)
	response := h.do("POST", "/cart/items", "over-limit", map[string]any{"sku_id": "9", "quantity": 6})
	if response.Code != 201 || response.Body.String() != `{"count":5,"notice":"最多可买 5 件，已按上限加入","quantity":5}` {
		t.Fatalf("超限购=%d %s", response.Code, response.Body.String())
	}
	h.stocks.available[10] = 2
	response = h.do("POST", "/cart/items", "low-stock", map[string]any{"sku_id": "10", "quantity": 3})
	if response.Code != 201 || h.carts.added[1].GetItem().GetPurchaseLimit() != 2 {
		t.Fatalf("库存上限=%d %s %+v", response.Code, response.Body.String(), h.carts.added)
	}
	h.stocks.available[11] = 0
	response = h.do("POST", "/cart/items", "sold-out", map[string]any{"sku_id": "11", "quantity": 1})
	if response.Code != 422 || !json.Valid(response.Body.Bytes()) || !containsAll(response.Body.String(), `"code":"INVENTORY_INSUFFICIENT"`, `"sku_ids":["11"]`) {
		t.Fatalf("无库存=%d %s", response.Code, response.Body.String())
	}
	h.products.missing = map[int64]bool{12: true}
	response = h.do("POST", "/cart/items", "off-shelf", map[string]any{"sku_id": "12", "quantity": 1})
	if response.Code != 422 || !containsAll(response.Body.String(), `"code":"ITEM_UNAVAILABLE"`) {
		t.Fatalf("下架=%d %s", response.Code, response.Body.String())
	}
	if len(h.carts.added) != 2 {
		t.Fatalf("不可售规格触达购物车服务: %d", len(h.carts.added))
	}
}

// GET /cart 按店铺分组、只合计勾选有效行，下架与无库存行进入失效区并回写 valid=0；清空失效真正删除这些行。
func TestCartViewAggregatesAndMarksInvalid(t *testing.T) {
	h := newCartHarness(t)
	h.carts.lines = []*cart.CartLine{
		{SkuId: 9, SpuId: 101, Quantity: 2, Selected: true, Valid: true, PriceAtAddCents: 10900},
		{SkuId: 10, SpuId: 101, Quantity: 1, Selected: false, Valid: true, PriceAtAddCents: 9900},
		{SkuId: 11, SpuId: 102, Quantity: 1, Selected: true, Valid: true, PriceAtAddCents: 500, Title: "旧标题"},
		{SkuId: 12, SpuId: 103, Quantity: 1, Selected: true, Valid: true, PriceAtAddCents: 700},
	}
	h.stocks.available[11] = 5
	h.stocks.available[12] = 0
	h.products.missing = map[int64]bool{11: true}
	response := h.do("GET", "/cart", "", nil)
	if response.Code != 200 {
		t.Fatalf("购物车=%d %s", response.Code, response.Body.String())
	}
	view := decodeCart(t, response)
	if len(view.Groups) != 1 || view.Groups[0].Shop.ID != "3" || view.Groups[0].Shop.Name != "旗舰店" || len(view.Groups[0].Lines) != 2 {
		t.Fatalf("分组=%+v", view.Groups)
	}
	first := view.Groups[0].Lines[0]
	if first.SkuID != "9" || first.PriceCents != 9900 || first.PriceChangedCents == nil || *first.PriceChangedCents != -1000 || first.SpecLabel != "黑" || first.MaxQuantity != 5 || !first.Selected {
		t.Fatalf("有效行=%+v", first)
	}
	if view.Summary.ItemsCents != 19800 || view.Summary.SelectedCount != 2 || view.Summary.PayableCents != 19800 {
		t.Fatalf("合计=%+v", view.Summary)
	}
	if len(view.Invalid) != 2 || view.Invalid[0].InvalidReason != "off_shelf" || view.Invalid[0].Title != "旧标题" || view.Invalid[1].InvalidReason != "out_of_stock" || view.Invalid[1].Selected {
		t.Fatalf("失效区=%+v", view.Invalid)
	}
	if len(h.carts.validity) != 1 || h.carts.validity[0].GetValid() || len(h.carts.validity[0].GetSkuIds()) != 2 {
		t.Fatalf("失效标记回写=%+v", h.carts.validity)
	}
	response = h.do("DELETE", "/cart/invalid", "clear", nil)
	view = decodeCart(t, response)
	if response.Code != 200 || h.carts.cleared != 1 || len(view.Invalid) != 0 || len(h.carts.lines) != 2 {
		t.Fatalf("清空失效=%d %+v 剩余 %d 行", response.Code, view, len(h.carts.lines))
	}
	h.stocks.available[12] = 3
	h.carts.lines = append(h.carts.lines, &cart.CartLine{SkuId: 12, SpuId: 103, Quantity: 1, Selected: true, Valid: false})
	h.do("GET", "/cart", "", nil)
	if last := h.carts.validity[len(h.carts.validity)-1]; !last.GetValid() || last.GetSkuIds()[0] != 12 {
		t.Fatalf("恢复可售未回写: %+v", last)
	}
}

// PATCH 只给勾选、只给规格、空体或数量 0 时都不能删除该行；成功时返回完整购物车视图与说明。
func TestCartPatchNeverDeletesLine(t *testing.T) {
	h := newCartHarness(t)
	h.carts.lines = []*cart.CartLine{{SkuId: 9, SpuId: 101, Quantity: 3, Selected: true, Valid: true}}
	patch := func(key string, body map[string]any) *ut.ResponseRecorder {
		return h.do("PATCH", "/cart/items/9", key, body)
	}
	for key, body := range map[string]map[string]any{"empty": {}, "zero": {"quantity": 0}, "negative": {"quantity": -1}} {
		if response := patch(key, body); response.Code != 400 {
			t.Fatalf("%s 应为 400: %d", key, response.Code)
		}
	}
	if len(h.carts.setQty)+len(h.carts.selects)+len(h.carts.changes)+len(h.carts.removals) != 0 {
		t.Fatalf("非法请求触达购物车服务")
	}
	response := patch("select", map[string]any{"selected": false})
	if response.Code != 200 || len(decodeCart(t, response).Groups) != 1 {
		t.Fatalf("勾选=%d %s", response.Code, response.Body.String())
	}
	if len(h.carts.selects) != 1 || h.carts.selects[0].GetSelected() || len(h.carts.selects[0].GetSkuIds()) != 1 || h.carts.selects[0].GetSkuIds()[0] != 9 || h.carts.selects[0].GetUserId() != 42 || len(h.carts.setQty) != 0 {
		t.Fatalf("勾选请求=%+v 改量=%+v", h.carts.selects, h.carts.setQty)
	}
	response = patch("spec", map[string]any{"sku_id": "10"})
	if response.Code != 200 || decodeCart(t, response).Notice != "已更换规格" {
		t.Fatalf("换规格=%d %s", response.Code, response.Body.String())
	}
	if len(h.carts.changes) != 1 || h.carts.changes[0].GetFromSkuId() != 9 || h.carts.changes[0].GetItem().GetSkuId() != 10 || h.carts.changes[0].GetItem().GetQuantity() != 3 || h.carts.changes[0].GetItem().GetPriceCents() != 9900 {
		t.Fatalf("换规格请求=%+v", h.carts.changes)
	}
	if response := patch("spec-qty", map[string]any{"sku_id": "10", "quantity": 2}); response.Code != 200 || h.carts.changes[1].GetItem().GetQuantity() != 2 {
		t.Fatalf("换规格带数量=%d %+v", response.Code, h.carts.changes)
	}
	response = patch("qty", map[string]any{"quantity": 7})
	if response.Code != 200 || len(h.carts.setQty) != 1 || h.carts.setQty[0].GetQuantity() != 5 || decodeCart(t, response).Notice != "「降噪耳机」最多可买 5 件，已调整为 5 件" {
		t.Fatalf("改量=%d %s %+v", response.Code, response.Body.String(), h.carts.setQty)
	}
	if len(h.carts.removals) != 0 || h.carts.line(9) == nil {
		t.Fatalf("PATCH 触发删除: %+v", h.carts.removals)
	}
}

// 非法店铺 ID 的提示应说明店铺不合法，而不是误报“店铺与商品筛选不能同时指定”。
func TestCartSelectShopValidation(t *testing.T) {
	h := newCartHarness(t)
	response := h.do("POST", "/cart/select", "bad-shop", map[string]any{"shop_id": "abc", "selected": true})
	if response.Code != 400 || !containsAll(response.Body.String(), "店铺ID不合法") {
		t.Fatalf("非法店铺=%d %s", response.Code, response.Body.String())
	}
	response = h.do("POST", "/cart/select", "both", map[string]any{"shop_id": "3", "sku_ids": []string{"9"}, "selected": true})
	if response.Code != 400 || !containsAll(response.Body.String(), "不能同时指定") {
		t.Fatalf("同时指定=%d %s", response.Code, response.Body.String())
	}
	response = h.do("POST", "/cart/select", "shop", map[string]any{"shop_id": "3", "selected": false})
	if response.Code != 200 || h.carts.selects[0].GetShopId() != 3 {
		t.Fatalf("店铺全选=%d %+v", response.Code, h.carts.selects)
	}
}

func containsAll(body string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(body, part) {
			return false
		}
	}
	return true
}

// 下游超时：504 OUTCOME_UNKNOWN 且带 request_id；不释放幂等键，同键立即重试得到 409 处理中，不会重复加购。
func TestCartDownstreamTimeoutKeepsIdempotencyKey(t *testing.T) {
	h := newCartHarness(t)
	for name, cause := range map[string]error{"kitex": kerrors.ErrRPCTimeout.WithCause(context.DeadlineExceeded), "context": context.DeadlineExceeded} {
		t.Run(name, func(t *testing.T) {
			h.carts.addErr = cause
			h.carts.added = nil
			key := "timeout-" + name
			response := h.do("POST", "/cart/items", key, map[string]any{"sku_id": "9", "quantity": 1})
			if response.Code != 504 || !containsAll(response.Body.String(), `"code":"OUTCOME_UNKNOWN"`, `"retryable":true`, `"request_id":"`) {
				t.Fatalf("超时=%d %s", response.Code, response.Body.String())
			}
			if response.Header().Get("X-Request-Id") == "" || !strings.Contains(response.Body.String(), response.Header().Get("X-Request-Id")) {
				t.Fatalf("错误体 request_id 与响应头不一致: %s / %s", response.Body.String(), response.Header().Get("X-Request-Id"))
			}
			h.carts.addErr = nil
			retry := h.do("POST", "/cart/items", key, map[string]any{"sku_id": "9", "quantity": 1})
			if retry.Code != 409 || !containsAll(retry.Body.String(), "IDEMPOTENCY_IN_PROGRESS") || len(h.carts.added) != 1 {
				t.Fatalf("超时后同键重试=%d %s 加购次数=%d", retry.Code, retry.Body.String(), len(h.carts.added))
			}
		})
	}
}

// 可重试错误（如购物车锁忙）不缓存：同键重试会重新执行并拿到成功结果。
func TestCartRetryableFailureNotCached(t *testing.T) {
	h := newCartHarness(t)
	h.carts.addErr = &errs.Error{Status: 409, Code: "CART_BUSY", Message: "购物车正在处理中，请稍后重试", Retryable: true}
	if response := h.do("POST", "/cart/items", "busy", map[string]any{"sku_id": "9", "quantity": 1}); response.Code != 409 || !containsAll(response.Body.String(), "CART_BUSY") {
		t.Fatalf("锁忙=%d %s", response.Code, response.Body.String())
	}
	h.carts.addErr = nil
	if response := h.do("POST", "/cart/items", "busy", map[string]any{"sku_id": "9", "quantity": 1}); response.Code != 201 || len(h.carts.added) != 2 {
		t.Fatalf("同键重试=%d %s 调用 %d 次", response.Code, response.Body.String(), len(h.carts.added))
	}
}

// 购物车上限 120 行，product.GetSkus 一次只收 100 个：101 行时读购物车与返回整车视图的写接口都要成功。
func TestCartOver100Lines(t *testing.T) {
	h := newCartHarness(t)
	for sku := int64(1000); sku <= 1100; sku++ {
		h.carts.lines = append(h.carts.lines, &cart.CartLine{SkuId: sku, SpuId: 101, Quantity: 1, Selected: true, Valid: true, PriceAtAddCents: 9900})
		h.stocks.available[sku] = 10
	}
	response := h.do("GET", "/cart", "", nil)
	if response.Code != 200 {
		t.Fatalf("101 行购物车=%d %s", response.Code, response.Body.String())
	}
	if view := decodeCart(t, response); len(view.Groups) != 1 || len(view.Groups[0].Lines) != 101 || len(view.Invalid) != 0 || view.Summary.SelectedCount != 101 {
		t.Fatalf("101 行视图: %d 组 失效 %d 件数 %d", len(view.Groups), len(view.Invalid), view.Summary.SelectedCount)
	}
	response = h.do("POST", "/cart/select", "select-101", map[string]any{"selected": false})
	if response.Code != 200 {
		t.Fatalf("101 行全不选=%d %s", response.Code, response.Body.String())
	}
	if response = h.do("DELETE", "/cart/invalid", "clear-101", nil); response.Code != 200 {
		t.Fatalf("101 行清空失效=%d %s", response.Code, response.Body.String())
	}
}

// 写入已提交、随后读购物车视图失败：这次失败不是写操作的确定结果，不能被幂等层缓存；同键重试只重新读视图，不再执行勾选。
func TestCartReadFailureAfterWriteNotCached(t *testing.T) {
	h := newCartHarness(t)
	h.carts.lines = []*cart.CartLine{{SkuId: 9, SpuId: 101, Quantity: 1, Selected: true, Valid: true}}
	h.products.skusErr = errs.Invalid("模拟读取失败")
	body := map[string]any{"sku_ids": []string{"9"}, "selected": false}
	if response := h.do("POST", "/cart/select", "select-read-fail", body); response.Code != 400 || len(h.carts.selects) != 1 {
		t.Fatalf("读失败=%d %s 勾选次数=%d", response.Code, response.Body.String(), len(h.carts.selects))
	}
	h.products.skusErr = nil
	response := h.do("POST", "/cart/select", "select-read-fail", body)
	if response.Code != 200 || len(decodeCart(t, response).Groups) != 1 || len(h.carts.selects) != 1 {
		t.Fatalf("同键重试=%d %s 勾选次数=%d", response.Code, response.Body.String(), len(h.carts.selects))
	}
}

// 写入已提交、读视图失败（5xx）后，前端用同一个键自动重试：重试只重新读视图并带回当时的说明，不再执行写入、不再检查可售。
// 换规格不能因旧行已删除得到 CART_LINE_NOT_FOUND，改数量不能因期间售罄得到 INVENTORY_INSUFFICIENT；这类 422 会被缓存 24 小时。
func TestCartWriteReplayAfterReadFailure(t *testing.T) {
	readFail := errors.New("模拟 product 不可用")
	t.Run("换规格", func(t *testing.T) {
		h := newCartHarness(t)
		h.carts.changeMoves = true
		h.carts.lines = []*cart.CartLine{{SkuId: 9, SpuId: 101, Quantity: 2, Selected: true, Valid: true}}
		h.products.skusErr = readFail
		body := map[string]any{"sku_id": "10"}
		if response := h.do("PATCH", "/cart/items/9", "spec-replay", body); response.Code != 500 || len(h.carts.changes) != 1 {
			t.Fatalf("读视图失败=%d %s 换规格次数=%d", response.Code, response.Body.String(), len(h.carts.changes))
		}
		h.products.skusErr = nil
		for attempt := range 2 { // 第 2 次命中已保存的结果
			response := h.do("PATCH", "/cart/items/9", "spec-replay", body)
			view := decodeCart(t, response)
			if response.Code != 200 || view.Notice != "已更换规格" || len(view.Groups) != 1 || view.Groups[0].Lines[0].SkuID != "10" || view.Groups[0].Lines[0].Quantity != 2 || len(h.carts.changes) != 1 {
				t.Fatalf("第 %d 次同键重试=%d %s 换规格次数=%d", attempt+1, response.Code, response.Body.String(), len(h.carts.changes))
			}
		}
	})
	t.Run("改数量", func(t *testing.T) {
		h := newCartHarness(t)
		h.carts.lines = []*cart.CartLine{{SkuId: 9, SpuId: 101, Quantity: 1, Selected: true, Valid: true}}
		h.products.skusErr = readFail
		body := map[string]any{"quantity": 7}
		if response := h.do("PATCH", "/cart/items/9", "qty-replay", body); response.Code != 500 || len(h.carts.setQty) != 1 {
			t.Fatalf("读视图失败=%d %s 改量次数=%d", response.Code, response.Body.String(), len(h.carts.setQty))
		}
		// 重试前该规格售罄：改量已经生效，视图如实把这一行列入失效区，并带回当时的调整说明。
		h.products.skusErr = nil
		h.stocks.available[9] = 0
		response := h.do("PATCH", "/cart/items/9", "qty-replay", body)
		view := decodeCart(t, response)
		if response.Code != 200 || view.Notice != "「降噪耳机」最多可买 5 件，已调整为 5 件" || len(view.Invalid) != 1 || view.Invalid[0].Quantity != 5 || len(h.carts.setQty) != 1 {
			t.Fatalf("同键重试=%d %s 改量次数=%d", response.Code, response.Body.String(), len(h.carts.setQty))
		}
	})
}

// 领域写入成功、视图超时后，即使原请求已取消，同键重试也只能继续生成响应。
func TestCartReplayAfterCanceledRequest(t *testing.T) {
	h := newCartHarness(t)
	h.carts.lines = []*cart.CartLine{{SkuId: 9, SpuId: 101, Quantity: 1, Selected: true, Valid: true}}
	h.products.skusErr = context.DeadlineExceeded
	const key = "select-canceled"
	body := map[string]any{"selected": false}
	req := app.NewContext(0)
	req.Request.Header.SetMethod("POST")
	req.Request.SetRequestURI(routePrefix + "/cart/select")
	req.Request.Header.Set("Content-Type", "application/json")
	req.Request.Header.Set("Idempotency-Key", key)
	req.Request.SetBodyString(`{"selected":false}`)
	req.Set(identityKey, identity{uid: 42})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	write := h.state.cartWrite(h.state.selectCartItems)
	h.state.withIdempotency(userSubject, func(ctx context.Context, req *app.RequestContext) {
		write(ctx, req)
		cancel()
	})(ctx, req)
	if req.Response.StatusCode() != 504 || len(h.carts.selects) != 1 {
		t.Fatalf("首次请求=%d %s，勾选次数=%d", req.Response.StatusCode(), req.Response.Body(), len(h.carts.selects))
	}

	if w := h.do("POST", "/cart/select", key, body); w.Code != 504 || len(h.carts.selects) != 1 {
		t.Fatalf("视图仍失败时重试=%d %s，勾选次数=%d", w.Code, w.Body.String(), len(h.carts.selects))
	}
	h.products.skusErr = nil
	w := h.do("POST", "/cart/select", key, body)
	if w.Code != 200 || len(decodeCart(t, w).Groups) != 1 || len(h.carts.selects) != 1 {
		t.Fatalf("视图恢复后重试=%d %s，勾选次数=%d", w.Code, w.Body.String(), len(h.carts.selects))
	}
}
