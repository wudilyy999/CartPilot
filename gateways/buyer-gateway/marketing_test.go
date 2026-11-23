package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/marketingservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// mockPromos 模拟 marketing 服务：记录请求，按字段返回固定结果。
type mockPromos struct {
	marketingservice.Client
	available    *marketing.ListAvailableResp
	availErr     error
	availReqs    []*marketing.ListAvailableReq
	claims       []*marketing.ClaimReq
	claimErr     error
	mine         *marketing.ListMineResp
	mineReqs     []*marketing.ListMineReq
	sessions     []*marketing.FlashSession
	activities   map[int64][]*marketing.FlashActivity
	flashErr     error
	sessionCalls int
	myReqs       []*marketing.MyFlashReservationsReq
	reservations []*marketing.MyFlashReservation
	tokenReqs    []*marketing.FlashTokenReq
	tokenErr     error
	reserveReqs  []*marketing.FlashReserveReq
	reserveErr   error
	getReqs      []*marketing.FlashReservationReq
	reservation  *marketing.FlashReservation
	getErr       error
}

func (m *mockPromos) ListAvailable(_ context.Context, req *marketing.ListAvailableReq, _ ...callopt.Option) (*marketing.ListAvailableResp, error) {
	m.availReqs = append(m.availReqs, req)
	if m.availErr != nil {
		return nil, m.availErr
	}
	if m.available == nil {
		return &marketing.ListAvailableResp{Items: []*marketing.AvailableTemplate{}}, nil
	}
	return m.available, nil
}

func (m *mockPromos) Claim(_ context.Context, req *marketing.ClaimReq, _ ...callopt.Option) (*marketing.ClaimResp, error) {
	m.claims = append(m.claims, req)
	if m.claimErr != nil {
		return nil, m.claimErr
	}
	tpl := m.available.GetItems()[0].GetTemplate()
	return &marketing.ClaimResp{UserCouponId: 900, Coupon: &marketing.MyCoupon{
		Coupon:   &marketing.UserCoupon{Id: 900, TemplateId: tpl.GetId(), Status: "unused", ExpiresAtMs: tpl.GetInput().GetValidToMs()},
		Template: tpl, Mine: 1,
	}}, nil
}

func (m *mockPromos) ListMine(_ context.Context, req *marketing.ListMineReq, _ ...callopt.Option) (*marketing.ListMineResp, error) {
	m.mineReqs = append(m.mineReqs, req)
	return m.mine, nil
}

func (m *mockPromos) ListFlashSessions(context.Context, *marketing.Empty, ...callopt.Option) (*marketing.FlashSessions, error) {
	m.sessionCalls++
	if m.flashErr != nil {
		return nil, m.flashErr
	}
	return &marketing.FlashSessions{Items: m.sessions}, nil
}

func (m *mockPromos) ListFlashActivities(_ context.Context, req *marketing.ByIdReq, _ ...callopt.Option) (*marketing.FlashActivities, error) {
	if m.flashErr != nil {
		return nil, m.flashErr
	}
	return &marketing.FlashActivities{Items: m.activities[req.GetId()]}, nil
}

func (m *mockPromos) ListMyFlashReservations(_ context.Context, req *marketing.MyFlashReservationsReq, _ ...callopt.Option) (*marketing.MyFlashReservations, error) {
	m.myReqs = append(m.myReqs, req)
	return &marketing.MyFlashReservations{Items: m.reservations}, nil
}

func (m *mockPromos) IssueFlashToken(_ context.Context, req *marketing.FlashTokenReq, _ ...callopt.Option) (*marketing.FlashToken, error) {
	m.tokenReqs = append(m.tokenReqs, req)
	if m.tokenErr != nil {
		return nil, m.tokenErr
	}
	return &marketing.FlashToken{Token: strings.Repeat("a", 64), ExpiresAtMs: 1_800_000_030_000}, nil
}

func (m *mockPromos) ReserveFlash(_ context.Context, req *marketing.FlashReserveReq, _ ...callopt.Option) (*marketing.FlashReservation, error) {
	m.reserveReqs = append(m.reserveReqs, req)
	if m.reserveErr != nil {
		return nil, m.reserveErr
	}
	return &marketing.FlashReservation{ReservationId: req.GetToken(), Status: "queued"}, nil
}

func (m *mockPromos) GetFlashReservation(_ context.Context, req *marketing.FlashReservationReq, _ ...callopt.Option) (*marketing.FlashReservation, error) {
	m.getReqs = append(m.getReqs, req)
	if m.getErr != nil {
		return nil, m.getErr
	}
	return m.reservation, nil
}

