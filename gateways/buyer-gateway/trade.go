package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"golang.org/x/sync/errgroup"

	"github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/paymock"
)

// orderPageSize 订单列表每页条目数（docs/platform/04 B-ORD-01）。
const orderPageSize = 10

// paymentChannels 模拟支付通道（docs/platform/04 B-PAY-02），与 payment 服务允许的 channel 一致。
var paymentChannels = []map[string]string{
	{"id": "mockpay_wallet", "label": "模拟钱包", "description": "模拟支付，不会实际扣款"},
	{"id": "mockpay_card", "label": "模拟银行卡", "description": "模拟支付，不会实际扣款"},
}

// paymentNotify 只在内网注册。验签、时效、金额、状态与回调幂等由 payment 在服务端裁决。
func (a *appState) paymentNotify(ctx context.Context, c *app.RequestContext) {
	switch c.Param("channel") {
	case "mockpay", "mockpay_wallet", "mockpay_card":
	default:
		a.fail(ctx, c, errs.NotFound)
		return
	}
	var req payment.NotifyReq
	if !decode(c, &req) || len(req.PaymentNo) == 0 || len(req.PaymentNo) > 32 || strings.Contains(req.PaymentNo, "|") ||
		len(req.ChannelTxnNo) == 0 || len(req.ChannelTxnNo) > 64 || strings.Contains(req.ChannelTxnNo, "|") ||
		req.AmountCents <= 0 || req.TimestampMs <= 0 || len(req.Signature) != 128 {
		a.fail(ctx, c, errs.Invalid("模拟通道回调格式不正确"))
		return
	}
	res, err := a.payments.Notify(ctx, &req)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	if !res.GetAccepted() {
		a.fail(ctx, c, errs.New(http.StatusBadRequest, "PAYMOCK_CALLBACK_REJECTED", "模拟通道回调未被接受"))
		return
	}
	c.JSON(http.StatusOK, map[string]bool{"accepted": true, "simulated": true})
}

// trackingLabel 物流事件码对应买家看到的状态名。
var trackingLabel = map[string]string{
	"picked": "已揽收", "in_transit": "运输中", "out_for_delivery": "派送中", "delivered": "已签收", "exception": "物流异常",
}

// discountLabel 订单优惠明细的类型名。
var discountLabel = map[string]string{"shop_coupon": "店铺优惠券", "platform_coupon": "平台优惠券"}

func isoTime(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }

func isoPtr(ms *int64) *string {
	if ms == nil {
		return nil
	}
	s := isoTime(*ms)
	return &s
}

func idString(id int64) string { return strconv.FormatInt(id, 10) }

