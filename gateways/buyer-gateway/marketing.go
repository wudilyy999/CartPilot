package main

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// couponPageSize 领券中心与我的券每页条数（docs/platform/04 B-MKT-03/04）。
const couponPageSize = 20

// productCoupons 商品详情与店铺页最多展示的券数。
const productCoupons = 20

// couponMessages 把营销服务的领券错误换成买家看得懂的说法，错误码不变。
var couponMessages = map[string]string{
	"COUPON_NOT_FOUND":     "这张券已下线",
	"COUPON_NOT_STARTED":   "这张券还没开始发放",
	"COUPON_ENDED":         "这张券已经结束发放",
	"COUPON_EXHAUSTED":     "券已经被领完了",
	"COUPON_LIMIT_REACHED": "已经领过这张券了",
}

type couponTemplateView struct {
	ID             string      `json:"id"`
	Issuer         string      `json:"issuer"`
	ShopID         *string     `json:"shop_id,omitempty"`
	ShopName       *string     `json:"shop_name,omitempty"`
	Kind           string      `json:"kind"`
	Title          string      `json:"title"`
	ThresholdCents int64       `json:"threshold_cents"`
	Value          json.Number `json:"value"`
	ValidTo        string      `json:"valid_to"`
	RemainingRatio float64     `json:"remaining_ratio"`
	Claimed        int32       `json:"claimed"`
	PerUserLimit   int32       `json:"per_user_limit"`
	ProductIDs     []string    `json:"product_ids"`
}

type userCouponView struct {
	ID        string             `json:"id"`
	Template  couponTemplateView `json:"template"`
	Status    string             `json:"status"`
	ExpiresAt string             `json:"expires_at"`
}

// toCouponTemplate 折扣券服务端存千分比（999 = 9.99 折），前端合同为百分比（99.9）；店铺券带店铺名。
func toCouponTemplate(t *marketing.Template, mine int32, shops map[int64]shopBriefView) couponTemplateView {
	in := t.GetInput()
	value := strconv.FormatInt(in.GetValue(), 10)
	if in.GetType() == "discount" {
		value = strconv.FormatFloat(float64(in.GetValue())/10, 'f', -1, 64)
	}
	remaining := float64(in.GetTotal()-t.GetClaimed()) / float64(in.GetTotal())
	view := couponTemplateView{
		ID: idString(t.GetId()), Issuer: in.GetIssuer(), Kind: in.GetType(), Title: t.GetTitle(), ThresholdCents: in.GetThresholdCents(),
		Value: json.Number(value), ValidTo: isoTime(in.GetValidToMs()), RemainingRatio: max(remaining, 0), Claimed: mine, PerUserLimit: in.GetPerUserLimit(),
	}
	view.ProductIDs = make([]string, 0, len(in.GetProductIds()))
	for _, id := range in.GetProductIds() {
		view.ProductIDs = append(view.ProductIDs, idString(id))
	}
	if in.GetIssuer() == "shop" {
		shop := shops[in.GetShopId()]
		view.ShopID, view.ShopName = &shop.ID, &shop.Name
	}
	return view
}

func toUserCoupon(c *marketing.MyCoupon, shops map[int64]shopBriefView) userCouponView {
	return userCouponView{
		ID: idString(c.GetCoupon().GetId()), Template: toCouponTemplate(c.GetTemplate(), c.GetMine(), shops),
		Status: c.GetCoupon().GetStatus(), ExpiresAt: isoTime(c.GetCoupon().GetExpiresAtMs()),
	}
}

// couponShops 取券涉及的店铺名；店铺已关闭时只有 ID，券仍可展示。
func (a *appState) couponShops(ctx context.Context, templates []*marketing.Template) (map[int64]shopBriefView, error) {
	names := map[int64]string{}
	for _, t := range templates {
		if t.GetInput().GetIssuer() == "shop" {
			names[t.GetInput().GetShopId()] = ""
		}
	}
	return a.shopBriefs(ctx, names)
}

// templateViews 把可领券列表转成前端合同。
func (a *appState) templateViews(ctx context.Context, items []*marketing.AvailableTemplate) ([]couponTemplateView, error) {
	templates := make([]*marketing.Template, 0, len(items))
	for _, it := range items {
		templates = append(templates, it.GetTemplate())
	}
	shops, err := a.couponShops(ctx, templates)
	if err != nil {
		return nil, err
	}
	out := make([]couponTemplateView, 0, len(items))
	for _, it := range items {
		out = append(out, toCouponTemplate(it.GetTemplate(), it.GetMine(), shops))
	}
	return out, nil
}