func (m *mockOrders) QuotePrice(_ context.Context, req *order.QuotePriceReq, _ ...callopt.Option) (*order.PriceBreakdown, error) {
	m.quoted = append(m.quoted, req)
	return &order.PriceBreakdown{ItemsCents: 19800, ShopDiscountCents: 1000, PlatformDiscountCents: 500, ShippingCents: 800, PayableCents: 19100}, nil
}

func (client *mockStocks) ListRestock(_ context.Context, req *inventory.ListRestockReq, _ ...callopt.Option) (*inventory.ListRestockResp, error) {
	return &inventory.ListRestockResp{SkuIds: client.restock}, nil
}

func (client *mockStocks) SubscribeRestock(_ context.Context, req *inventory.SubscribeReq, _ ...callopt.Option) (*inventory.Empty, error) {
	client.subscribed = append(client.subscribed, req)
	return &inventory.Empty{}, nil
}

// promoTemplates：平台满减券（发行 100 已领 25）与店铺 3 的 9.99 折券（已领完，当前用户领过 1 张）。
func promoTemplates() *marketing.ListAvailableResp {
	return &marketing.ListAvailableResp{Items: []*marketing.AvailableTemplate{
		{Template: &marketing.Template{Id: 11, Status: "active", Claimed: 25, Title: "满99减10", Input: &marketing.TemplateInput{
			Issuer: "platform", Type: "full_reduction", ThresholdCents: 9900, Value: 1000, Total: 100, PerUserLimit: 1, ValidToMs: 1_800_000_000_000}}},
		{Template: &marketing.Template{Id: 12, Status: "active", Claimed: 10, Title: "满200享9.99折", Input: &marketing.TemplateInput{
			Issuer: "shop", ShopId: 3, Type: "discount", ThresholdCents: 20000, Value: 999, MaxDiscountCents: 3000, Total: 10, PerUserLimit: 2, ValidToMs: 1_800_000_000_000}}, Mine: 1},
	}}
}

type promoHarness struct {
	*cartHarness
	promos *mockPromos
	orders *mockOrders
	users  *mockUsers
}

func newPromoHarness(t *testing.T) *promoHarness {
	h, orders, _ := newTradeHarness(t)
	promos := &mockPromos{available: promoTemplates()}
	users := &mockUsers{}
	h.state.promos, h.state.users = promos, users
	h.state.merchants = &shopLogoMerchant{}
	return &promoHarness{cartHarness: h, promos: promos, orders: orders, users: users}
}

// anon 以未登录身份请求公开接口。
func (h *promoHarness) anon(path string) *ut.ResponseRecorder {
	h.t.Helper()
	return ut.PerformRequest(newTestApp(h.state).Engine, "GET", routePrefix+path, nil)
}

func errorCode(t *testing.T, w *ut.ResponseRecorder) string {
	t.Helper()
	code, _ := decodeMap(t, w.Body.Bytes())["code"].(string)
	return code
}

func TestCouponTemplatesForProductAndCenter(t *testing.T) {
	h := newPromoHarness(t)
	w := h.anon("/coupons/available?spu_id=101")
	if w.Code != 200 {
		t.Fatalf("可领券 = %d %s", w.Code, w.Body.String())
	}
	req := h.promos.availReqs[0]
	if req.GetUserId() != 0 || req.GetShopId() != 3 || req.GetSpuId() != 101 || req.GetShopOnly() || req.GetLimit() != productCoupons {
		t.Fatalf("可领券请求 = %+v", req)
	}
	items := decodeMap(t, w.Body.Bytes())["items"].([]any)
	platform, shop := items[0].(map[string]any), items[1].(map[string]any)
	if platform["id"] != "11" || platform["issuer"] != "platform" || platform["value"] != 1000.0 || platform["remaining_ratio"] != 0.75 ||
		platform["claimed"] != 0.0 || platform["valid_to"] != "2027-01-15T08:00:00.000Z" || platform["shop_id"] != nil || platform["title"] != "满99减10" {
		t.Fatalf("平台券 = %+v", platform)
	}
	// 折扣券千分比转百分比；店铺券带店铺名；已领完剩余比例为 0。
	if shop["shop_id"] != "3" || shop["shop_name"] != "旗舰店" || shop["kind"] != "discount" || shop["value"] != 99.9 || shop["title"] != "满200享9.99折" ||
		shop["remaining_ratio"] != 0.0 || shop["claimed"] != 1.0 || shop["per_user_limit"] != 2.0 {
		t.Fatalf("店铺券 = %+v", shop)
	}
	if w := h.do("GET", "/coupons/available?shop_id=3", "", nil); w.Code != 200 || h.promos.availReqs[1].GetUserId() != 42 || h.promos.availReqs[1].GetShopId() != 3 {
		t.Fatalf("登录后按店铺取券 = %d %+v", w.Code, h.promos.availReqs[1])
	}
	for _, path := range []string{"/coupons/available", "/coupons/available?shop_id=x", "/coupons/available?spu_id=-1"} {
		if w := h.anon(path); w.Code != 400 {
			t.Fatalf("%s = %d", path, w.Code)
		}
	}

	h.promos.available.HasMore = true
	w = h.anon("/coupons/center")
	page := decodeMap(t, w.Body.Bytes())
	if w.Code != 200 || page["has_more"] != true || page["next_cursor"] != *pageCursor(couponPageSize) || len(page["items"].([]any)) != 2 {
		t.Fatalf("领券中心 = %d %s", w.Code, w.Body.String())
	}
	if req := h.promos.availReqs[2]; req.ShopId != nil || req.GetOffset() != 0 || req.GetLimit() != couponPageSize {
		t.Fatalf("领券中心请求 = %+v", req)
	}
	if w := h.anon("/coupons/center?cursor=" + page["next_cursor"].(string)); w.Code != 200 || h.promos.availReqs[3].GetOffset() != couponPageSize {
		t.Fatalf("第二页 = %d %+v", w.Code, h.promos.availReqs[3])
	}
	if w := h.anon("/coupons/center?cursor=%%%"); w.Code != 400 {
		t.Fatalf("非法游标 = %d", w.Code)
	}
}