// shopBriefs 批量取店铺卡片；店铺已冻结或关闭时用订单快照里的店铺名，不让历史订单打不开。
func (a *appState) shopBriefs(ctx context.Context, names map[int64]string) (map[int64]shopBriefView, error) {
	ids := make([]int64, 0, len(names))
	for id := range names {
		ids = append(ids, id)
	}
	results := make([]shopBriefView, len(ids))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(cartFanout)
	for i, id := range ids {
		group.Go(func() error {
			shop, err := a.products.GetShop(groupCtx, &product.GetReq{Id: id})
			if errs.Is(err, errs.NotFound) {
				results[i] = shopBriefView{ID: idString(id), Name: names[id]}
				return nil
			}
			if err != nil {
				return err
			}
			results[i] = toShopBrief(&product.ShopBrief{Id: shop.GetId(), Name: shop.GetName(), Wordmark: shop.GetWordmark(), Rating: shop.GetRating(), Followers: shop.GetFollowers()})
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	out := make(map[int64]shopBriefView, len(ids))
	for i, id := range ids {
		out[id] = results[i]
	}
	return out, nil
}

// ---------- 结算（B-CHK-01..03，与 contracts CheckoutSession 一致） ----------

type couponOptionView struct {
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	DiscountCents int64   `json:"discount_cents"`
	Applicable    bool    `json:"applicable"`
	Reason        *string `json:"reason,omitempty"`
}

type checkoutLineView struct {
	SkuID         string `json:"sku_id"`
	Title         string `json:"title"`
	Image         string `json:"image"`
	SpecLabel     string `json:"spec_label"`
	PriceCents    int64  `json:"price_cents"`
	Quantity      int32  `json:"quantity"`
	DiscountCents int64  `json:"discount_cents"`
}

type checkoutShopView struct {
	Shop             shopBriefView      `json:"shop"`
	Lines            []checkoutLineView `json:"lines"`
	ShippingCents    int64              `json:"shipping_cents"`
	Coupons          []couponOptionView `json:"coupons"`
	SelectedCouponID *string            `json:"selected_coupon_id,omitempty"`
	SubtotalCents    int64              `json:"subtotal_cents"`
	Remark           *string            `json:"remark,omitempty"`
}

type priceView struct {
	ItemsCents            int64 `json:"items_cents"`
	ShopDiscountCents     int64 `json:"shop_discount_cents"`
	PlatformDiscountCents int64 `json:"platform_discount_cents"`
	ShippingCents         int64 `json:"shipping_cents"`
	PayableCents          int64 `json:"payable_cents"`
}

type checkoutView struct {
	ID                       string             `json:"id"`
	Version                  string             `json:"version"`
	ExpiresAt                string             `json:"expires_at"`
	Address                  *addressView       `json:"address,omitempty"`
	Shops                    []checkoutShopView `json:"shops"`
	PlatformCoupons          []couponOptionView `json:"platform_coupons"`
	SelectedPlatformCouponID *string            `json:"selected_platform_coupon_id,omitempty"`
	Price                    priceView          `json:"price"`
	Warnings                 []string           `json:"warnings"`
	Source                   string             `json:"source"`
}

func toPrice(p *order.PriceBreakdown) priceView {
	return priceView{ItemsCents: p.GetItemsCents(), ShopDiscountCents: p.GetShopDiscountCents(), PlatformDiscountCents: p.GetPlatformDiscountCents(),
		ShippingCents: p.GetShippingCents(), PayableCents: p.GetPayableCents()}
}

func toAddressView(addr *order.CheckoutAddress) addressView {
	id := ""
	if addr.GetId() != 0 {
		id = idString(addr.GetId())
	}
	return addressView{ID: id, Receiver: addr.GetReceiver(), PhoneMasked: addr.GetPhoneMasked(), Region: addr.GetRegion(), Detail: addr.GetDetail(), IsDefault: addr.GetIsDefault()}
}

func toCoupons(in []*order.CheckoutCoupon) []couponOptionView {
	out := make([]couponOptionView, 0, len(in))
	for _, c := range in {
		out = append(out, couponOptionView{ID: idString(c.GetId()), Title: c.GetTitle(), DiscountCents: c.GetDiscountCents(), Applicable: c.GetApplicable(), Reason: c.Reason})
	}
	return out
}

func optionalID(id *int64) *string {
	if id == nil {
		return nil
	}
	s := idString(*id)
	return &s
}

func (a *appState) respondCheckout(ctx context.Context, c *app.RequestContext, status int, v *order.CheckoutView) {
	names := map[int64]string{}
	for _, shop := range v.GetShops() {
		names[shop.GetShopId()] = shop.GetShopName()
	}
	briefs, err := a.shopBriefs(ctx, names)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	view := checkoutView{
		ID: v.GetId(), Version: v.GetVersion(), ExpiresAt: isoTime(v.GetExpiresAtMs()), Shops: make([]checkoutShopView, 0, len(v.GetShops())),
		PlatformCoupons: toCoupons(v.GetPlatformCoupons()), SelectedPlatformCouponID: optionalID(v.SelectedPlatformCouponId),
		Price: toPrice(v.GetPrice()), Warnings: v.GetWarnings(), Source: v.GetSource(),
	}
	if view.Warnings == nil {
		view.Warnings = []string{}
	}
	if v.Address != nil {
		addr := toAddressView(v.GetAddress())
		view.Address = &addr
	}
	for _, shop := range v.GetShops() {
		row := checkoutShopView{Shop: briefs[shop.GetShopId()], Lines: make([]checkoutLineView, 0, len(shop.GetLines())), ShippingCents: shop.GetShippingCents(),
			Coupons: toCoupons(shop.GetCoupons()), SelectedCouponID: optionalID(shop.SelectedCouponId), SubtotalCents: shop.GetSubtotalCents(), Remark: shop.Remark}
		for _, line := range shop.GetLines() {
			row.Lines = append(row.Lines, checkoutLineView{SkuID: idString(line.GetSkuId()), Title: line.GetTitle(), Image: line.GetImage(), SpecLabel: line.GetSpecLabel(),
				PriceCents: line.GetPriceCents(), Quantity: line.GetQuantity(), DiscountCents: line.GetDiscountCents()})
		}
		view.Shops = append(view.Shops, row)
	}
	c.JSON(status, view)
}

type checkoutItemInput struct {
	SkuID    string `json:"sku_id"`
	Quantity int32  `json:"quantity"`
}

func checkoutItems(in []checkoutItemInput) ([]*order.CheckoutItem, error) {
	out := make([]*order.CheckoutItem, 0, len(in))
	for _, it := range in {
		id, err := strconv.ParseInt(it.SkuID, 10, 64)
		if err != nil || id <= 0 || it.Quantity <= 0 {
			return nil, errs.InvalidField("items", "商品规格与数量不合法")
		}
		out = append(out, &order.CheckoutItem{SkuId: id, Quantity: it.Quantity})
	}
	return out, nil
}

// createCheckout B-CHK-01：立即购买用请求里的商品；购物车结算取已勾选的有效行。不预占库存。
func (a *appState) createCheckout(ctx context.Context, c *app.RequestContext) {
	var input struct {
		Source    string              `json:"source"`
		Items     []checkoutItemInput `json:"items"`
		AddressID string              `json:"address_id"`
	}
	if err := c.BindJSON(&input); err != nil {
		a.fail(ctx, c, errs.Invalid("结算参数不合法"))
		return
	}
	uid := current(c).uid
	req := &order.CreateCheckoutReq{BuyerId: uid, Source: input.Source}
	switch input.Source {
	case "buy_now":
		items, err := checkoutItems(input.Items)
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		req.Items = items
	case "cart":
		lines, err := a.carts.GetCart(ctx, &cart.ByUserReq{UserId: uid})
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		for _, line := range lines.GetItems() {
			if line.GetSelected() && line.GetValid() {
				req.Items = append(req.Items, &order.CheckoutItem{SkuId: line.GetSkuId(), Quantity: line.GetQuantity()})
			}
		}
	default:
		a.fail(ctx, c, errs.InvalidField("source", "只能是 cart 或 buy_now"))
		return
	}
	if input.AddressID != "" {
		id, err := strconv.ParseInt(input.AddressID, 10, 64)
		if err != nil {
			a.fail(ctx, c, errs.InvalidField("address_id", "收货地址不合法"))
			return
		}
		req.AddressId = &id
	}
	view, err := a.orders.CreateCheckout(ctx, req)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.respondCheckout(ctx, c, http.StatusCreated, view)
}

func (a *appState) getCheckout(ctx context.Context, c *app.RequestContext) {
	view, err := a.orders.GetCheckout(ctx, &order.CheckoutRef{BuyerId: current(c).uid, SessionId: c.Param("id")})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.respondCheckout(ctx, c, http.StatusOK, view)
}

// couponChoice 解析选券：null 表示不用券（0），字符串为券 ID。
func couponChoice(raw json.RawMessage) (int64, error) {
	if string(raw) == "null" {
		return 0, nil
	}
	var id string
	if err := json.Unmarshal(raw, &id); err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return 0, errs.InvalidField("coupon_id", "优惠券不合法")
	}
	return n, nil
}

func shopKey(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errs.InvalidField("shop_id", "店铺不合法")
	}
	return id, nil
}

// patchCheckout B-CHK-02：携带 version 修改地址、选券、留言或数量；null 的券表示不用券。
func (a *appState) patchCheckout(ctx context.Context, c *app.RequestContext) {
	var input struct {
		Version          string                     `json:"version"`
		AddressID        string                     `json:"address_id"`
		ShopCoupons      map[string]json.RawMessage `json:"shop_coupons"`
		PlatformCouponID json.RawMessage            `json:"platform_coupon_id"`
		Remarks          map[string]string          `json:"remarks"`
		Items            []checkoutItemInput        `json:"items"`
	}
	body, err := c.Body()
	if err != nil || json.Unmarshal(body, &input) != nil || input.Version == "" {
		a.fail(ctx, c, errs.Invalid("结算修改参数不合法"))
		return
	}
	req := &order.UpdateCheckoutReq{BuyerId: current(c).uid, SessionId: c.Param("id"), Version: input.Version}
	if input.AddressID != "" {
		id, err := strconv.ParseInt(input.AddressID, 10, 64)
		if err != nil {
			a.fail(ctx, c, errs.InvalidField("address_id", "收货地址不合法"))
			return
		}
		req.AddressId = &id
	}
	if input.ShopCoupons != nil {
		req.ShopCoupons = map[int64]int64{}
		for shop, raw := range input.ShopCoupons {
			id, err := shopKey(shop)
			if err != nil {
				a.fail(ctx, c, err)
				return
			}
			coupon, err := couponChoice(raw)
			if err != nil {
				a.fail(ctx, c, errs.InvalidField("shop_coupons", "优惠券不合法"))
				return
			}
			req.ShopCoupons[id] = coupon
		}
	}
	if input.PlatformCouponID != nil {
		coupon, err := couponChoice(input.PlatformCouponID)
		if err != nil {
			a.fail(ctx, c, errs.InvalidField("platform_coupon_id", "优惠券不合法"))
			return
		}
		req.PlatformCouponId = &coupon
	}
	if input.Remarks != nil {
		req.Remarks = map[int64]string{}
		for shop, text := range input.Remarks {
			id, err := shopKey(shop)
			if err != nil {
				a.fail(ctx, c, err)
				return
			}
			req.Remarks[id] = text
		}
	}
	if input.Items != nil {
		if req.Items, err = checkoutItems(input.Items); err != nil {
			a.fail(ctx, c, err)
			return
		}
	}
	view, err := a.orders.UpdateCheckout(ctx, req)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.respondCheckout(ctx, c, http.StatusOK, view)
}

// ---------- 下单（B-CHK-04/05） ----------

type tradeOrderView struct {
	OrderNo  string `json:"order_no"`
	ShopName string `json:"shop_name"`
	PayCents int64  `json:"pay_cents"`
}

type placedView struct {
	TradeNo        string           `json:"trade_no"`
	Orders         []tradeOrderView `json:"orders"`
	PayAmountCents int64            `json:"pay_amount_cents"`
	PayDeadline    string           `json:"pay_deadline"`
}

func toTradeOrders(in []*order.TradeOrder) []tradeOrderView {
	out := make([]tradeOrderView, 0, len(in))
	for _, o := range in {
		out = append(out, tradeOrderView{OrderNo: o.GetOrderNo(), ShopName: o.GetShopName(), PayCents: o.GetPayCents()})
	}
	return out
}

func toPlaced(t *order.CreatedTrade) placedView {
	return placedView{TradeNo: t.GetTradeNo(), Orders: toTradeOrders(t.GetOrders()), PayAmountCents: t.GetPayCents(), PayDeadline: isoTime(t.GetPayDeadlineMs())}
}

// placeOrder B-CHK-04：网关幂等键原样作为 order 的请求号，结果未知时客户端用同一键重试或按键查询，不会重复下单。
func (a *appState) placeOrder(ctx context.Context, c *app.RequestContext) {
	var input struct {
		SessionID string `json:"checkout_session_id"`
		Version   string `json:"version"`
	}
	if err := c.BindJSON(&input); err != nil || input.SessionID == "" || input.Version == "" {
		a.fail(ctx, c, errs.Invalid("缺少结算信息"))
		return
	}
	result, err := a.orders.PlaceOrder(ctx, &order.PlaceOrderReq{
		BuyerId: current(c).uid, IdempotencyKey: string(c.GetHeader("Idempotency-Key")), SessionId: input.SessionID, Version: input.Version,
	})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusCreated, toPlaced(result.GetTrade()))
}