// shopCoupons 商品详情（平台券 + 本店券）与店铺页（只本店券）的可领券。
func (a *appState) shopCoupons(ctx context.Context, uid, shopID, spuID int64, shopOnly bool) ([]couponTemplateView, error) {
	req := &marketing.ListAvailableReq{UserId: uid, ShopId: &shopID, Limit: productCoupons}
	if spuID > 0 {
		req.SpuId = &spuID
	}
	if shopOnly {
		req.ShopOnly = &shopOnly
	}
	resp, err := a.promos.ListAvailable(ctx, req)
	if err != nil {
		return nil, err
	}
	return a.templateViews(ctx, resp.GetItems())
}

// availableCoupons B-MKT-01：按商品或店铺取可领券；给了商品时取它的店铺。
func (a *appState) availableCoupons(ctx context.Context, c *app.RequestContext) {
	uid := viewer(c)
	var shopID, spuID int64
	if raw := string(c.Query("shop_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			a.fail(ctx, c, errs.InvalidField("shop_id", "店铺不合法"))
			return
		}
		shopID = id
	}
	if raw := string(c.Query("spu_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			a.fail(ctx, c, errs.InvalidField("spu_id", "商品不合法"))
			return
		}
		detail, err := a.products.GetProduct(ctx, &product.GetReq{Id: id})
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		if shopID != 0 && shopID != detail.GetShop().GetId() {
			a.fail(ctx, c, errs.InvalidField("shop_id", "商品不属于该店铺"))
			return
		}
		shopID, spuID = detail.GetShop().GetId(), id
	}
	if shopID == 0 {
		a.fail(ctx, c, errs.Invalid("请指定商品或店铺"))
		return
	}
	items, err := a.shopCoupons(ctx, uid, shopID, spuID, false)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"items": items})
}

// couponCenter B-MKT-03：全部进行中的券，偏移量游标翻页。
func (a *appState) couponCenter(ctx context.Context, c *app.RequestContext) {
	offset, err := cursorOffset(c.Query("cursor"))
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	resp, err := a.promos.ListAvailable(ctx, &marketing.ListAvailableReq{UserId: viewer(c), Offset: int32(offset), Limit: couponPageSize})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	views, err := a.templateViews(ctx, resp.GetItems())
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	page := map[string]any{"items": views, "has_more": resp.GetHasMore()}
	if resp.GetHasMore() {
		page["next_cursor"] = pageCursor(offset + couponPageSize)
	}
	c.JSON(http.StatusOK, page)
}

// claimCoupon B-MKT-02：网关幂等键同时传给营销服务，网关记录过期后同键重试仍拿回同一张券。
func (a *appState) claimCoupon(ctx context.Context, c *app.RequestContext) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		a.fail(ctx, c, errs.NotFound)
		return
	}
	key := string(c.GetHeader("Idempotency-Key"))
	if len(key) > 64 {
		a.fail(ctx, c, errs.InvalidField("Idempotency-Key", "请求号最长 64 个字符"))
		return
	}
	resp, err := a.promos.Claim(ctx, &marketing.ClaimReq{UserId: current(c).uid, TemplateId: id, IdempotencyKey: &key})
	if e, ok := errs.As(err); ok && couponMessages[e.Code] != "" {
		err = errs.Business(e.Code, couponMessages[e.Code])
	}
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	shops, err := a.couponShops(ctx, []*marketing.Template{resp.GetCoupon().GetTemplate()})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusCreated, toUserCoupon(resp.GetCoupon(), shops))
}

// myCoupons B-MKT-04：未使用 / 已使用 / 已过期三组，附三组计数；游标由营销服务给出。
func (a *appState) myCoupons(ctx context.Context, c *app.RequestContext) {
	status := string(c.Query("status"))
	if status == "" {
		status = "unused"
	}
	req := &marketing.ListMineReq{UserId: current(c).uid, Status: status, Limit: couponPageSize}
	if cursor := string(c.Query("cursor")); cursor != "" {
		req.Cursor = &cursor
	}
	resp, err := a.promos.ListMine(ctx, req)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	templates := make([]*marketing.Template, 0, len(resp.GetItems()))
	for _, it := range resp.GetItems() {
		templates = append(templates, it.GetTemplate())
	}
	shops, err := a.couponShops(ctx, templates)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]userCouponView, 0, len(resp.GetItems()))
	for _, it := range resp.GetItems() {
		items = append(items, toUserCoupon(it, shops))
	}
	counts := resp.GetCounts()
	page := map[string]any{"items": items, "has_more": resp.GetHasMore(),
		"counts": map[string]int32{"unused": counts.GetUnused(), "used": counts.GetUsed(), "expired": counts.GetExpired()}}
	if resp.GetHasMore() {
		page["next_cursor"] = resp.GetNextCursor()
	}
	c.JSON(http.StatusOK, page)
}