func TestClaimCoupon(t *testing.T) {
	h := newPromoHarness(t)
	var first string
	for range 2 {
		w := h.do("POST", "/coupons/11/claims", "claim-11", nil)
		if w.Code != 201 {
			t.Fatalf("领券 = %d %s", w.Code, w.Body.String())
		}
		if first == "" {
			first = w.Body.String()
		} else if w.Body.String() != first {
			t.Fatalf("重放响应不一致: %s / %s", first, w.Body.String())
		}
	}
	if len(h.promos.claims) != 1 {
		t.Fatalf("同一请求号领了 %d 次", len(h.promos.claims))
	}
	if req := h.promos.claims[0]; req.GetUserId() != 42 || req.GetTemplateId() != 11 || req.GetIdempotencyKey() != "claim-11" {
		t.Fatalf("领券请求 = %+v", req)
	}
	got := decodeMap(t, []byte(first))
	tpl := got["template"].(map[string]any)
	if got["id"] != "900" || got["status"] != "unused" || got["expires_at"] != "2027-01-15T08:00:00.000Z" || tpl["id"] != "11" || tpl["claimed"] != 1.0 {
		t.Fatalf("领券结果 = %+v", got)
	}
	h.promos.claimErr = errs.Business("COUPON_LIMIT_REACHED", "已达限领")
	w := h.do("POST", "/coupons/11/claims", "claim-again", nil)
	if w.Code != 422 || errorCode(t, w) != "COUPON_LIMIT_REACHED" || !strings.Contains(w.Body.String(), "已经领过这张券了") {
		t.Fatalf("限领 = %d %s", w.Code, w.Body.String())
	}
	if w := h.do("POST", "/coupons/11/claims", strings.Repeat("k", 65), nil); w.Code != 400 {
		t.Fatalf("超长请求号 = %d", w.Code)
	}
	if w := h.do("POST", "/coupons/x/claims", "claim-x", nil); w.Code != 404 {
		t.Fatalf("非法券 = %d", w.Code)
	}
	if w := ut.PerformRequest(newTestApp(h.state).Engine, "POST", routePrefix+"/coupons/11/claims", nil, ut.Header{Key: "Idempotency-Key", Value: "anon"}); w.Code != 401 {
		t.Fatalf("未登录领券 = %d", w.Code)
	}
}

