package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	order "github.com/Zesadv7/voyacart-agent/api/gen/order"
	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/sharding"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

// stubProducts 按 sku 返回快照；price 可在测试中改价。
type stubProducts struct {
	mu    sync.Mutex
	items map[int64]*product.SkuSnapshot
}

func (p *stubProducts) GetSkus(_ context.Context, req *product.GetSkusReq) (*product.SkuSnapshots, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := &product.SkuSnapshots{}
	for _, id := range req.GetSkuIds() {
		if sk, ok := p.items[id]; ok {
			copied := *sk
			out.Items = append(out.Items, &copied)
		}
	}
	return out, nil
}

func snap(sku, spu, shop int64, shopName string, price int64, state string, commission int32) *product.SkuSnapshot {
	label := "标准"
	return &product.SkuSnapshot{SkuId: sku, SpuId: spu, ShopId: shop, Title: fmt.Sprintf("商品%d", sku), Image: "img", Spec: `{"款式":"标准"}`,
		PriceCents: price, PurchaseLimit: 10, SpecLabel: &label, StockState: &state, ShopName: &shopName, CommissionRateBp: &commission}
}

// stubCoupons：店铺 10 有一张满 100 减 10 的券（id 501，模板 51），平台有一张满 200 减 20（id 601，模板 61）。
type stubCoupons struct {
	mu        sync.Mutex
	override  *marketing.QuoteResp // 非空时直接返回，模拟版本不一致的营销服务
	locked    map[string][]int64
	lockedID  map[string][]int64
	unlocked  map[string]bool
	lockErr   error
	lastQuote *marketing.QuoteReq
	lastLock  *marketing.LockReq
}

func (c *stubCoupons) Quote(_ context.Context, req *marketing.QuoteReq) (*marketing.QuoteResp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastQuote = req
	if c.override != nil {
		return c.override, nil
	}
	resp := &marketing.QuoteResp{}
	var after int64
	for _, shop := range req.GetShops() {
		q := &marketing.ShopQuote{ShopId: shop.GetShopId(), Coupons: []*marketing.CouponOption{}}
		if shop.GetShopId() == 10 {
			opt := &marketing.CouponOption{UserCouponId: 501, TemplateId: 51, Title: "满100减10", Applicable: shop.GetItemsCents() >= 10000}
			if opt.Applicable {
				opt.DiscountCents = 1000
			}
			q.Coupons = append(q.Coupons, opt)
			if opt.Applicable && !shop.GetNoCoupon() {
				q.SelectedCouponId, q.DiscountCents = &opt.UserCouponId, opt.DiscountCents
			}
		}
		after += shop.GetItemsCents() - q.DiscountCents
		resp.Shops = append(resp.Shops, q)
	}
	opt := &marketing.CouponOption{UserCouponId: 601, TemplateId: 61, Title: "满200减20", Applicable: after >= 20000}
	if opt.Applicable {
		opt.DiscountCents = 2000
	}
	resp.PlatformCoupons = []*marketing.CouponOption{opt}
	if opt.Applicable && !req.GetNoPlatformCoupon() {
		resp.SelectedPlatformCouponId, resp.PlatformDiscountCents = &opt.UserCouponId, opt.DiscountCents
	}
	return resp, nil
}

func (c *stubCoupons) Lock(_ context.Context, req *marketing.LockReq) (*marketing.LockResp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lockErr != nil {
		return nil, c.lockErr
	}
	c.lastLock = req
	c.locked[req.GetTradeNo()] = req.GetTemplateIds()
	c.lockedID[req.GetTradeNo()] = req.GetCouponIds()
	return &marketing.LockResp{}, nil
}

func (c *stubCoupons) Unlock(_ context.Context, req *marketing.ByTradeReq) (*marketing.Empty, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unlocked[req.GetTradeNo()] = true
	return &marketing.Empty{}, nil
}

type stubAddresses struct{}

func (stubAddresses) ListAddresses(_ context.Context, req *user.UserRef) (*user.ListAddressesResp, error) {
	if req.GetUserId() != buyer {
		return &user.ListAddressesResp{}, nil
	}
	return &user.ListAddressesResp{Items: []*user.Address{
		{Id: 1, Receiver: "林雾", PhoneMasked: "138****5678", Region: "上海市 浦东新区", Detail: "世纪大道 1 号", IsDefault: true},
		{Id: 2, Receiver: "林雾", PhoneMasked: "138****5678", Region: "杭州市 西湖区", Detail: "文三路 2 号"},
	}}, nil
}