// orderByRequest B-CHK-05：先查 order 是否已按该请求号建单；没有时看网关幂等记录，
// 原请求仍在处理（含超时后结果未知、占用未过期）返回 processing，前端继续等待而不是换号重下。
func (a *appState) orderByRequest(ctx context.Context, c *app.RequestContext) {
	key := c.Param("key")
	result, err := a.orders.GetByRequest(ctx, &order.ByRequestReq{BuyerId: current(c).uid, IdempotencyKey: key})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	if result != nil {
		c.JSON(http.StatusOK, map[string]any{"status": "created", "trade": toPlaced(result.GetTrade())})
		return
	}
	pending, err := a.idem.InFlight(ctx, userSubject(c), key)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	if pending {
		c.JSON(http.StatusOK, map[string]string{"status": "processing"})
		return
	}
	c.JSON(http.StatusOK, map[string]string{"status": "not_found"})
}

// ---------- 支付（B-PAY-01..03） ----------

// payableTrade 读取本人的交易单；已关闭、已支付或已过付款期限时拒绝付款。
func (a *appState) payableTrade(ctx context.Context, uid int64, tradeNo string) (*order.TradeView, error) {
	trade, err := a.orders.GetTrade(ctx, &order.GetTradeReq{BuyerId: uid, TradeNo: tradeNo})
	if err != nil {
		return nil, err
	}
	switch {
	case trade.GetStatus() == "paid":
		return nil, errs.Business("TRADE_ALREADY_PAID", "订单已经支付过了").With("trade_no", tradeNo)
	case trade.GetStatus() == "closed" || time.Now().UnixMilli() >= trade.GetPayDeadlineMs():
		return nil, errs.Business("TRADE_CLOSED", "订单已超时关闭，库存与优惠券已释放").With("trade_no", tradeNo)
	}
	return trade, nil
}