func TestMyCouponsGroupsAndCursor(t *testing.T) {
	h := newPromoHarness(t)
	tpl := promoTemplates().GetItems()[1].GetTemplate()
	h.promos.mine = &marketing.ListMineResp{
		Items:   []*marketing.MyCoupon{{Coupon: &marketing.UserCoupon{Id: 77, TemplateId: 12, Status: "locked", ExpiresAtMs: 1_800_000_000_000}, Template: tpl, Mine: 2}},
		HasMore: true, NextCursor: new("77"), Counts: &marketing.CouponCounts{Unused: 3, Used: 1, Expired: 4},
	}
	w := h.do("GET", "/me/coupons", "", nil)
	page := decodeMap(t, w.Body.Bytes())
	if w.Code != 200 || page["next_cursor"] != "77" || page["has_more"] != true {
		t.Fatalf("我的券 = %d %s", w.Code, w.Body.String())
	}
	counts := page["counts"].(map[string]any)
	item := page["items"].([]any)[0].(map[string]any)
	if counts["unused"] != 3.0 || counts["used"] != 1.0 || counts["expired"] != 4.0 || item["id"] != "77" || item["status"] != "locked" ||
		item["template"].(map[string]any)["shop_name"] != "旗舰店" {
		t.Fatalf("我的券内容 = %+v", page)
	}
	if req := h.promos.mineReqs[0]; req.GetUserId() != 42 || req.GetStatus() != "unused" || req.Cursor != nil || req.GetLimit() != couponPageSize {
		t.Fatalf("默认分组请求 = %+v", req)
	}
	h.do("GET", "/me/coupons?status=expired&cursor=77", "", nil)
	if req := h.promos.mineReqs[1]; req.GetStatus() != "expired" || req.GetCursor() != "77" {
		t.Fatalf("翻页请求 = %+v", req)
	}
}

func TestQuotePrice(t *testing.T) {
	h := newPromoHarness(t)
	w := h.do("POST", "/pricing/quote", "quote-1", map[string]any{"items": []map[string]any{{"sku_id": "9", "quantity": 2}}})
	if w.Code != 200 {
		t.Fatalf("试算 = %d %s", w.Code, w.Body.String())
	}
	got := decodeMap(t, w.Body.Bytes())
	price := got["price"].(map[string]any)
	if got["after_coupon_cents"] != 18300.0 || price["payable_cents"] != 19100.0 || price["shipping_cents"] != 800.0 {
		t.Fatalf("试算结果 = %+v", got)
	}
	if req := h.orders.quoted[0]; req.GetBuyerId() != 42 || len(req.GetItems()) != 1 || req.GetItems()[0].GetSkuId() != 9 || req.GetItems()[0].GetQuantity() != 2 {
		t.Fatalf("试算请求 = %+v", req)
	}
	many := make([]map[string]any, 51)
	for i := range many {
		many[i] = map[string]any{"sku_id": "9", "quantity": 1}
	}
	for i, body := range []any{
		map[string]any{"items": []any{}},
		map[string]any{"items": many},
		map[string]any{"items": []map[string]any{{"sku_id": "9", "quantity": 100}}},
		map[string]any{"items": []map[string]any{{"sku_id": "x", "quantity": 1}}},
		map[string]any{"items": []map[string]any{{"sku_id": "9", "quantity": 0}}},
	} {
		if w := h.do("POST", "/pricing/quote", "quote-bad-"+string(rune('a'+i)), body); w.Code != 400 {
			t.Fatalf("第 %d 个非法试算 = %d %s", i, w.Code, w.Body.String())
		}
	}
	if len(h.orders.quoted) != 1 {
		t.Fatalf("非法请求不应调用 order：%d", len(h.orders.quoted))
	}
}

func TestRestockAlertAndProductExtras(t *testing.T) {
	h := newPromoHarness(t)
	h.stocks.available = map[int64]int32{9: 100, 10: 0}
	if w := h.do("PUT", "/me/restock-alerts/9", "restock-9", nil); w.Code != 422 || errorCode(t, w) != "IN_STOCK" {
		t.Fatalf("有货订阅 = %d %s", w.Code, w.Body.String())
	}
	if w := h.do("PUT", "/me/restock-alerts/10", "restock-10", nil); w.Code != 200 || w.Body.String() != `{"subscribed":true}` {
		t.Fatalf("缺货订阅 = %d %s", w.Code, w.Body.String())
	}
	if len(h.stocks.subscribed) != 1 || h.stocks.subscribed[0].GetUserId() != 42 || h.stocks.subscribed[0].GetSkuId() != 10 {
		t.Fatalf("订阅请求 = %+v", h.stocks.subscribed)
	}
	h.products.missing = map[int64]bool{13: true}
	if w := h.do("PUT", "/me/restock-alerts/13", "restock-13", nil); w.Code != 404 {
		t.Fatalf("不存在的规格 = %d", w.Code)
	}

	h.stocks.restock = []int64{9}
	w := h.do("GET", "/products/101", "", nil)
	detail := decodeMap(t, w.Body.Bytes())
	alerts := detail["restock_alerts"].([]any)
	if w.Code != 200 || len(alerts) != 1 || alerts[0] != "9" || len(detail["coupons"].([]any)) != 2 || detail["degraded"] != nil {
		t.Fatalf("商品详情 = %d %s", w.Code, w.Body.String())
	}
	if w := h.anon("/products/101"); len(decodeMap(t, w.Body.Bytes())["restock_alerts"].([]any)) != 0 {
		t.Fatalf("未登录不应返回订阅：%s", w.Body.String())
	}
	if w := h.do("GET", "/shops/3", "", nil); w.Code != 200 || len(decodeMap(t, w.Body.Bytes())["coupons"].([]any)) != 2 || !h.promos.availReqs[len(h.promos.availReqs)-1].GetShopOnly() {
		t.Fatalf("店铺页 = %d %s", w.Code, w.Body.String())
	}

	// 营销服务不可用：商品与店铺照常展示，券与秒杀块隐藏并标注降级。
	flashFixture(h)
	h.state.flash.board.Store(nil)
	h.promos.availErr, h.promos.flashErr = errs.Degraded("marketing"), errs.Degraded("flash")
	w = h.do("GET", "/products/101", "", nil)
	detail = decodeMap(t, w.Body.Bytes())
	degraded := detail["degraded"].([]any)
	if w.Code != 200 || len(detail["coupons"].([]any)) != 0 || detail["flash_sale"] != nil || len(degraded) != 2 || degraded[0] != "coupons" || degraded[1] != "flash" {
		t.Fatalf("降级商品详情 = %d %s", w.Code, w.Body.String())
	}
	if w := h.anon("/shops/3"); w.Code != 200 || decodeMap(t, w.Body.Bytes())["degraded"].([]any)[0] != "coupons" {
		t.Fatalf("降级店铺页 = %d %s", w.Code, w.Body.String())
	}
}