func (stubAddresses) GetAddressSnapshot(_ context.Context, req *user.AddressRef) (*user.AddressSnapshot, error) {
	if req.GetId() == missingAddress {
		return nil, errs.NotFound
	}
	if req.GetId() == 2 {
		return &user.AddressSnapshot{Id: 2, Receiver: "林雾", Phone: "13812345678", Region: "杭州市 西湖区", Detail: "文三路 2 号"}, nil
	}
	return &user.AddressSnapshot{Id: req.GetId(), Receiver: "林雾", Phone: "13812345678", Region: "上海市 浦东新区", Detail: "世纪大道 1 号"}, nil
}

type checkoutFixture struct {
	s        *Service
	products *stubProducts
	coupons  *stubCoupons
	stock    *fakeStock
	box      *pii.Box
}

func newCheckout(t *testing.T) *checkoutFixture {
	t.Helper()
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, _, _ := newService(t, stock)
	rdb, prefix := testkit.Redis(t)
	box, err := pii.New(map[uint16][]byte{1: make([]byte, 32)}, 1, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	f := &checkoutFixture{s: s, stock: stock, box: box,
		products: &stubProducts{items: map[int64]*product.SkuSnapshot{
			1: snap(1, 100, 10, "声学工坊", 8000, "in_stock", 500),
			2: snap(2, 101, 10, "声学工坊", 3000, "low", 500),
			3: snap(3, 102, 20, "居家研究所", 12000, "in_stock", 800),
			4: snap(4, 103, 20, "居家研究所", 500, "out", 800),
		}},
		coupons: &stubCoupons{locked: map[string][]int64{}, lockedID: map[string][]int64{}, unlocked: map[string]bool{}},
	}
	s.Checkout = &Checkout{Redis: rdb, Prefix: prefix, Products: f.products, Coupons: f.coupons, Addresses: stubAddresses{}, PII: box}
	return f
}

func (f *checkoutFixture) create(t *testing.T) *order.CheckoutView {
	t.Helper()
	view, err := f.s.CreateCheckout(context.Background(), &order.CreateCheckoutReq{BuyerId: buyer, Source: "cart", Items: []*order.CheckoutItem{
		{SkuId: 1, Quantity: 1}, {SkuId: 2, Quantity: 1}, {SkuId: 3, Quantity: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return view
}

// 结算会话：两店分组、店铺券每店最优、平台券按店铺券后金额分到店铺再分到行，尾差落在最后一行。
func TestCheckoutPricingAndAllocation(t *testing.T) {
	f := newCheckout(t)
	view := f.create(t)
	// 店铺 10：8000+3000=11000，满 100 减 10 → 10000；店铺 20：12000，不包邮门槛满足（≥9900）。
	// 平台券 2000 按 10000:12000 分：店铺 10 得 909，店铺 20 得 1091。
	if len(view.GetShops()) != 2 || view.GetShops()[0].GetShopName() != "声学工坊" || view.GetAddress().GetId() != 1 {
		t.Fatalf("view = %+v", view)
	}
	s10, s20 := view.GetShops()[0], view.GetShops()[1]
	if s10.GetSelectedCouponId() != 501 || s10.GetPlatformShareCents() != 909 || s20.GetPlatformShareCents() != 1091 || s10.GetShippingCents() != 0 {
		t.Fatalf("shops = %+v / %+v", s10, s20)
	}
	// 行分摊：店铺券 1000 按 8000:3000 → 727 / 273；平台 909 → 661 / 248。
	if s10.GetLines()[0].GetDiscountCents() != 727+661 || s10.GetLines()[1].GetDiscountCents() != 273+248 {
		t.Fatalf("lines = %+v", s10.GetLines())
	}
	price := view.GetPrice()
	if price.GetItemsCents() != 23000 || price.GetShopDiscountCents() != 1000 || price.GetPlatformDiscountCents() != 2000 ||
		price.GetShippingCents() != 0 || price.GetPayableCents() != 20000 || s10.GetSubtotalCents()+s20.GetSubtotalCents() != 20000 {
		t.Fatalf("price = %+v", price)
	}
	if len(view.GetWarnings()) != 1 || view.GetVersion() == "" || view.GetExpiresAtMs() == 0 {
		t.Fatalf("warnings/version = %v %q", view.GetWarnings(), view.GetVersion())
	}
	got, err := f.s.GetCheckout(context.Background(), &order.CheckoutRef{BuyerId: buyer, SessionId: view.GetId()})
	if err != nil || got.GetVersion() != view.GetVersion() {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if _, err := f.s.GetCheckout(context.Background(), &order.CheckoutRef{BuyerId: buyer + 1, SessionId: view.GetId()}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他人会话应不可见: %v", err)
	}
}

// 营销试算越界（店铺券抵满、平台券超过券后合计 − 店铺数）时结算返回错误，不 panic。
func TestCheckoutRejectsOverCappedQuote(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	items := []*order.CheckoutItem{{SkuId: 3, Quantity: 1}}
	f.coupons.override = &marketing.QuoteResp{Shops: []*marketing.ShopQuote{{ShopId: 20, DiscountCents: 12000}}}
	if _, err := f.s.CreateCheckout(ctx, &order.CreateCheckoutReq{BuyerId: buyer, Source: "buy_now", Items: items}); err == nil {
		t.Fatal("店铺券抵满应拒绝")
	}
	f.coupons.override = &marketing.QuoteResp{Shops: []*marketing.ShopQuote{{ShopId: 20}}, PlatformDiscountCents: 12000}
	if _, err := f.s.CreateCheckout(ctx, &order.CreateCheckoutReq{BuyerId: buyer, Source: "buy_now", Items: items}); err == nil {
		t.Fatal("平台券超过券后合计 − 1 分应拒绝")
	}
	f.coupons.override = &marketing.QuoteResp{Shops: []*marketing.ShopQuote{{ShopId: 20}}, PlatformDiscountCents: 11999}
	view, err := f.s.CreateCheckout(ctx, &order.CreateCheckoutReq{BuyerId: buyer, Source: "buy_now", Items: items})
	if err != nil || view.GetPrice().GetPayableCents() != 1 {
		t.Fatalf("恰好留 1 分应通过: %+v, %v", view.GetPrice(), err)
	}
}

func TestCheckoutRejectsUnavailable(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		items []*order.CheckoutItem
		code  string
	}{
		"缺货":  {[]*order.CheckoutItem{{SkuId: 4, Quantity: 1}}, "INVENTORY_INSUFFICIENT"},
		"下架":  {[]*order.CheckoutItem{{SkuId: 9, Quantity: 1}}, "ITEM_UNAVAILABLE"},
		"超限购": {[]*order.CheckoutItem{{SkuId: 1, Quantity: 11}}, "QUANTITY_EXCEEDED"},
		"空":   {nil, "CART_EMPTY"},
	} {
		_, err := f.s.CreateCheckout(ctx, &order.CreateCheckoutReq{BuyerId: buyer, Source: "buy_now", Items: tc.items})
		if e, ok := errs.As(err); !ok || e.Code != tc.code {
			t.Fatalf("%s: err = %v, want %s", name, err, tc.code)
		}
	}
}

// 价格试算与结算同一套定价：金额与结算会话一致，不写会话、不锁券；商品校验与结算相同。
func TestQuotePriceMatchesCheckoutWithoutSideEffects(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	items := []*order.CheckoutItem{{SkuId: 1, Quantity: 1}, {SkuId: 2, Quantity: 1}, {SkuId: 3, Quantity: 1}}
	price, err := f.s.QuotePrice(ctx, &order.QuotePriceReq{BuyerId: buyer, Items: items})
	if err != nil {
		t.Fatal(err)
	}
	if price.GetItemsCents() != 23000 || price.GetShopDiscountCents() != 1000 || price.GetPlatformDiscountCents() != 2000 ||
		price.GetShippingCents() != 0 || price.GetPayableCents() != 20000 {
		t.Fatalf("试算 = %+v", price)
	}
	small, err := f.s.QuotePrice(ctx, &order.QuotePriceReq{BuyerId: buyer, Items: []*order.CheckoutItem{{SkuId: 2, Quantity: 1}}})
	if err != nil || small.GetShippingCents() != 800 || small.GetPayableCents() != 3800 {
		t.Fatalf("不满包邮 = %+v, %v", small, err)
	}
	keys, err := f.s.Checkout.Redis.Keys(ctx, f.s.Checkout.Prefix+"chk:*").Result()
	if err != nil || len(keys) != 0 || len(f.coupons.locked) != 0 {
		t.Fatalf("试算不应写会话或锁券: keys=%v locked=%v err=%v", keys, f.coupons.locked, err)
	}
	for name, tc := range map[string]struct {
		items []*order.CheckoutItem
		code  string
	}{
		"缺货":  {[]*order.CheckoutItem{{SkuId: 4, Quantity: 1}}, "INVENTORY_INSUFFICIENT"},
		"超限购": {[]*order.CheckoutItem{{SkuId: 1, Quantity: 11}}, "QUANTITY_EXCEEDED"},
		"重复":  {[]*order.CheckoutItem{{SkuId: 1, Quantity: 1}, {SkuId: 1, Quantity: 2}}, "INVALID_ARGUMENT"},
		"空":   {nil, "CART_EMPTY"},
	} {
		_, err := f.s.QuotePrice(ctx, &order.QuotePriceReq{BuyerId: buyer, Items: tc.items})
		if e, ok := errs.As(err); !ok || e.Code != tc.code {
			t.Fatalf("%s: err = %v, want %s", name, err, tc.code)
		}
	}
}

// 修改会话：旧版本被拒（412）；不用券、换地址、留言、改数量后生成新版本。
func TestUpdateCheckoutVersioning(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	view := f.create(t)
	addr := int64(2)
	none := int64(0)
	next, err := f.s.UpdateCheckout(ctx, &order.UpdateCheckoutReq{BuyerId: buyer, SessionId: view.GetId(), Version: view.GetVersion(),
		AddressId: &addr, ShopCoupons: map[int64]int64{10: 0}, PlatformCouponId: &none, Remarks: map[int64]string{20: "放门口"},
		Items: []*order.CheckoutItem{{SkuId: 2, Quantity: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	if next.GetVersion() == view.GetVersion() || next.GetAddress().GetId() != 2 || next.GetShops()[0].SelectedCouponId != nil ||
		next.SelectedPlatformCouponId != nil || next.GetShops()[1].GetRemark() != "放门口" || next.GetPrice().GetPayableCents() != 26000 {
		t.Fatalf("next = %+v", next)
	}
	_, err = f.s.UpdateCheckout(ctx, &order.UpdateCheckoutReq{BuyerId: buyer, SessionId: view.GetId(), Version: view.GetVersion(), AddressId: &addr})
	if !errs.Is(err, errs.VersionMismatch) {
		t.Fatalf("旧版本应 412: %v", err)
	}
	other := int64(99)
	if _, err := f.s.UpdateCheckout(ctx, &order.UpdateCheckoutReq{BuyerId: buyer, SessionId: view.GetId(), Version: next.GetVersion(), AddressId: &other}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他人地址应拒绝: %v", err)
	}
	if _, err := f.s.UpdateCheckout(ctx, &order.UpdateCheckoutReq{BuyerId: buyer, SessionId: "CKmissing", Version: "x"}); err == nil {
		t.Fatal("过期会话应拒绝")
	}
}

// 提交订单：锁券按模板、订单行写入优惠分摊与佣金费率、收货地址加密落库；同一请求号重复提交返回同一交易，会话用完即删。
func TestPlaceOrderFromCheckout(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	view := f.create(t)
	req := &order.PlaceOrderReq{BuyerId: buyer, IdempotencyKey: "place-1", SessionId: view.GetId(), Version: view.GetVersion()}
	res, err := f.s.PlaceOrder(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	trade := res.GetTrade()
	if trade.GetPayCents() != 20000 || len(trade.GetOrders()) != 2 || trade.GetOrders()[0].GetShopName() == "" {
		t.Fatalf("trade = %+v", trade)
	}
	if got := f.coupons.locked[trade.GetTradeNo()]; len(got) != 2 || got[0] != 51 || got[1] != 61 {
		t.Fatalf("锁券模板 = %v", got)
	}
	if got := f.coupons.lockedID[trade.GetTradeNo()]; len(got) != 2 || got[0] != 501 || got[1] != 601 {
		t.Fatalf("锁定的券应是试算选中的那几张: %v", got)
	}
	again, err := f.s.PlaceOrder(ctx, req)
	if err != nil || again.GetTrade().GetTradeNo() != trade.GetTradeNo() {
		t.Fatalf("同一请求号应返回同一交易: %+v, %v", again, err)
	}
	if _, err := f.s.GetCheckout(ctx, &order.CheckoutRef{BuyerId: buyer, SessionId: view.GetId()}); err == nil {
		t.Fatal("下单后会话应删除")
	}
	_, err = f.s.PlaceOrder(ctx, &order.PlaceOrderReq{BuyerId: buyer, IdempotencyKey: "place-2", SessionId: view.GetId(), Version: view.GetVersion()})
	if e, ok := errs.As(err); !ok || e.Code != "CHECKOUT_EXPIRED" {
		t.Fatalf("会话用完后换请求号应拒绝: %v", err)
	}

	shard := f.s.router.ByBuyer(buyer)
	var subsidy, commission, pay int64
	var receiver []byte
	var shopName string
	for _, o := range trade.GetOrders() {
		if o.GetShopId() != 10 {
			continue
		}
		if err := shard.DB.QueryRowContext(ctx, `SELECT shop_name, platform_subsidy_cents, commission_cents, pay_cents, receiver FROM `+shard.Table("shop_order")+` WHERE order_no=?`, o.GetOrderNo()).
			Scan(&shopName, &subsidy, &commission, &pay, &receiver); err != nil {
			t.Fatal(err)
		}
		// 佣金基数 = 行金额 − 店铺券分摊：(8000−727)×5% = 363.65 → 364；(3000−273)×5% = 136.35 → 136。
		if shopName != "声学工坊" || subsidy != 909 || commission != 364+136 || pay != 11000-1000-909 {
			t.Fatalf("店铺单 = %s %d %d %d", shopName, subsidy, commission, pay)
		}
		plain, err := f.box.Open(receiver, receiverAAD(buyer))
		if err != nil {
			t.Fatal(err)
		}
		var addr map[string]string
		if err := json.Unmarshal([]byte(plain), &addr); err != nil || addr["phone"] != "13812345678" {
			t.Fatalf("收货地址 = %s, %v", plain, err)
		}
		var alloc, linePay int64
		var rate int32
		if err := shard.DB.QueryRowContext(ctx, `SELECT discount_alloc_cents, pay_cents, commission_rate_bp FROM `+shard.Table("order_item")+` WHERE order_no=? AND sku_id=1`, o.GetOrderNo()).
			Scan(&alloc, &linePay, &rate); err != nil {
			t.Fatal(err)
		}
		if alloc != 727+661 || linePay != 8000-alloc || rate != 500 {
			t.Fatalf("订单行 = %d %d %d", alloc, linePay, rate)
		}
		var discounts int
		if err := shard.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+shard.Table("order_discount")+` WHERE order_no=?`, o.GetOrderNo()).Scan(&discounts); err != nil || discounts != 2 {
			t.Fatalf("优惠明细 = %d, %v", discounts, err)
		}
	}
	if shopName == "" {
		t.Fatal("没有找到店铺 10 的订单")
	}
}

// 提交前价格变化：返回 PRICE_CHANGED 并带前后金额，会话更新为新版本，旧版本再提交得到 412。
func TestPlaceOrderPriceChanged(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	view := f.create(t)
	f.products.mu.Lock()
	f.products.items[3].PriceCents = 13000
	f.products.mu.Unlock()
	_, err := f.s.PlaceOrder(ctx, &order.PlaceOrderReq{BuyerId: buyer, IdempotencyKey: "pc-1", SessionId: view.GetId(), Version: view.GetVersion()})
	e, ok := errs.As(err)
	if !ok || e.Code != "PRICE_CHANGED" || e.Details["before_cents"] != int64(20000) || e.Details["after_cents"] != int64(21000) {
		t.Fatalf("err = %v %+v", err, e)
	}
	fresh, err := f.s.GetCheckout(ctx, &order.CheckoutRef{BuyerId: buyer, SessionId: view.GetId()})
	if err != nil || fresh.GetVersion() == view.GetVersion() || fresh.GetPrice().GetPayableCents() != 21000 {
		t.Fatalf("fresh = %+v, %v", fresh, err)
	}
	if _, err := f.s.PlaceOrder(ctx, &order.PlaceOrderReq{BuyerId: buyer, IdempotencyKey: "pc-2", SessionId: view.GetId(), Version: view.GetVersion()}); !errs.Is(err, errs.VersionMismatch) {
		t.Fatalf("旧版本应 412: %v", err)
	}
	if len(f.stock.reserved) != 0 {
		t.Fatal("价格变化不应预占库存")
	}
}

// 锁券失败：释放本次预占并解锁，原样返回券不可用。
func TestPlaceOrderCouponLockFailureUndoes(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	view := f.create(t)
	f.coupons.lockErr = errs.Business("COUPON_UNAVAILABLE", "部分券不可用")
	_, err := f.s.PlaceOrder(ctx, &order.PlaceOrderReq{BuyerId: buyer, IdempotencyKey: "lock-1", SessionId: view.GetId(), Version: view.GetVersion()})
	if e, ok := errs.As(err); !ok || e.Code != "COUPON_UNAVAILABLE" {
		t.Fatalf("err = %v", err)
	}
	if len(f.stock.reserved) != 1 || len(f.stock.released) != 1 || len(f.coupons.unlocked) != 1 {
		t.Fatalf("预占 %v 释放 %v 解锁 %v", f.stock.reserved, f.stock.released, f.coupons.unlocked)
	}
	if res, err := f.s.GetByRequest(ctx, &order.ByRequestReq{BuyerId: buyer, IdempotencyKey: "lock-1"}); err != nil || res != nil {
		t.Fatalf("不应建单: %+v, %v", res, err)
	}
}

func TestPlaceOrderNeedsAddress(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	view, err := f.s.CreateCheckout(ctx, &order.CreateCheckoutReq{BuyerId: buyer + 64, Source: "buy_now", Items: []*order.CheckoutItem{{SkuId: 1, Quantity: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if view.Address != nil || view.GetShops()[0].GetShippingCents() != 800 {
		t.Fatalf("view = %+v", view)
	}
	_, err = f.s.PlaceOrder(ctx, &order.PlaceOrderReq{BuyerId: buyer + 64, IdempotencyKey: "addr-1", SessionId: view.GetId(), Version: view.GetVersion()})
	if e, ok := errs.As(err); !ok || e.Code != "ADDRESS_REQUIRED" {
		t.Fatalf("err = %v", err)
	}
}

// 不访问 Redis/MySQL，核对服务端 SKU 快照给营销的 SPU 和金额，以及两级券分摊。
func TestScopedCouponLinePricing(t *testing.T) {
	ctx := t.Context()
	skuFacts := &stubProducts{items: map[int64]*product.SkuSnapshot{
		1: snap(1, 100, 10, "店铺", 8000, "in_stock", 500),
		2: snap(2, 101, 10, "店铺", 3000, "in_stock", 500),
		3: snap(3, 100, 10, "店铺", 2000, "in_stock", 500),
	}}
	coupon := &marketing.CouponOption{UserCouponId: 501, TemplateId: 51, DiscountCents: 1000, Applicable: true, ProductIds: []int64{100}}
	cp := &stubCoupons{override: &marketing.QuoteResp{Shops: []*marketing.ShopQuote{
		{ShopId: 10, SelectedCouponId: &coupon.UserCouponId, DiscountCents: 1000, Coupons: []*marketing.CouponOption{coupon}},
	}, PlatformDiscountCents: 1200}}
	s := &Service{Checkout: &Checkout{Products: skuFacts, Coupons: cp}}
	sess, err := newSession(buyer, "buy_now", []*order.CheckoutItem{{SkuId: 1, Quantity: 1}, {SkuId: 2, Quantity: 1}, {SkuId: 3, Quantity: 2}})
	if err != nil {
		t.Fatal(err)
	}
	price := func() error {
		snaps, err := s.checkoutSkus(ctx, sess)
		if err != nil {
			return err
		}
		return s.priceWithAddress(ctx, sess, nil, "", snaps)
	}
	if err := price(); err != nil {
		t.Fatal(err)
	}
	quoted := cp.lastQuote.GetShops()[0]
	if quoted.GetItemsCents() != 15000 || len(quoted.GetItems()) != 3 || quoted.GetItems()[1].GetSpuId() != 101 || quoted.GetItems()[2].GetSpuId() != 100 || quoted.GetItems()[2].GetAmountCents() != 4000 {
		t.Fatalf("未按商品事实传递试算行：%+v", quoted)
	}
	lines := sess.Plan.Shops[0].Lines
	if !slices.Equal(sess.Plan.Shops[0].CouponProductIDs, []int64{100}) || lines[0].ShopDiscount != 667 || lines[1].ShopDiscount != 0 || lines[2].ShopDiscount != 333 ||
		lines[0].PlatformDiscount+lines[1].PlatformDiscount+lines[2].PlatformDiscount != 1200 || lines[1].PlatformDiscount <= 0 || sess.Plan.PayableCents != 12800 {
		t.Fatalf("优惠分摊不符：%+v", sess.Plan)
	}
	before := sess.View.Version
	coupon.ProductIds = []int64{101}
	if err := price(); err != nil {
		t.Fatal(err)
	}
	if sess.View.Version == before || sess.Plan.Shops[0].Lines[1].ShopDiscount != 1000 {
		t.Fatalf("范围变更未刷新版本/分摊：%+v", sess.Plan)
	}
	cp.override.Shops[0].DiscountCents = 3001
	if err := price(); err == nil {
		t.Fatal("营销返回超范围行金额的优惠仍可结算")
	}
}

func TestPlaceScopedCouponLocksAndWritesApplicableLines(t *testing.T) {
	f := newCheckout(t)
	ctx := t.Context()
	cp := &marketing.CouponOption{UserCouponId: 501, TemplateId: 51, DiscountCents: 1000, Applicable: true, ProductIds: []int64{100}}
	f.coupons.override = &marketing.QuoteResp{Shops: []*marketing.ShopQuote{
		{ShopId: 10, SelectedCouponId: &cp.UserCouponId, DiscountCents: 1000, Coupons: []*marketing.CouponOption{cp}},
		{ShopId: 20},
	}}
	view := f.create(t)
	req := &order.PlaceOrderReq{BuyerId: buyer, IdempotencyKey: "scope-place", SessionId: view.GetId(), Version: view.GetVersion()}
	res, err := f.s.PlaceOrder(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	lock := f.coupons.lastLock
	if len(lock.GetShops()) != 1 || !slices.Equal(lock.GetShops()[0].GetProductIds(), []int64{100}) ||
		lock.GetShops()[0].GetItems()[0].GetShopDiscountCents() != 1000 || lock.GetShops()[0].GetItems()[1].GetShopDiscountCents() != 0 {
		t.Fatalf("锁券范围或真实行金额错误：%+v", lock)
	}
	shard := f.s.router.ByBuyer(buyer)
	for _, o := range res.GetTrade().GetOrders() {
		if o.GetShopId() != 10 {
			continue
		}
		var eligible, other int64
		if err := shard.DB.QueryRowContext(ctx, `SELECT SUM(CASE WHEN spu_id=100 THEN discount_alloc_cents ELSE 0 END), SUM(CASE WHEN spu_id<>100 THEN discount_alloc_cents ELSE 0 END) FROM `+shard.Table("order_item")+` WHERE order_no=?`, o.GetOrderNo()).Scan(&eligible, &other); err != nil {
			t.Fatal(err)
		}
		if eligible != 1000 || other != 0 {
			t.Fatalf("持久化实际分摊：%d / %d", eligible, other)
		}
	}
	// 同请求在结算会话删除、券已锁之后依然返回原回执。
	again, err := f.s.PlaceOrder(ctx, req)
	if err != nil || again.GetTrade().GetTradeNo() != res.GetTrade().GetTradeNo() {
		t.Fatalf("订单回执重放：%+v %v", again, err)
	}
}

// 不连接数据库或 Redis，验证准入发生在所有下游操作之前。
func TestCheckoutWorkAdmission(t *testing.T) {
	dbs := make([]*sql.DB, 2)
	for i, capacity := range []int{4, 2} {
		db, err := sql.Open("mysql", "")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(capacity)
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		dbs[i] = db
	}
	router, err := sharding.New(dbs, 32)
	if err != nil {
		t.Fatal(err)
	}
	s := New(router, nil, nil, nil)
	if _, err := s.PlaceOrder(t.Context(), &order.PlaceOrderReq{}); !errs.Is(err, errs.Degraded("checkout")) {
		t.Fatalf("订单依赖缺失应保留 DEGRADED: %v", err)
	}
	s.Checkout = &Checkout{}
	if !s.checkoutWork.TryAcquire(8) || s.checkoutWork.TryAcquire(1) {
		t.Fatal("结算准入容量应按最小写库连接上限与 RPC 并行度计算")
	}
	create := &order.CreateCheckoutReq{BuyerId: buyer, Source: "buy_now", Items: []*order.CheckoutItem{{SkuId: 1, Quantity: 1}}}
	place := &order.PlaceOrderReq{BuyerId: buyer, IdempotencyKey: "key", SessionId: "session", Version: "v1"}

	ctx, cancel := context.WithTimeout(t.Context(), 1050*time.Millisecond)
	defer cancel()
	if _, err := s.CreateCheckout(ctx, create); !isCheckoutBusy(err) || ctx.Err() != nil {
		t.Fatalf("满载时应在 RPC 截止前拒绝结算: %v, ctx=%v", err, ctx.Err())
	}
	if _, err := s.PlaceOrder(ctx, place); !isCheckoutBusy(err) {
		t.Fatalf("普通提交应与结算共用准入，并保留执行时间: %v", err)
	}
	canceled, stop := context.WithCancel(t.Context())
	timer := time.AfterFunc(10*time.Millisecond, stop)
	defer timer.Stop()
	defer stop()
	if _, err := s.PlaceOrder(canceled, place); !errors.Is(err, context.Canceled) {
		t.Fatalf("调用方取消应原样返回: %v", err)
	}
	expired, cancelExpired := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancelExpired()
	if _, err := s.PlaceOrder(expired, place); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("已到调用期限应保留超时: %v", err)
	}
	s.checkoutWork.Release(8)
	if !s.checkoutWork.TryAcquire(8) {
		t.Fatal("拒绝和取消不能泄漏准入名额")
	}
	s.checkoutWork.Release(8)

	// 已经没有足够执行时间时，即使有空闲名额也不开始重操作。
	short, stop := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer stop()
	if _, err := s.PlaceOrder(short, place); !isCheckoutBusy(err) {
		t.Fatalf("剩余时间不足仍进入提交: %v", err)
	}

	// 获取名额后的业务失败也必须释放名额。
	s.Checkout.Addresses = stubAddresses{}
	s.Checkout.Products = &stubProducts{}
	if _, err := s.CreateCheckout(t.Context(), create); !errs.Is(err, errs.Business("ITEM_UNAVAILABLE", "")) {
		t.Fatalf("缺少商品快照应拒绝结算: %v", err)
	}
	for _, db := range dbs {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.PlaceOrder(t.Context(), place); err == nil || !strings.Contains(err.Error(), "查询幂等键") {
		t.Fatalf("查重失败应拒绝提交: %v", err)
	}
	if !s.checkoutWork.TryAcquire(8) {
		t.Fatal("业务失败不能泄漏准入名额")
	}
	s.checkoutWork.Release(8)
}

// 商品失败先返回时仍要保留地址确定失效的错误，供助手正确终结回执。
type failedCheckoutReads struct {
	skuDone chan struct{}
}

func (f failedCheckoutReads) GetSkus(context.Context, *product.GetSkusReq) (*product.SkuSnapshots, error) {
	close(f.skuDone)
	return nil, context.DeadlineExceeded
}

func (f failedCheckoutReads) ListAddresses(context.Context, *user.UserRef) (*user.ListAddressesResp, error) {
	<-f.skuDone
	return nil, errs.NotFound
}

func (f failedCheckoutReads) GetAddressSnapshot(context.Context, *user.AddressRef) (*user.AddressSnapshot, error) {
	<-f.skuDone
	return nil, errs.NotFound
}

func TestParallelCheckoutPreservesAddressError(t *testing.T) {
	for _, submit := range []bool{false, true} {
		t.Run(fmt.Sprint(submit), func(t *testing.T) {
			dep := failedCheckoutReads{skuDone: make(chan struct{})}
			s := &Service{Checkout: &Checkout{Addresses: dep, Products: dep}}
			sess := &session{BuyerID: buyer, AddressID: 1, Items: []sessionItem{{SkuID: 1, Quantity: 1}},
				View: &order.CheckoutView{Version: "v1"}, Plan: &plan{}}
			var err error
			if submit {
				_, err = s.placeOrder(t.Context(), &order.PlaceOrderReq{BuyerId: buyer, Version: "v1"}, sess)
			} else {
				err = s.price(t.Context(), sess)
			}
			if !errs.Is(err, errs.NotFound) {
				t.Fatalf("地址失效应优先返回：%v", err)
			}
		})
	}
}