func (a *appState) cashier(ctx context.Context, c *app.RequestContext) {
	trade, err := a.payableTrade(ctx, current(c).uid, c.Param("no"))
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{
		"trade_no": trade.GetTradeNo(), "pay_cents": trade.GetPayCents(), "pay_deadline": isoTime(trade.GetPayDeadlineMs()),
		"status": trade.GetStatus(), "orders": toTradeOrders(trade.GetOrders()), "channels": paymentChannels,
	})
}

// createPayment B-PAY-02：发起模拟支付，或给仍在支付中的原单重签凭证。
func (a *appState) createPayment(ctx context.Context, c *app.RequestContext) {
	var input struct {
		Channel         string `json:"channel"`
		ResumePaymentNo string `json:"resume_payment_no"`
	}
	if err := c.BindJSON(&input); err != nil || (input.Channel == "") == (input.ResumePaymentNo == "") {
		a.fail(ctx, c, errs.Invalid("请选择支付方式或指定要恢复的原模拟支付单"))
		return
	}
	uid := current(c).uid
	trade, err := a.payableTrade(ctx, uid, c.Param("no"))
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	if len(a.paymockKey) == 0 {
		a.fail(ctx, c, errs.Degraded("mock_payment"))
		return
	}
	var number string
	status := http.StatusCreated
	if input.ResumePaymentNo != "" {
		active, err := a.payments.GetActiveByTrade(ctx, &payment.ByNoReq{No: trade.GetTradeNo()})
		if err != nil && !errs.Is(err, errs.NotFound) {
			a.fail(ctx, c, err)
			return
		}
		// 只签当前交易的原单。即使支付单在回查后关闭，也不能落入创建路径。
		if active == nil || active.GetStatus() != "paying" || active.GetPaymentNo() != input.ResumePaymentNo ||
			active.GetTradeNo() != trade.GetTradeNo() || active.GetAmountCents() != trade.GetPayCents() {
			a.fail(ctx, c, errs.New(http.StatusConflict, "PAYMENT_NOT_RESUMABLE", "原模拟支付单已不可继续，请刷新支付状态"))
			return
		}
		number, status = active.GetPaymentNo(), http.StatusOK
	} else {
		created, err := a.payments.CreatePayment(ctx, &payment.CreatePaymentReq{TradeNo: trade.GetTradeNo(), BuyerId: uid, AmountCents: trade.GetPayCents(), Channel: input.Channel})
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		number = created.GetPaymentNo()
	}
	expires := time.Now().Add(5 * time.Minute)
	if deadline := time.UnixMilli(trade.GetPayDeadlineMs()); deadline.Before(expires) {
		expires = deadline
	}
	token := paymock.ConfirmToken(a.paymockKey, number, trade.GetTradeNo(), expires)
	redirect := "/paymock/pay/" + url.PathEscape(number) + "?confirm=" + url.QueryEscape(token)
	c.Header("Cache-Control", "no-store")
	c.JSON(status, map[string]string{"trade_no": trade.GetTradeNo(), "status": "paying", "payment_no": number, "redirect_url": redirect})
}