// flashFixture：进行中场次 1（活动 501：规格 9）与未开始场次 2（活动 502 的规格已下架、活动 503 已抢光）。
func flashFixture(h *promoHarness) (live, upcoming int64) {
	now := time.Now().UnixMilli()
	live, upcoming = now-10*60_000, now+60*60_000
	h.promos.sessions = []*marketing.FlashSession{
		{Id: 1, Input: &marketing.FlashSessionInput{StartAtMs: live, EndAtMs: now + 50*60_000}},
		{Id: 2, Input: &marketing.FlashSessionInput{StartAtMs: upcoming, EndAtMs: upcoming + 60*60_000}},
	}
	h.promos.activities = map[int64][]*marketing.FlashActivity{
		1: {{Id: 501, Status: "active", Budget: 99, Remaining: 33, Input: &marketing.FlashRegistration{SessionId: 1, SkuId: 9, ShopId: 3, FlashPriceCents: 4900, Total: 100, PerUserLimit: 1}}},
		2: {
			{Id: 502, Status: "approved", Budget: 10, Remaining: 10, Input: &marketing.FlashRegistration{SessionId: 2, SkuId: 13, FlashPriceCents: 100, Total: 10, PerUserLimit: 1}},
			{Id: 503, Status: "approved", Budget: 50, Remaining: 0, Input: &marketing.FlashRegistration{SessionId: 2, SkuId: 10, FlashPriceCents: 1900, Total: 50, PerUserLimit: 2}},
		},
	}
	h.products.missing = map[int64]bool{13: true}
	return live, upcoming
}