// quotePrice B-MKT-05：与结算同一套定价，不落会话、不占券；after_coupon_cents 是商品金额减全部优惠（不含运费）。
func (a *appState) quotePrice(ctx context.Context, c *app.RequestContext) {
	var input struct {
		Items []checkoutItemInput `json:"items"`
	}
	if err := c.BindJSON(&input); err != nil {
		a.fail(ctx, c, errs.Invalid("试算参数不合法"))
		return
	}
	if len(input.Items) == 0 || len(input.Items) > 50 {
		a.fail(ctx, c, errs.InvalidField("items", "请提供 1–50 个商品"))
		return
	}
	for _, it := range input.Items {
		if it.Quantity > 99 {
			a.fail(ctx, c, errs.InvalidField("items", "商品规格与数量不合法"))
			return
		}
	}
	items, err := checkoutItems(input.Items)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	price, err := a.orders.QuotePrice(ctx, &order.QuotePriceReq{BuyerId: current(c).uid, Items: items})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{
		"price":              toPrice(price),
		"after_coupon_cents": price.GetItemsCents() - price.GetShopDiscountCents() - price.GetPlatformDiscountCents(),
	})
}

// subscribeRestock B-PROD-05：只给缺货规格登记到货提醒；有货时提示直接购买。
func (a *appState) subscribeRestock(ctx context.Context, c *app.RequestContext) {
	sku, err := strconv.ParseInt(c.Param("sku"), 10, 64)
	if err != nil || sku <= 0 {
		a.fail(ctx, c, errs.NotFound)
		return
	}
	if _, err := a.products.GetSku(ctx, &product.GetReq{Id: sku}); err != nil {
		a.fail(ctx, c, err)
		return
	}
	stock, err := a.stocks.GetStock(ctx, &inventory.ListSkusReq{SkuIds: []int64{sku}})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	for _, it := range stock.GetItems() {
		if it.GetAvailable() > 0 {
			a.fail(ctx, c, errs.Business("IN_STOCK", "这个规格现在有货，可以直接购买"))
			return
		}
	}
	if _, err := a.stocks.SubscribeRestock(ctx, &inventory.SubscribeReq{UserId: current(c).uid, SkuId: sku}); err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"subscribed": true})
}

// degraded 聚合页里可降级的几路：失败的记告警日志并在响应 degraded 里标注，主体内容照常返回（docs/platform/04 B-PROD-01 第 5 步）。
func (a *appState) degraded(ctx context.Context, parts map[string]error) []string {
	var out []string
	for feature, err := range parts {
		if err != nil {
			a.log.WarnContext(ctx, "聚合降级", "feature", feature, "err", err)
			out = append(out, feature)
		}
	}
	slices.Sort(out)
	return out
}

// productExtras 商品详情的营销与个人化部分并行聚合：可领券（平台 + 本店）、进行中的秒杀、已订阅到货提醒的规格；任一路失败只隐藏该块。
func (a *appState) productExtras(ctx context.Context, uid int64, d *product.ProductDetail, view *productDetailView) {
	var couponErr, flashErr, restockErr error
	var wg sync.WaitGroup
	wg.Go(func() { view.Coupons, couponErr = a.shopCoupons(ctx, uid, d.GetShop().GetId(), d.GetId(), false) })
	wg.Go(func() { view.FlashSale, flashErr = a.productFlash(ctx, d) })
	if uid != 0 && len(d.GetSkus()) > 0 {
		wg.Go(func() {
			ids := make([]int64, 0, len(d.GetSkus()))
			for _, sk := range d.GetSkus() {
				ids = append(ids, sk.GetId())
			}
			resp, err := a.stocks.ListRestock(ctx, &inventory.ListRestockReq{UserId: uid, SkuIds: ids})
			if err != nil {
				restockErr = err
				return
			}
			for _, id := range resp.GetSkuIds() {
				view.RestockAlerts = append(view.RestockAlerts, idString(id))
			}
		})
	}
	wg.Wait()
	if view.Coupons == nil {
		view.Coupons = []couponTemplateView{}
	}
	view.Degraded = a.degraded(ctx, map[string]error{"coupons": couponErr, "flash": flashErr, "restock": restockErr})
}

// productFlash 商品的规格出现在进行中的场次里时返回秒杀信息。
func (a *appState) productFlash(ctx context.Context, d *product.ProductDetail) (*flashInfoView, error) {
	board, err := a.flashBoard(ctx)
	if err != nil {
		return nil, err
	}
	skus := map[int64]bool{}
	for _, sk := range d.GetSkus() {
		skus[sk.GetId()] = true
	}
	now := time.Now().UnixMilli()
	for _, s := range board.sessions {
		if flashStatus(s.startMs, s.endMs, now) != "live" {
			continue
		}
		for _, it := range s.items {
			if skus[it.skuID] {
				return &flashInfoView{SessionID: idString(s.id), FlashPriceCents: it.view.FlashPriceCents, EndsAt: isoTime(s.endMs), SoldRatio: it.view.SoldRatio}, nil
			}
		}
	}
	return nil, nil
}