// paymentStatus B-PAY-03：交易单状态为准（已付/已关），未结束时取最近一张支付单的状态。
func (a *appState) paymentStatus(ctx context.Context, c *app.RequestContext) {
	trade, err := a.orders.GetTrade(ctx, &order.GetTradeReq{BuyerId: current(c).uid, TradeNo: c.Param("no")})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	body := map[string]any{"trade_no": trade.GetTradeNo(), "pay_cents": trade.GetPayCents(), "first_order_no": trade.GetOrders()[0].GetOrderNo()}
	switch trade.GetStatus() {
	case "paid":
		body["status"] = "succeeded"
	case "closed":
		body["status"] = "closed"
	default:
		latest, err := a.payments.GetActiveByTrade(ctx, &payment.ByNoReq{No: trade.GetTradeNo()})
		switch {
		case errs.Is(err, errs.NotFound):
			body["status"] = "created"
		case err != nil:
			a.fail(ctx, c, err)
			return
		default:
			body["status"], body["payment_no"] = latest.GetStatus(), latest.GetPaymentNo()
			if latest.GetStatus() == "paying" {
				body["resume_available"] = len(a.paymockKey) > 0 && time.Now().UnixMilli() < trade.GetPayDeadlineMs() &&
					latest.GetTradeNo() == trade.GetTradeNo() && latest.GetAmountCents() == trade.GetPayCents()
			}
		}
	}
	c.JSON(http.StatusOK, body)
}

// ---------- 订单（B-ORD-01..07、B-LOG-01） ----------

type orderLineView struct {
	ID         string `json:"id"`
	SkuID      string `json:"sku_id"`
	ProductID  string `json:"product_id"`
	Title      string `json:"title"`
	Image      string `json:"image"`
	SpecLabel  string `json:"spec_label"`
	PriceCents int64  `json:"price_cents"`
	Quantity   int32  `json:"quantity"`
	PayCents   int64  `json:"pay_cents"`
	Refundable bool   `json:"refundable"`
	Reviewed   bool   `json:"reviewed"`
}