func TestFlashSalesBoard(t *testing.T) {
	h := newPromoHarness(t)
	live, upcoming := flashFixture(h)
	w := h.anon("/flash-sales")
	if w.Code != 200 {
		t.Fatalf("会场 = %d %s", w.Code, w.Body.String())
	}
	body := decodeMap(t, w.Body.Bytes())
	sessions := body["sessions"].([]any)
	first, second := sessions[0].(map[string]any), sessions[1].(map[string]any)
	if len(sessions) != 2 || first["status"] != "live" || second["status"] != "upcoming" || first["server_time"] != body["server_time"] ||
		first["title"] != time.UnixMilli(live).In(flashSessionZone).Format("15:04")+" 场" || second["starts_at"] != isoTime(upcoming) {
		t.Fatalf("场次 = %+v", sessions)
	}
	item := first["items"].([]any)[0].(map[string]any)
	if item["activity_sku_id"] != "501" || item["product_id"] != "101" || item["title"] != "降噪耳机" || item["flash_price_cents"] != 4900.0 ||
		item["price_cents"] != 9900.0 || item["total"] != 100.0 || item["sold_ratio"] != 0.66 || item["sold_out"] != false || item["my_reservation"] != nil {
		t.Fatalf("活动商品 = %+v", item)
	}
	upcomingItems := second["items"].([]any)
	if len(upcomingItems) != 1 || upcomingItems[0].(map[string]any)["activity_sku_id"] != "503" || upcomingItems[0].(map[string]any)["sold_out"] != true {
		t.Fatalf("下架商品应不进会场、无余量应为抢光: %+v", upcomingItems)
	}

	token := strings.Repeat("b", 64)
	h.promos.reservations = []*marketing.MyFlashReservation{{ActivitySkuId: 501, Reservation: &marketing.FlashReservation{ReservationId: token, Status: "paid", TradeNo: "T9"}}}
	w = h.do("GET", "/flash-sales", "", nil)
	mine := decodeMap(t, w.Body.Bytes())["sessions"].([]any)[0].(map[string]any)["items"].([]any)[0].(map[string]any)["my_reservation"].(map[string]any)
	if mine["reservation_id"] != "501-"+token || mine["status"] != "created" || mine["trade_no"] != "T9" {
		t.Fatalf("我的预约 = %+v", mine)
	}
	if ids := h.promos.myReqs[0].GetActivitySkuIds(); h.promos.myReqs[0].GetUserId() != 42 || len(ids) != 2 || ids[0] != 501 || ids[1] != 503 {
		t.Fatalf("预约查询 = %+v", h.promos.myReqs[0])
	}

	w = h.anon("/home")
	home := decodeMap(t, w.Body.Bytes())
	if w.Code != 200 || home["flash"].(map[string]any)["id"] != "1" || home["next_flash"].(map[string]any)["id"] != "2" || home["degraded"] != nil {
		t.Fatalf("首页秒杀条 = %d %s", w.Code, w.Body.String())
	}
	flash := decodeMap(t, h.anon("/products/101").Body.Bytes())["flash_sale"].(map[string]any)
	if flash["session_id"] != "1" || flash["flash_price_cents"] != 4900.0 || flash["sold_ratio"] != 0.66 {
		t.Fatalf("商品秒杀信息 = %+v", flash)
	}
	// 5 秒内所有请求共用一次回源。
	if h.promos.sessionCalls != 1 {
		t.Fatalf("会场回源 %d 次", h.promos.sessionCalls)
	}
	// 回源失败时沿用 1 分钟内的旧会场，且 1 秒内不再重复回源；旧会场超过 1 分钟才报不可用。
	h.promos.flashErr = errs.Degraded("flash")
	old := *h.state.flash.board.Load()
	old.at = time.Now().Add(-flashBoardTTL)
	h.state.flash.board.Store(&old)
	calls := h.promos.sessionCalls
	for range 3 {
		if w := h.anon("/flash-sales"); w.Code != 200 || len(decodeMap(t, w.Body.Bytes())["sessions"].([]any)) != 2 {
			t.Fatalf("回源失败应沿用旧会场 = %d %s", w.Code, w.Body.String())
		}
	}
	if h.promos.sessionCalls != calls+1 {
		t.Fatalf("失败后 1 秒内回源 %d 次", h.promos.sessionCalls-calls)
	}
	old.at = time.Now().Add(-flashStaleMax)
	h.state.flash.board.Store(&old)
	h.state.flash.failure.Store(nil)
	if w := h.anon("/flash-sales"); w.Code != 503 || errorCode(t, w) != "DEGRADED" {
		t.Fatalf("秒杀不可用 = %d %s", w.Code, w.Body.String())
	}
	if w := h.anon("/home"); w.Code != 200 || decodeMap(t, w.Body.Bytes())["flash"] != nil || decodeMap(t, w.Body.Bytes())["degraded"].([]any)[0] != "flash" {
		t.Fatalf("秒杀不可用时首页 = %d %s", w.Code, w.Body.String())
	}
	// 会场不可用不影响抢购写路径：取资格只依赖营销服务按活动编号判定。
	h.users.saved = []*user.Address{{Id: 6, IsDefault: true}}
	if w := h.do("POST", "/flash-sales/501/tokens", "tk-board-down", nil); w.Code != 201 {
		t.Fatalf("会场不可用时取资格 = %d %s", w.Code, w.Body.String())
	}
}

func TestFlashGrabFlow(t *testing.T) {
	h := newPromoHarness(t)
	_, upcoming := flashFixture(h)
	reset := func() {
		if err := h.state.rdb.Del(context.Background(), h.state.prefix+"rl:tb:flash:user:42").Err(); err != nil {
			t.Fatal(err)
		}
	}
	// 没有地址时先去添加，不调用营销服务。
	if w := h.do("POST", "/flash-sales/501/tokens", "tk-noaddr", nil); w.Code != 422 || errorCode(t, w) != "ADDRESS_REQUIRED" || len(h.promos.tokenReqs) != 0 {
		t.Fatalf("无地址 = %d %s", w.Code, w.Body.String())
	}
	h.users.saved = []*user.Address{{Id: 5}, {Id: 6, IsDefault: true}}
	w := h.do("POST", "/flash-sales/501/tokens", "tk-1", nil, ut.Header{Key: "X-Device-Id", Value: "dev-1"})
	if w.Code != 201 || decodeMap(t, w.Body.Bytes())["token"] != strings.Repeat("a", 64) {
		t.Fatalf("取资格 = %d %s", w.Code, w.Body.String())
	}
	if req := h.promos.tokenReqs[0]; req.GetActivitySkuId() != 501 || req.GetUserId() != 42 || req.GetAddressId() != 6 || req.GetDeviceId() != "dev-1" || req.GetIp() == "" {
		t.Fatalf("资格请求 = %+v", req)
	}
	h.do("POST", "/flash-sales/501/tokens", "tk-2", nil)
	if device := h.promos.tokenReqs[1].GetDeviceId(); !strings.HasPrefix(device, "sid:") {
		t.Fatalf("缺设备号时应以会话代替: %q", device)
	}
	// 取资格时可选非默认地址，抢到的订单寄往该地址；别人的地址 400。
	if w := h.do("POST", "/flash-sales/501/tokens", "tk-addr", map[string]any{"address_id": "5"}); w.Code != 201 || h.promos.tokenReqs[2].GetAddressId() != 5 {
		t.Fatalf("指定地址 = %d %+v", w.Code, h.promos.tokenReqs[2])
	}
	reset()
	if w := h.do("POST", "/flash-sales/501/tokens", "tk-other", map[string]any{"address_id": "77"}); w.Code != 400 || len(h.promos.tokenReqs) != 3 {
		t.Fatalf("别人的地址 = %d", w.Code)
	}
	reset()
	starts := isoTime(upcoming)
	for _, tc := range []struct {
		path, code string
		err        error
	}{
		{"/flash-sales/503/tokens", "FLASH_NOT_STARTED", errs.Business("SESSION_NOT_STARTED", "x").With("starts_at", starts)},
		{"/flash-sales/501/tokens", "FLASH_ENDED", errs.Business("SESSION_ENDED", "x")},
		{"/flash-sales/501/tokens", "SOLD_OUT", errs.Business("SOLD_OUT", "x")},
		{"/flash-sales/501/tokens", "FLASH_LIMIT_REACHED", errs.Business("LIMIT_REACHED", "x")},
		{"/flash-sales/501/tokens", "FLASH_PAUSED", errs.Business("FROZEN", "x")},
	} {
		h.promos.tokenErr = tc.err
		w := h.do("POST", tc.path, "tk-"+tc.code+tc.path, nil)
		if w.Code != 422 || errorCode(t, w) != tc.code {
			t.Fatalf("%s %s = %d %s", tc.path, tc.code, w.Code, w.Body.String())
		}
		if tc.code == "FLASH_NOT_STARTED" && !strings.Contains(w.Body.String(), isoTime(upcoming)) {
			t.Fatalf("未开始应带开抢时间: %s", w.Body.String())
		}
	}
	reset()
	h.promos.tokenErr = errs.NotFound
	if w := h.do("POST", "/flash-sales/999/tokens", "tk-unknown", nil); w.Code != 404 {
		t.Fatalf("不存在的活动 = %d", w.Code)
	}
	h.promos.tokenErr = nil
	if w := h.do("POST", "/flash-sales/abc/tokens", "tk-bad-id", nil); w.Code != 404 || len(h.promos.tokenReqs) != 9 {
		t.Fatalf("非法活动编号 = %d", w.Code)
	}
	reset()

	token := strings.Repeat("c", 64)
	w = h.do("POST", "/flash-sales/501/orders", "order-1", map[string]any{"token": token})
	got := decodeMap(t, w.Body.Bytes())
	if w.Code != 202 || got["reservation_id"] != "501-"+token || got["status"] != "queued" {
		t.Fatalf("提交抢购 = %d %s", w.Code, w.Body.String())
	}
	if req := h.promos.reserveReqs[0]; req.GetActivitySkuId() != 501 || req.GetUserId() != 42 || req.GetToken() != token || req.GetQty() != 1 {
		t.Fatalf("抢购请求 = %+v", req)
	}
	// 场次结束后会场缓存已不含该活动，抢购仍按营销服务的判定返回已结束而不是 404。
	h.state.flash.board.Store(&flashBoard{at: time.Now()})
	h.promos.reserveErr = errs.Business("SESSION_ENDED", "x")
	if w := h.do("POST", "/flash-sales/501/orders", "order-ended", map[string]any{"token": token}); w.Code != 422 || errorCode(t, w) != "FLASH_ENDED" {
		t.Fatalf("会场外的已结束活动 = %d %s", w.Code, w.Body.String())
	}
	h.promos.reserveErr = nil
	reset()
	if w := h.do("POST", "/flash-sales/501/orders", "order-4", map[string]any{}); w.Code != 400 {
		t.Fatalf("缺资格 = %d", w.Code)
	}
	h.promos.reserveErr = errs.Invalid("秒杀请求参数不合法")
	if w := h.do("POST", "/flash-sales/501/orders", "order-5", map[string]any{"token": "short"}); w.Code != 422 || errorCode(t, w) != "FLASH_TOKEN_INVALID" {
		t.Fatalf("资格格式错误 = %d %s", w.Code, w.Body.String())
	}
	h.promos.reserveErr = errs.Business("INVALID_TOKEN", "x")
	if w := h.do("POST", "/flash-sales/501/orders", "order-6", map[string]any{"token": token}); w.Code != 422 || errorCode(t, w) != "FLASH_TOKEN_INVALID" {
		t.Fatalf("资格失效 = %d %s", w.Code, w.Body.String())
	}

	for _, tc := range []struct {
		status, reason, want, text string
	}{
		{"queued", "", "queued", ""},
		{"created", "", "created", ""},
		{"closed", "", "failed", "超时未付款，订单已关闭"},
		{"failed", "STOCK_GATE", "failed", "名额已抢完，没有抢到"},
		{"releasing", "", "failed", "没有抢到，名额已退回"},
	} {
		h.promos.reservation = &marketing.FlashReservation{ReservationId: token, Status: tc.status, TradeNo: "T1", Reason: tc.reason}
		w := h.do("GET", "/flash-sales/reservations/501-"+token, "", nil)
		got := decodeMap(t, w.Body.Bytes())
		if w.Code != 200 || got["status"] != tc.want || (tc.text != "" && got["reason"] != tc.text) || (tc.want == "created") != (got["trade_no"] == "T1") {
			t.Fatalf("预约 %s = %d %s", tc.status, w.Code, w.Body.String())
		}
	}
	if req := h.promos.getReqs[0]; req.GetActivitySkuId() != 501 || req.GetUserId() != 42 || req.GetReservationId() != token {
		t.Fatalf("预约查询 = %+v", req)
	}
	if w := h.do("GET", "/flash-sales/reservations/abc", "", nil); w.Code != 404 {
		t.Fatalf("非法预约号 = %d", w.Code)
	}
	h.promos.getErr = errs.Invalid("预约查询参数不合法")
	if w := h.do("GET", "/flash-sales/reservations/501-short", "", nil); w.Code != 404 {
		t.Fatalf("令牌格式错误的预约号 = %d", w.Code)
	}
}