type orderSummaryView struct {
	OrderNo     string          `json:"order_no"`
	TradeNo     string          `json:"trade_no"`
	Shop        shopBriefView   `json:"shop"`
	Status      string          `json:"status"`
	Aftersale   string          `json:"aftersale"`
	Lines       []orderLineView `json:"lines"`
	PayCents    int64           `json:"pay_cents"`
	CreatedAt   string          `json:"created_at"`
	PayDeadline *string         `json:"pay_deadline,omitempty"`
	Actions     []string        `json:"actions"`
}

// reviewWindow 完成后可评价的时长，与 order 服务的 to_review 筛选一致。
const reviewWindow = 15 * 24 * time.Hour

func canReviewOrder(s *order.OrderSummary) bool {
	if s.GetStatus() != "completed" || s.GetCompletedAtMs() <= 0 {
		return false
	}
	completed := time.UnixMilli(s.GetCompletedAtMs())
	now := time.Now()
	return !now.Before(completed) && now.Before(completed.Add(reviewWindow))
}

// orderActions 按状态给出买家可执行的操作，前端只按它渲染按钮。
func orderActions(s *order.OrderSummary) []string {
	switch s.GetStatus() {
	case "pending_payment":
		return []string{"pay", "cancel"}
	case "paid":
		return []string{"remind", "aftersale", "rebuy"}
	case "shipped":
		return []string{"track", "confirm", "aftersale"}
	case "completed":
		if canReviewOrder(s) && slices.ContainsFunc(s.GetLines(), func(line *order.OrderLine) bool { return !line.GetReviewed() }) {
			return []string{"review", "track", "aftersale", "rebuy", "delete"}
		}
		return []string{"track", "aftersale", "rebuy", "delete"}
	}
	return []string{"rebuy", "delete"}
}

func toOrderSummary(s *order.OrderSummary, shop shopBriefView) orderSummaryView {
	view := orderSummaryView{OrderNo: s.GetOrderNo(), TradeNo: s.GetTradeNo(), Shop: shop, Status: s.GetStatus(), Aftersale: s.GetAftersaleStatus(),
		Lines: make([]orderLineView, 0, len(s.GetLines())), PayCents: s.GetPayCents(), CreatedAt: isoTime(s.GetCreatedAtMs()), PayDeadline: isoPtr(s.PayDeadlineMs), Actions: orderActions(s)}
	// 已付款之后、售后未在进行且仍有未退金额的行可以申请售后；可退上限与期限以售后服务的资格校验为准。
	afterPaid := s.GetStatus() == "paid" || s.GetStatus() == "shipped" || s.GetStatus() == "completed"
	for _, line := range s.GetLines() {
		view.Lines = append(view.Lines, orderLineView{
			ID: idString(line.GetId()), SkuID: idString(line.GetSkuId()), ProductID: idString(line.GetSpuId()), Title: line.GetTitle(), Image: line.GetImage(),
			SpecLabel: line.GetSpecLabel(), PriceCents: line.GetPriceCents(), Quantity: line.GetQuantity(), PayCents: line.GetPayCents(),
			Refundable: afterPaid && s.GetAftersaleStatus() != "in_progress" && line.GetPayCents() > line.GetRefundedCents(),
			Reviewed:   s.GetStatus() != "completed" || line.GetReviewed(),
		})
	}
	return view
}

func (a *appState) listOrders(ctx context.Context, c *app.RequestContext) {
	req := &order.ListOrdersReq{BuyerId: current(c).uid, Limit: orderPageSize}
	if status := c.Query("status"); status != "" && status != "all" {
		req.Status = &status
	}
	if cursor := c.Query("cursor"); cursor != "" {
		req.Cursor = &cursor
	}
	result, err := a.orders.ListOrders(ctx, req)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	names := map[int64]string{}
	for _, entry := range result.GetItems() {
		for _, o := range entry.GetOrders() {
			names[o.GetShopId()] = o.GetShopName()
		}
	}
	briefs, err := a.shopBriefs(ctx, names)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]map[string]any, 0, len(result.GetItems()))
	for _, entry := range result.GetItems() {
		orders := make([]orderSummaryView, 0, len(entry.GetOrders()))
		for _, o := range entry.GetOrders() {
			orders = append(orders, toOrderSummary(o, briefs[o.GetShopId()]))
		}
		item := map[string]any{"key": entry.GetKey(), "trade_no": entry.GetTradeNo(), "merged": entry.GetMerged(), "pay_cents": entry.GetPayCents(), "orders": orders}
		if entry.PayDeadlineMs != nil {
			item["pay_deadline"] = isoTime(entry.GetPayDeadlineMs())
		}
		items = append(items, item)
	}
	page := map[string]any{"items": items, "has_more": result.GetHasMore()}
	if result.NextCursor != nil {
		page["next_cursor"] = result.GetNextCursor()
	}
	c.JSON(http.StatusOK, page)
}

type trackingEventView struct {
	Time        string `json:"time"`
	Status      string `json:"status"`
	Description string `json:"description"`
}

type shipmentView struct {
	Carrier   string              `json:"carrier"`
	WaybillNo string              `json:"waybill_no"`
	Events    []trackingEventView `json:"events"`
}

// shipment 订单的运单与轨迹（最新在前）；还没有运单返回 nil。
func (a *appState) shipment(ctx context.Context, orderNo string) (*shipmentView, error) {
	ship, err := a.shipments.GetByOrder(ctx, &logistics.ByOrderReq{OrderNo: orderNo})
	if errs.Is(err, errs.NotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	track, err := a.shipments.GetTracking(ctx, &logistics.ByWaybillReq{WaybillNo: ship.GetWaybillNo(), Carrier: ship.GetCarrier()})
	if err != nil {
		return nil, err
	}
	view := &shipmentView{Carrier: ship.GetCarrier(), WaybillNo: ship.GetWaybillNo(), Events: make([]trackingEventView, 0, len(track.GetEvents()))}
	for i := len(track.GetEvents()) - 1; i >= 0; i-- {
		ev := track.GetEvents()[i]
		view.Events = append(view.Events, trackingEventView{Time: isoTime(ev.GetEventTimeMs()), Status: trackingLabel[ev.GetEventCode()], Description: ev.GetDescription()})
	}
	return view, nil
}

// loadOrder 读取本人的订单详情（order 按买家分片校验归属）并补齐店铺卡片。
func (a *appState) loadOrder(ctx context.Context, uid int64, orderNo string) (*order.OrderDetail, shopBriefView, error) {
	detail, err := a.orders.GetOrder(ctx, &order.OrderRef{BuyerId: uid, OrderNo: orderNo})
	if err != nil {
		return nil, shopBriefView{}, err
	}
	sum := detail.GetSummary()
	briefs, err := a.shopBriefs(ctx, map[int64]string{sum.GetShopId(): sum.GetShopName()})
	if err != nil {
		return nil, shopBriefView{}, err
	}
	return detail, briefs[sum.GetShopId()], nil
}

func (a *appState) respondSummary(ctx context.Context, c *app.RequestContext, orderNo string) {
	detail, shop, err := a.loadOrder(ctx, current(c).uid, orderNo)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, toOrderSummary(detail.GetSummary(), shop))
}

type discountView struct {
	Label       string `json:"label"`
	AmountCents int64  `json:"amount_cents"`
}

type timelineView struct {
	Status string `json:"status"`
	Time   string `json:"time"`
}

// orderDetailView 与 contracts OrderDetail 加买家端扩展字段（close_reason、交易单合计）一致。
type orderDetailView struct {
	orderSummaryView
	Address         addressView    `json:"address"`
	Price           priceView      `json:"price"`
	Discounts       []discountView `json:"discounts"`
	Remark          *string        `json:"remark,omitempty"`
	PaidAt          *string        `json:"paid_at,omitempty"`
	ShippedAt       *string        `json:"shipped_at,omitempty"`
	CompletedAt     *string        `json:"completed_at,omitempty"`
	AutoConfirmAt   *string        `json:"auto_confirm_at,omitempty"`
	ClosedAt        *string        `json:"closed_at,omitempty"`
	CloseReason     *string        `json:"close_reason,omitempty"`
	Shipment        *shipmentView  `json:"shipment,omitempty"`
	Timeline        []timelineView `json:"timeline"`
	TradePayCents   int64          `json:"trade_pay_cents"`
	TradeOrderCount int32          `json:"trade_order_count"`
}