func TestFlashUserRateLimit(t *testing.T) {
	h := newPromoHarness(t)
	flashFixture(h)
	h.users.saved = []*user.Address{{Id: 6, IsDefault: true}}
	limited := false
	for i := range 8 {
		w := h.do("POST", "/flash-sales/501/tokens", "rl-"+string(rune('a'+i)), nil)
		if i < flashUserBurst && w.Code != 201 {
			t.Fatalf("第 %d 次 = %d %s", i+1, w.Code, w.Body.String())
		}
		if i >= flashUserBurst && w.Code == 429 {
			limited = true
		}
	}
	if !limited {
		t.Fatal("连续取资格没有被限流")
	}
}

func TestProductScopedCouponGateway(t *testing.T) {
	h := newPromoHarness(t)
	h.promos.available.Items[1].Template.Input.ProductIds = []int64{101, 9007199254740993}
	w := h.anon("/coupons/available?spu_id=101&shop_id=3")
	if w.Code != 200 || h.promos.availReqs[0].GetSpuId() != 101 || !strings.Contains(w.Body.String(), `"product_ids":["101","9007199254740993"]`) {
		t.Fatalf("商品可领券范围：%d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/coupons/available?spu_id=101&shop_id=4", "/coupons/available?spu_id=-1&shop_id=3"} {
		if w := h.anon(path); w.Code != 400 {
			t.Fatalf("非法组合 %s：%d", path, w.Code)
		}
	}
	if len(h.promos.availReqs) != 1 {
		t.Fatal("非法组合仍请求营销服务")
	}
	w = h.anon("/products/101")
	if w.Code != 200 || h.promos.availReqs[1].GetSpuId() != 101 {
		t.Fatalf("商品详情未限定适用券：%d %s", w.Code, w.Body.String())
	}
	w = h.anon("/shops/3")
	if w.Code != 200 || h.promos.availReqs[2].IsSetSpuId() || !h.promos.availReqs[2].GetShopOnly() {
		t.Fatalf("店铺页：%d %s", w.Code, w.Body.String())
	}
}