func (a *appState) getOrder(ctx context.Context, c *app.RequestContext) {
	detail, shop, err := a.loadOrder(ctx, current(c).uid, c.Param("no"))
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	sum := detail.GetSummary()
	view := orderDetailView{
		orderSummaryView: toOrderSummary(sum, shop), Address: toAddressView(detail.GetAddress()), Price: toPrice(detail.GetPrice()),
		Discounts: make([]discountView, 0, len(detail.GetDiscounts())), Remark: detail.Remark,
		PaidAt: isoPtr(detail.PaidAtMs), ShippedAt: isoPtr(detail.ShippedAtMs), CompletedAt: isoPtr(sum.CompletedAtMs), ClosedAt: isoPtr(detail.ClosedAtMs),
		CloseReason: detail.CloseReason, Timeline: make([]timelineView, 0, len(detail.GetTimeline())),
		TradePayCents: detail.GetTradePayCents(), TradeOrderCount: detail.GetTradeOrderCount(),
	}
	if sum.GetStatus() == "shipped" {
		view.AutoConfirmAt = isoPtr(detail.AutoConfirmAtMs)
	}
	for _, d := range detail.GetDiscounts() {
		view.Discounts = append(view.Discounts, discountView{Label: discountLabel[d.GetKind()], AmountCents: d.GetAmountCents()})
	}
	for _, step := range detail.GetTimeline() {
		view.Timeline = append(view.Timeline, timelineView{Status: step.GetStatus(), Time: isoTime(step.GetAtMs())})
	}
	if sum.GetStatus() == "shipped" || sum.GetStatus() == "completed" {
		if view.Shipment, err = a.shipment(ctx, sum.GetOrderNo()); err != nil {
			a.fail(ctx, c, err)
			return
		}
	}
	c.JSON(http.StatusOK, view)
}

// orderTracking B-LOG-01：先按买家读订单校验归属，再取运单轨迹。
func (a *appState) orderTracking(ctx context.Context, c *app.RequestContext) {
	detail, err := a.orders.GetOrder(ctx, &order.OrderRef{BuyerId: current(c).uid, OrderNo: c.Param("no")})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	ship, err := a.shipment(ctx, detail.GetSummary().GetOrderNo())
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	if ship == nil {
		a.fail(ctx, c, errs.New(http.StatusNotFound, "NOT_FOUND", "商家还没有发货，暂无物流信息"))
		return
	}
	c.JSON(http.StatusOK, ship)
}

func (a *appState) cancelOrder(ctx context.Context, c *app.RequestContext) {
	var input struct {
		Reason string `json:"reason"`
	}
	if body, err := c.Body(); err != nil || (len(body) > 0 && json.Unmarshal(body, &input) != nil) {
		a.fail(ctx, c, errs.Invalid("取消参数不合法"))
		return
	}
	no := c.Param("no")
	if _, err := a.orders.CancelByBuyer(ctx, &order.CancelReq{BuyerId: current(c).uid, OrderNo: no, Reason: &input.Reason}); err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.respondSummary(ctx, c, no)
}

func (a *appState) confirmReceipt(ctx context.Context, c *app.RequestContext) {
	no := c.Param("no")
	if _, err := a.orders.ConfirmReceipt(ctx, &order.OrderRef{BuyerId: current(c).uid, OrderNo: no}); err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.respondSummary(ctx, c, no)
}

func (a *appState) remindShip(ctx context.Context, c *app.RequestContext) {
	if _, err := a.orders.RemindShip(ctx, &order.OrderRef{BuyerId: current(c).uid, OrderNo: c.Param("no")}); err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]bool{"reminded": true})
}

// rebuy B-ORD-06：按当前可买上限逐个加入购物车，下架或缺货的列入 skipped。
func (a *appState) rebuy(ctx context.Context, c *app.RequestContext) {
	uid := current(c).uid
	result, err := a.orders.Rebuy(ctx, &order.OrderRef{BuyerId: uid, OrderNo: c.Param("no")})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	added, skipped := []string{}, []string{}
	var count int32
	for _, it := range result.GetItems() {
		snapshot, limit, err := a.sellable(ctx, it.GetSkuId())
		if e, ok := errs.As(err); ok && (e.Code == "ITEM_UNAVAILABLE" || e.Code == "INVENTORY_INSUFFICIENT") {
			skipped = append(skipped, it.GetTitle())
			continue
		}
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		res, err := a.carts.Add(ctx, &cart.AddReq{UserId: uid, Item: &cart.CartItemInput{
			SkuId: it.GetSkuId(), Quantity: it.GetQuantity(), SpuId: snapshot.GetSpuId(), ShopId: snapshot.GetShopId(), Title: snapshot.GetTitle(),
			Image: snapshot.GetImage(), PriceCents: snapshot.GetPriceCents(), PurchaseLimit: limit,
		}})
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		added, count = append(added, it.GetTitle()), res.GetCount()
	}
	if len(added) == 0 {
		cnt, err := a.carts.Count(ctx, &cart.ByUserReq{UserId: uid})
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		count = cnt.GetCount()
	}
	c.JSON(http.StatusOK, map[string]any{"added": added, "skipped": skipped, "count": count})
}

func (a *appState) deleteOrder(ctx context.Context, c *app.RequestContext) {
	if _, err := a.orders.DeleteOrder(ctx, &order.OrderRef{BuyerId: current(c).uid, OrderNo: c.Param("no")}); err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
