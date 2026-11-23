package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/sync/errgroup"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	order "github.com/Zesadv7/voyacart-agent/api/gen/order"
	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
)

const (
	checkoutTTL       = 15 * time.Minute
	maxCheckoutItems  = 50
	freeShippingCents = 9900
	shippingCents     = 800
	// placingTTL 是提交订单的认领时长，需长于一次下单的最长耗时（各依赖 3 秒超时 + 撤销 10 秒）。
	placingTTL = 30 * time.Second
)

// Products 结算所需的商品批量快照。
type Products interface {
	GetSkus(ctx context.Context, req *product.GetSkusReq) (*product.SkuSnapshots, error)
}

// Coupons 结算试算与下单锁券。
type Coupons interface {
	Quote(ctx context.Context, req *marketing.QuoteReq) (*marketing.QuoteResp, error)
	Lock(ctx context.Context, req *marketing.LockReq) (*marketing.LockResp, error)
	Unlock(ctx context.Context, req *marketing.ByTradeReq) (*marketing.Empty, error)
}

// Addresses 收货地址列表与下单快照。
type Addresses interface {
	ListAddresses(ctx context.Context, req *user.UserRef) (*user.ListAddressesResp, error)
	GetAddressSnapshot(ctx context.Context, req *user.AddressRef) (*user.AddressSnapshot, error)
}

// Checkout 结算会话依赖；未配置时结算接口不可用。
type Checkout struct {
	Redis     redis.Cmdable
	Prefix    string
	Products  Products
	Coupons   Coupons
	Addresses Addresses
	Freight   FreightTemplates
	PII       *pii.Box
}

// session 是 Redis 中的结算会话：只存买家的选择，展示数据每次由最新快照与试算得到。
type session struct {
	ID             string              `json:"id"`
	BuyerID        int64               `json:"buyer_id"`
	Source         string              `json:"source"`
	Items          []sessionItem       `json:"items"`
	AddressID      int64               `json:"address_id"`
	ShopCoupons    map[string]int64    `json:"shop_coupons"`    // 店铺 → user_coupon id，0 = 不用券；缺省 = 自动最优
	PlatformCoupon *int64              `json:"platform_coupon"` // 同上
	Remarks        map[string]string   `json:"remarks"`
	ExpiresAtMs    int64               `json:"expires_at_ms"`
	View           *order.CheckoutView `json:"view"`
	Plan           *plan               `json:"plan"`
}

type sessionItem struct {
	SkuID    int64 `json:"sku_id"`
	Quantity int32 `json:"quantity"`
}

// plan 是下单要落库的完整定价结果，与展示视图同源。
type plan struct {
	Shops            []planShop `json:"shops"`
	PlatformTemplate int64      `json:"platform_template"`
	PlatformCouponID int64      `json:"platform_coupon_id"`
	PayableCents     int64      `json:"payable_cents"`
	AddressDigest    string     `json:"address_digest,omitempty"`
	DeliveryBlocked  bool       `json:"delivery_blocked,omitempty"`
}

type planShop struct {
	ShopID           int64      `json:"shop_id"`
	ShopName         string     `json:"shop_name"`
	ShippingCents    int64      `json:"shipping_cents"`
	CouponTemplate   int64      `json:"coupon_template"`
	CouponID         int64      `json:"coupon_id"`
	CouponProductIDs []int64    `json:"coupon_product_ids,omitempty"`
	Lines            []planLine `json:"lines"`
}

type planLine struct {
	SkuID            int64  `json:"sku_id"`
	SpuID            int64  `json:"spu_id"`
	Title            string `json:"title"`
	Spec             string `json:"spec"`
	Image            string `json:"image"`
	PriceCents       int64  `json:"price_cents"`
	Quantity         int32  `json:"quantity"`
	ShopDiscount     int64  `json:"shop_discount"`
	PlatformDiscount int64  `json:"platform_discount"`
	CommissionBp     int32  `json:"commission_bp"`
}

func (s *Service) checkoutKey(id string) string { return s.Checkout.Prefix + "chk:" + id }

func (s *Service) checkoutKeys(id string) []string {
	key := s.checkoutKey(id)
	return []string{key, key + ":placing"}
}

// encodeSession 序列化会话。收货地址不进 Redis（user 库加密保存），读取时按 address_id 重新取。
func encodeSession(sess *session) ([]byte, error) {
	stored := *sess
	view := *sess.View
	view.Address = nil
	stored.View = &view
	return json.Marshal(stored)
}

func (s *Service) needCheckout() error {
	if s.Checkout == nil {
		return errs.Degraded("checkout")
	}
	return nil
}

const (
	prepareAdmission = "prepare.admission"
	submitAdmission  = "submit.admission"
)

var errCheckoutBusy = &errs.Error{
	Status: http.StatusServiceUnavailable, Code: "CHECKOUT_BUSY",
	Message: "结算繁忙，本次请求尚未进入处理，请稍后用原请求重试", Retryable: true,
}

// acquireCheckoutWork 普通结算和提交共用按写库连接预算计算的并发额度，等待最多 2 秒，
// 给网关 3 秒 RPC 期限至少留 1 秒执行。仅限制等待，不缩短后续业务 ctx。
func (s *Service) acquireCheckoutWork(ctx context.Context, operation string) error {
	ctx, finish := observe.Begin(ctx, "checkout", operation, trace.SpanKindInternal)
	waitUntil := time.Now().Add(2 * time.Second)
	if deadline, ok := ctx.Deadline(); ok {
		if latest := deadline.Add(-time.Second); latest.Before(waitUntil) {
			waitUntil = latest
		}
	}
	waitCtx, cancel := context.WithDeadline(ctx, waitUntil)
	defer cancel()
	var err error
	// 只约束进入共享 FIFO 等待的试算数；取得执行位即交还排队位。空闲时试算可用满执行位。
	if s.LimitPrepareQueue && operation == prepareAdmission {
		err = s.prepareWaiters.Acquire(waitCtx, 1)
		if err == nil {
			defer s.prepareWaiters.Release(1)
		}
	}
	if err == nil {
		err = s.checkoutWork.Acquire(waitCtx, 1)
	}
	if err != nil {
		if ctx.Err() != nil {
			finish("canceled")
			return ctx.Err()
		}
		// 尚未读写会话或认领订单，可直接用原请求重试。
		finish("busy")
		return errCheckoutBusy
	}
	finish("ok")
	return nil
}

// CreateCheckout B-CHK-01：校验商品 → 选地址 → 试算 → 写入 Redis 会话。
func (s *Service) CreateCheckout(ctx context.Context, req *order.CreateCheckoutReq) (*order.CheckoutView, error) {
	if err := s.needCheckout(); err != nil {
		return nil, err
	}
	if req.GetSource() != "cart" && req.GetSource() != "buy_now" {
		return nil, errs.InvalidField("source", "只能是 cart 或 buy_now")
	}
	sess, err := newSession(req.GetBuyerId(), req.GetSource(), req.GetItems())
	if err != nil {
		return nil, err
	}
	if req.AddressId != nil {
		sess.AddressID = req.GetAddressId()
	}
	if err := s.acquireCheckoutWork(ctx, prepareAdmission); err != nil {
		return nil, err
	}
	defer s.checkoutWork.Release(1)
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		panic(err) // crypto/rand 在受支持平台上不会失败
	}
	sess.ID = "CK" + hex.EncodeToString(id)
	sess.ExpiresAtMs = time.Now().Add(checkoutTTL).UnixMilli()
	priceCtx, finishPrice := checkoutStage(ctx, "prepare.price")
	err = s.price(priceCtx, sess)
	finishPrice(err)
	if err != nil {
		return nil, err
	}
	raw, err := encodeSession(sess)
	if err != nil {
		return nil, err
	}
	if err := s.Checkout.Redis.Set(ctx, s.checkoutKey(sess.ID), raw, checkoutTTL).Err(); err != nil {
		return nil, fmt.Errorf("order: 写结算会话: %w", err)
	}
	return sess.View, nil
}

// newSession 校验结算商品（非空、不超过上限、数量为正、不重复）并建立未定价的会话。
func newSession(buyer int64, source string, items []*order.CheckoutItem) (*session, error) {
	if len(items) == 0 {
		return nil, errs.Business("CART_EMPTY", "还没有选择要结算的商品")
	}
	if len(items) > maxCheckoutItems {
		return nil, errs.InvalidField("items", fmt.Sprintf("一次最多结算 %d 种商品", maxCheckoutItems))
	}
	seen := map[int64]bool{}
	sess := &session{BuyerID: buyer, Source: source, ShopCoupons: map[string]int64{}, Remarks: map[string]string{}}
	for _, it := range items {
		if it.GetQuantity() <= 0 || seen[it.GetSkuId()] {
			return nil, errs.InvalidField("items", "商品数量不合法或重复")
		}
		seen[it.GetSkuId()] = true
		sess.Items = append(sess.Items, sessionItem{SkuID: it.GetSkuId(), Quantity: it.GetQuantity()})
	}
	return sess, nil
}

// QuotePrice B-MKT-05：与结算同一套定价（商品快照、限购、自动最优券、运费），不写会话、不占券、不占库存。
func (s *Service) QuotePrice(ctx context.Context, req *order.QuotePriceReq) (*order.PriceBreakdown, error) {
	if err := s.needCheckout(); err != nil {
		return nil, err
	}
	sess, err := newSession(req.GetBuyerId(), "quote", req.GetItems())
	if err != nil {
		return nil, err
	}
	if err := s.price(ctx, sess); err != nil {
		return nil, err
	}
	if sess.Plan.DeliveryBlocked {
		return nil, errs.Business("REGION_UNDELIVERABLE", "所选地址无法配送，请更换收货地址")
	}
	return sess.View.GetPrice(), nil
}

func (s *Service) loadCheckout(ctx context.Context, buyer int64, id string) (*session, error) {
	raw, err := s.Checkout.Redis.Get(ctx, s.checkoutKey(id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, errs.Business("CHECKOUT_EXPIRED", "结算信息已过期，请重新结算")
	}
	if err != nil {
		return nil, fmt.Errorf("order: 读结算会话: %w", err)
	}
	var sess session
	if err := json.Unmarshal(raw, &sess); err != nil {
		return nil, fmt.Errorf("order: 解析结算会话: %w", err)
	}
	if sess.BuyerID != buyer {
		return nil, errs.NotFound
	}
	return &sess, nil
}

func (s *Service) GetCheckout(ctx context.Context, req *order.CheckoutRef) (*order.CheckoutView, error) {
	if err := s.needCheckout(); err != nil {
		return nil, err
	}
	sess, err := s.loadCheckout(ctx, req.GetBuyerId(), req.GetSessionId())
	if err != nil {
		return nil, err
	}
	if sess.View.Address, err = s.pickAddress(ctx, sess); err != nil {
		return nil, err
	}
	if sess.Plan.DeliveryBlocked {
		sess.View.Address = nil
	}
	return sess.View, nil
}

// casScript 只有当前版本与预期一致时才覆盖会话，保持剩余有效期。
var casScript = redis.NewScript(`local cur = redis.call('GET', KEYS[1])
if not cur then return -1 end
local placing = redis.call('GET', KEYS[2])
if placing and placing ~= ARGV[3] then return -2 end
if cjson.decode(cur)['view']['version'] ~= ARGV[1] then return 0 end
redis.call('SET', KEYS[1], ARGV[2], 'KEEPTTL')
return 1`)

// UpdateCheckout B-CHK-02：版本一致才按新的地址、选券、数量、留言重新试算并生成新版本。
func (s *Service) UpdateCheckout(ctx context.Context, req *order.UpdateCheckoutReq) (*order.CheckoutView, error) {
	if err := s.needCheckout(); err != nil {
		return nil, err
	}
	sess, err := s.loadCheckout(ctx, req.GetBuyerId(), req.GetSessionId())
	if err != nil {
		return nil, err
	}
	if sess.View.GetVersion() != req.GetVersion() {
		return nil, errs.VersionMismatch.With("current_version", sess.View.GetVersion())
	}
	if req.AddressId != nil {
		sess.AddressID = req.GetAddressId()
	}
	for shop, coupon := range req.GetShopCoupons() {
		sess.ShopCoupons[fmt.Sprint(shop)] = coupon
	}
	if req.PlatformCouponId != nil {
		v := req.GetPlatformCouponId()
		sess.PlatformCoupon = &v
	}
	for shop, text := range req.GetRemarks() {
		if len([]rune(text)) > 200 {
			return nil, errs.InvalidField("remark", "留言不能超过 200 字")
		}
		sess.Remarks[fmt.Sprint(shop)] = text
	}
	for _, it := range req.GetItems() {
		found := false
		for i := range sess.Items {
			if sess.Items[i].SkuID == it.GetSkuId() {
				if it.GetQuantity() <= 0 {
					return nil, errs.InvalidField("quantity", "数量至少为 1")
				}
				sess.Items[i].Quantity, found = it.GetQuantity(), true
			}
		}
		if !found {
			return nil, errs.InvalidField("sku_id", "结算中没有这个商品")
		}
	}
	if err := s.price(ctx, sess); err != nil {
		return nil, err
	}
	n, err := s.saveCheckout(ctx, sess, req.GetVersion(), "")
	if err != nil {
		return nil, err
	}
	switch n {
	case -2:
		return nil, errs.IdempotencyInFlight
	case -1:
		return nil, errs.Business("CHECKOUT_EXPIRED", "结算信息已过期，请重新结算")
	case 0:
		return nil, errs.VersionMismatch
	}
	return sess.View, nil
}

// saveCheckout 以版本做比较并覆盖。下单认领期间只有认领者可因复算更新快照。
func (s *Service) saveCheckout(ctx context.Context, sess *session, expect, placing string) (int, error) {
	raw, err := encodeSession(sess)
	if err != nil {
		return 0, err
	}
	n, err := casScript.Run(ctx, s.Checkout.Redis, s.checkoutKeys(sess.ID), expect, raw, placing).Int()
	if err != nil {
		return 0, fmt.Errorf("order: 更新结算会话: %w", err)
	}
	return n, nil
}

// price 用最新商品快照与可用券重算会话：生成展示视图、下单计划与内容指纹版本。
func (s *Service) price(ctx context.Context, sess *session) error {
	var address *order.CheckoutAddress
	var phone string
	var snaps *product.SkuSnapshots
	var skuErr error
	group, readCtx := errgroup.WithContext(ctx)
	group.Go(func() error {
		if sess.AddressID == 0 {
			var err error
			address, err = s.pickAddress(readCtx, sess)
			if err != nil || address == nil {
				return err
			}
		}
		snapshot, err := s.Checkout.Addresses.GetAddressSnapshot(readCtx, &user.AddressRef{UserId: sess.BuyerID, Id: sess.AddressID})
		if err != nil {
			if errs.Is(err, errs.NotFound) {
				return errs.NotFound.With("field", "address_id")
			}
			return err
		}
		// 旧账号服务的回执没有默认标记。滚动升级期间保留原有地址展示。
		if snapshot.IsDefault == nil && address == nil {
			address, err = s.pickAddress(readCtx, sess)
			if err != nil {
				return err
			}
		}
		isDefault := snapshot.GetIsDefault()
		if snapshot.IsDefault == nil && address != nil {
			isDefault = address.IsDefault
		}
		address = &order.CheckoutAddress{Id: snapshot.Id, Receiver: snapshot.Receiver, PhoneMasked: pii.MaskPhone(snapshot.Phone), Region: snapshot.Region, Detail: snapshot.Detail, IsDefault: isDefault}
		phone = snapshot.Phone
		return nil
	})
	group.Go(func() error {
		snaps, skuErr = s.checkoutSkus(readCtx, sess)
		// 地址校验具有原先的错误优先级；商品错误不提前取消地址查询。
		return nil
	})
	if err := group.Wait(); err != nil {
		return err
	}
	if skuErr != nil {
		return skuErr
	}
	return s.priceWithAddress(ctx, sess, address, phone, snaps)
}

func (s *Service) checkoutSkus(ctx context.Context, sess *session) (*product.SkuSnapshots, error) {
	ids := make([]int64, len(sess.Items))
	for i, it := range sess.Items {
		ids[i] = it.SkuID
	}
	return s.Checkout.Products.GetSkus(ctx, &product.GetSkusReq{SkuIds: ids})
}

func (s *Service) priceWithAddress(ctx context.Context, sess *session, address *order.CheckoutAddress, phone string, snaps *product.SkuSnapshots) error {
	bySku := map[int64]*product.SkuSnapshot{}
	for _, sk := range snaps.GetItems() {
		bySku[sk.GetSkuId()] = sk
	}
	var missing []string
	warnings := []string{}
	for _, it := range sess.Items {
		sk, ok := bySku[it.SkuID]
		if !ok {
			missing = append(missing, fmt.Sprint(it.SkuID))
			continue
		}
		if sk.GetStockState() == "out" {
			return errs.Business("INVENTORY_INSUFFICIENT", fmt.Sprintf("「%s」暂时缺货", sk.GetTitle())).With("sku_ids", []string{fmt.Sprint(it.SkuID)})
		}
		if it.Quantity > sk.GetPurchaseLimit() {
			return errs.Business("QUANTITY_EXCEEDED", fmt.Sprintf("「%s」最多可买 %d 件", sk.GetTitle(), sk.GetPurchaseLimit())).With("sku_ids", []string{fmt.Sprint(it.SkuID)})
		}
		if sk.GetStockState() == "low" {
			warnings = append(warnings, fmt.Sprintf("「%s」库存紧张，尽快下单", sk.GetTitle()))
		}
	}
	if len(missing) > 0 {
		return errs.Business("ITEM_UNAVAILABLE", "有商品已下架").With("sku_ids", missing)
	}

	// 按店铺分组，保持买家选择的顺序。
	var shops []*planShop
	byShop := map[int64]*planShop{}
	itemsCents := map[int64]int64{}
	freight := map[[2]int64]int{}
	var groups []*freightGroup
	for _, it := range sess.Items {
		sk := bySku[it.SkuID]
		ps, ok := byShop[sk.GetShopId()]
		if !ok {
			ps = &planShop{ShopID: sk.GetShopId(), ShopName: sk.GetShopName()}
			byShop[sk.GetShopId()] = ps
			shops = append(shops, ps)
		}
		ps.Lines = append(ps.Lines, planLine{
			SkuID: it.SkuID, SpuID: sk.GetSpuId(), Title: sk.GetTitle(), Spec: sk.GetSpecLabel(), Image: sk.GetImage(),
			PriceCents: sk.GetPriceCents(), Quantity: it.Quantity, CommissionBp: sk.GetCommissionRateBp(),
		})
		itemsCents[sk.GetShopId()] += sk.GetPriceCents() * int64(it.Quantity)
		template := sk.GetShippingTemplateId()
		key := [2]int64{sk.GetShopId(), template}
		index, ok := freight[key]
		if !ok {
			index = len(groups)
			freight[key] = index
			groups = append(groups, &freightGroup{shopID: key[0], templateID: key[1]})
		}
		f := groups[index]
		f.itemCents += sk.GetPriceCents() * int64(it.Quantity)
		f.quantity += int64(it.Quantity)
		f.weightG += int64(sk.GetWeightG()) * int64(it.Quantity)
		f.missingWeight = f.missingWeight || sk.GetWeightG() <= 0
	}
	fees := make([]int64, len(groups))
	blocked := make([]bool, len(groups))
	region := ""
	if address != nil {
		region = address.Region
	}
	shipping, shippingCtx := errgroup.WithContext(ctx)
	shipping.SetLimit(8)
	for i, f := range groups {
		shipping.Go(func() error {
			fee, err := f.quote(shippingCtx, s.Checkout.Freight, region)
			if e, ok := errs.As(err); ok && e.Code == "REGION_UNDELIVERABLE" {
				blocked[i] = true
				return nil
			}
			fees[i] = fee
			return err
		})
	}

	quoteReq := &marketing.QuoteReq{UserId: sess.BuyerID}
	for _, ps := range shops {
		qs := &marketing.QuoteShop{ShopId: ps.ShopID, ItemsCents: itemsCents[ps.ShopID]}
		for _, l := range ps.Lines {
			qs.Items = append(qs.Items, &marketing.QuoteItem{SpuId: l.SpuID, AmountCents: l.PriceCents * int64(l.Quantity)})
		}
		if c, ok := sess.ShopCoupons[fmt.Sprint(ps.ShopID)]; ok {
			if c == 0 {
				qs.NoCoupon = new(true)
			} else {
				qs.SelectedCouponId = &c
			}
		}
		quoteReq.Shops = append(quoteReq.Shops, qs)
	}
	if sess.PlatformCoupon != nil {
		if *sess.PlatformCoupon == 0 {
			quoteReq.NoPlatformCoupon = new(true)
		} else {
			quoteReq.SelectedPlatformCouponId = sess.PlatformCoupon
		}
	}
	// 营销只依赖商品金额、运费只依赖商品和地址，两路实时复算可同时执行。
	var quote *marketing.QuoteResp
	var quoteErr error
	shipping.Go(func() error {
		quote, quoteErr = s.Checkout.Coupons.Quote(shippingCtx, quoteReq)
		// 保留运费失败在优惠试算错误之前的原有语义。
		return nil
	})
	if err := shipping.Wait(); err != nil {
		return err
	}
	if quoteErr != nil {
		return quoteErr
	}
	for i, f := range groups {
		byShop[f.shopID].ShippingCents += fees[i]
	}
	deliveryBlocked := slices.Contains(blocked, true)
	if deliveryBlocked {
		address = nil
		warnings = append(warnings, "所选地址无法配送，请更换收货地址后重新结算")
	}

	view := &order.CheckoutView{
		Id: sess.ID, Source: sess.Source, ExpiresAtMs: sess.ExpiresAtMs, Address: address, Warnings: warnings,
		PlatformCoupons: coupons(quote.GetPlatformCoupons()), SelectedPlatformCouponId: quote.SelectedPlatformCouponId,
		Price: &order.PriceBreakdown{PlatformDiscountCents: quote.GetPlatformDiscountCents()},
	}
	p := &plan{PlatformTemplate: templateOf(quote.GetPlatformCoupons(), quote.SelectedPlatformCouponId), PlatformCouponID: quote.GetSelectedPlatformCouponId()}
	p.DeliveryBlocked = deliveryBlocked
	if address != nil {
		data, err := json.Marshal([4]string{address.Receiver, phone, address.Region, address.Detail})
		if err != nil {
			return err
		}
		p.AddressDigest = hex.EncodeToString(s.Checkout.PII.Digest(string(data)))
	}
	// 平台券按店铺券后金额分到店铺，每店至少留 1 分实付；店铺内先分店铺券，再在剩余金额上分平台券，每行不超过行金额。
	// 营销试算应把店铺券封顶在“店铺金额 − 1 分”、平台券封顶在“券后合计 − 店铺数 × 1 分”；
	// 试算来自另一个服务（可能版本不一致），越界时拒绝本次结算，不进入分摊。
	bases, baseCaps := make([]int64, len(shops)), make([]int64, len(shops))
	var capTotal int64
	for i, ps := range shops {
		d := quote.GetShops()[i].GetDiscountCents()
		if d < 0 || d > itemsCents[ps.ShopID]-1 {
			return fmt.Errorf("order: 营销试算店铺 %d 优惠 %d 超出可分摊上限 %d", ps.ShopID, d, itemsCents[ps.ShopID]-1)
		}
		bases[i] = itemsCents[ps.ShopID] - d
		baseCaps[i] = bases[i] - 1
		capTotal += baseCaps[i]
	}
	if pd := quote.GetPlatformDiscountCents(); pd < 0 || pd > capTotal {
		return fmt.Errorf("order: 营销试算平台优惠 %d 超出可分摊上限 %d", pd, capTotal)
	}
	shares := allocate(quote.GetPlatformDiscountCents(), bases, baseCaps)
	for i, ps := range shops {
		q := quote.GetShops()[i]
		ps.CouponTemplate = templateOf(q.GetCoupons(), q.SelectedCouponId)
		ps.CouponID = q.GetSelectedCouponId()
		for _, option := range q.GetCoupons() {
			if option.GetUserCouponId() == ps.CouponID {
				ps.CouponProductIDs = option.GetProductIds()
				break
			}
		}
		amounts := make([]int64, len(ps.Lines))
		for j, l := range ps.Lines {
			amounts[j] = l.PriceCents * int64(l.Quantity)
		}
		eligible := slices.Clone(amounts)
		var eligibleTotal int64
		for j, l := range ps.Lines {
			if len(ps.CouponProductIDs) > 0 && !slices.Contains(ps.CouponProductIDs, l.SpuID) {
				eligible[j] = 0
			}
			eligibleTotal += eligible[j]
		}
		if q.GetDiscountCents() > eligibleTotal {
			return fmt.Errorf("order: 营销试算店铺 %d 优惠超出适用商品金额", ps.ShopID)
		}
		shopParts := allocate(q.GetDiscountCents(), eligible, eligible)
		rest := make([]int64, len(ps.Lines))
		for j := range rest {
			rest[j] = amounts[j] - shopParts[j]
		}
		platformParts := allocate(shares[i], rest, rest)
		cs := &order.CheckoutShop{
			ShopId: ps.ShopID, ShopName: ps.ShopName, ShippingCents: ps.ShippingCents,
			Coupons: coupons(q.GetCoupons()), SelectedCouponId: q.SelectedCouponId, PlatformShareCents: shares[i],
		}
		if r, ok := sess.Remarks[fmt.Sprint(ps.ShopID)]; ok {
			cs.Remark = &r
		}
		for j := range ps.Lines {
			l := &ps.Lines[j]
			l.ShopDiscount, l.PlatformDiscount = shopParts[j], platformParts[j]
			cs.Lines = append(cs.Lines, &order.CheckoutLine{
				SkuId: l.SkuID, SpuId: l.SpuID, Title: l.Title, Image: l.Image, SpecLabel: l.Spec,
				PriceCents: l.PriceCents, Quantity: l.Quantity, DiscountCents: l.ShopDiscount + l.PlatformDiscount,
			})
		}
		cs.SubtotalCents = bases[i] - shares[i] + ps.ShippingCents
		view.Shops = append(view.Shops, cs)
		view.Price.ItemsCents += itemsCents[ps.ShopID]
		view.Price.ShopDiscountCents += q.GetDiscountCents()
		view.Price.ShippingCents += ps.ShippingCents
		p.Shops = append(p.Shops, *ps)
	}
	view.Price.PayableCents = view.Price.ItemsCents - view.Price.ShopDiscountCents - view.Price.PlatformDiscountCents + view.Price.ShippingCents
	p.PayableCents = view.Price.PayableCents

	// 版本 = 会话选择 + 定价结果的内容指纹：任何会影响下单的变化都会换版本。
	fp, err := json.Marshal(struct {
		Items     []sessionItem
		AddressID int64
		Remarks   map[string]string
		Plan      *plan
	}{sess.Items, sess.AddressID, sess.Remarks, p})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(fp)
	view.Version = hex.EncodeToString(sum[:8])
	sess.View, sess.Plan = view, p
	return nil
}

// pickAddress 会话指定的地址必须属于买家；未指定时取默认地址，没有地址则留空由提交时拦截。
func (s *Service) pickAddress(ctx context.Context, sess *session) (*order.CheckoutAddress, error) {
	list, err := s.Checkout.Addresses.ListAddresses(ctx, &user.UserRef{UserId: sess.BuyerID})
	if err != nil {
		return nil, err
	}
	for _, a := range list.GetItems() {
		if (sess.AddressID != 0 && a.GetId() == sess.AddressID) || (sess.AddressID == 0 && a.GetIsDefault()) {
			sess.AddressID = a.GetId()
			return &order.CheckoutAddress{Id: a.GetId(), Receiver: a.GetReceiver(), PhoneMasked: a.GetPhoneMasked(), Region: a.GetRegion(), Detail: a.GetDetail(), IsDefault: a.GetIsDefault()}, nil
		}
	}
	if sess.AddressID != 0 {
		return nil, errs.NotFound.With("field", "address_id")
	}
	return nil, nil
}

// allocate 按权重分摊 total：先向下取整，余数按小数部分从大到小逐分补齐（最大余额法），每项不超过 caps。
// 乘积用 128 位计算，大额订单不溢出。
func allocate(total int64, weights, caps []int64) []int64 {
	out := make([]int64, len(weights))
	if total == 0 {
		return out
	}
	var sum uint64
	for _, w := range weights {
		sum += uint64(w)
	}
	rem := make([]uint64, len(weights))
	idx := make([]int, len(weights))
	left := total
	for i, w := range weights {
		hi, lo := bits.Mul64(uint64(total), uint64(w))
		q, r := bits.Div64(hi, lo, sum)
		out[i], rem[i], idx[i] = min(int64(q), caps[i]), r, i
		left -= out[i]
	}
	sort.SliceStable(idx, func(a, b int) bool { return rem[idx[a]] > rem[idx[b]] })
	for left > 0 {
		moved := false
		for _, i := range idx {
			if left > 0 && out[i] < caps[i] {
				out[i]++
				left--
				moved = true
			}
		}
		if !moved {
			panic("order: 优惠超过可分摊上限") // 调用方已校验上限，出现即为分摊逻辑缺陷
		}
	}
	return out
}

func coupons(in []*marketing.CouponOption) []*order.CheckoutCoupon {
	out := make([]*order.CheckoutCoupon, 0, len(in))
	for _, c := range in {
		out = append(out, &order.CheckoutCoupon{Id: c.GetUserCouponId(), Title: c.GetTitle(), DiscountCents: c.GetDiscountCents(), Applicable: c.GetApplicable(), Reason: c.Reason})
	}
	return out
}

func templateOf(options []*marketing.CouponOption, selected *int64) int64 {
	if selected == nil {
		return 0
	}
	for _, c := range options {
		if c.GetUserCouponId() == *selected {
			return c.GetTemplateId()
		}
	}
	panic("order: 选中的券不在候选中") // marketing.Quote 只会从候选中选
}

// PlaceOrder B-CHK-04：幂等查重 → 校验会话版本 → 按最新快照复算，金额变化返回 PRICE_CHANGED → 下单。
func (s *Service) PlaceOrder(ctx context.Context, req *order.PlaceOrderReq) (*order.TradeResult_, error) {
	if strings.HasPrefix(strings.ToLower(req.GetIdempotencyKey()), agentCheckoutPrefix) {
		return nil, errs.Invalid("该请求号保留给助手提案")
	}
	if err := s.needCheckout(); err != nil {
		return nil, err
	}
	if req.GetIdempotencyKey() == "" || len(req.GetIdempotencyKey()) > 64 {
		return nil, errs.MissingIdempotency
	}
	// 普通提交在查重及认领前排队；助手执行有自己的回执生命周期。
	if err := s.acquireCheckoutWork(ctx, submitAdmission); err != nil {
		return nil, err
	}
	defer s.checkoutWork.Release(1)
	return s.submitCheckout(ctx, req, placingTTL)
}

func (s *Service) submitCheckout(ctx context.Context, req *order.PlaceOrderReq, ttl time.Duration) (*order.TradeResult_, error) {
	if err := s.needCheckout(); err != nil {
		return nil, err
	}
	if req.GetIdempotencyKey() == "" || len(req.GetIdempotencyKey()) > 64 {
		return nil, errs.MissingIdempotency
	}
	shard := s.router.ByBuyer(req.GetBuyerId())
	existing, err := s.findByRequest(ctx, shard.DB, shard.Table("trade"), req.GetBuyerId(), req.GetIdempotencyKey())
	if err != nil || existing != nil {
		return existing, err
	}
	sess, err := s.loadCheckout(ctx, req.GetBuyerId(), req.GetSessionId())
	if err != nil {
		return nil, err
	}
	// 在任何副作用之前认领会话：同一会话同时只有一个请求在下单，另一个请求号（或同号并发）返回 409 可重试。
	// 认领过期后的极端情况由交易单唯一键 (buyer_id, checkout_session_id) 兜底。
	keys := s.checkoutKeys(sess.ID)
	claimCtx, finishClaim := observe.Begin(ctx, "checkout", "submit.claim", trace.SpanKindInternal)
	claimed, err := claimCheckoutScript.Run(claimCtx, s.Checkout.Redis, keys, req.GetVersion(), req.GetIdempotencyKey(), ttl.Milliseconds()).Int()
	if err != nil {
		finishClaim("error")
		return nil, fmt.Errorf("order: 认领结算会话: %w", err)
	}
	switch claimed {
	case -2:
		finishClaim("in_progress")
		return nil, errs.IdempotencyInFlight
	case -1:
		finishClaim("expired")
		return nil, errs.Business("CHECKOUT_EXPIRED", "结算信息已过期，请重新结算")
	case 0:
		finishClaim("version_mismatch")
		if version := sess.View.GetVersion(); version != req.GetVersion() {
			return nil, errs.VersionMismatch.With("current_version", version)
		}
		return nil, errs.VersionMismatch
	}
	finishClaim("ok")
	created, err := s.placeOrder(ctx, req, sess)
	if err != nil {
		// 没有成单：释放认领，买家改正后可以用新的请求号重新提交。
		if relErr := releaseScript.Run(context.WithoutCancel(ctx), s.Checkout.Redis, keys[1:], req.GetIdempotencyKey()).Err(); relErr != nil {
			return nil, errors.Join(err, fmt.Errorf("order: 释放结算认领: %w", relErr))
		}
		return nil, err
	}
	return created, nil
}

// claimCheckoutScript 在 Redis 一次性比较当前版本并认领，防止读后、认领前有并发更新。
var claimCheckoutScript = redis.NewScript(`local cur = redis.call('GET', KEYS[1])
if not cur then return -1 end
if redis.call('EXISTS', KEYS[2]) == 1 then return -2 end
if cjson.decode(cur)['view']['version'] ~= ARGV[1] then return 0 end
redis.call('SET', KEYS[2], ARGV[2], 'PX', ARGV[3])
return 1`)

// releaseScript 只删除自己持有的认领。
var releaseScript = redis.NewScript(`if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end
return 0`)

func (s *Service) placeOrder(ctx context.Context, req *order.PlaceOrderReq, sess *session) (*order.TradeResult_, error) {
	if sess.View.GetVersion() != req.GetVersion() {
		return nil, errs.VersionMismatch.With("current_version", sess.View.GetVersion())
	}
	if sess.AddressID == 0 || sess.Plan.DeliveryBlocked {
		return nil, errs.Business("ADDRESS_REQUIRED", "请先选择收货地址")
	}
	before, addressDigest := sess.Plan.PayableCents, sess.Plan.AddressDigest
	priceCtx, finishPrice := checkoutStage(ctx, "submit.reprice")
	addr, err := s.repriceSubmission(priceCtx, req, sess)
	finishPrice(err)
	if err != nil {
		return nil, err
	}
	if sess.View.GetVersion() != req.GetVersion() {
		// 把复算结果写回会话，买家刷新后看到并确认的是新金额；被并发修改或已过期时以那一版为准。
		if _, err := s.saveCheckout(ctx, sess, req.GetVersion(), req.GetIdempotencyKey()); err != nil {
			return nil, err
		}
		if sess.Plan.DeliveryBlocked || addressDigest != "" && addressDigest != sess.Plan.AddressDigest {
			return nil, errs.New(412, "ADDRESS_CHANGED", "收货地址已变化，请核对后提交")
		}
		return nil, errs.Business("PRICE_CHANGED", "价格有变化，请确认新的金额").
			With("before_cents", before).With("after_cents", sess.Plan.PayableCents)
	}
	receiver, err := json.Marshal(map[string]string{"receiver": addr.GetReceiver(), "phone": addr.GetPhone(), "region": addr.GetRegion(), "detail": addr.GetDetail()})
	if err != nil {
		return nil, err
	}
	create := &order.CreateTradeReq{
		BuyerId: req.GetBuyerId(), IdempotencyKey: req.GetIdempotencyKey(), Source: &sess.Source, CheckoutSessionId: &sess.ID,
		Receiver: s.Checkout.PII.Seal(string(receiver), receiverAAD(req.GetBuyerId())),
	}
	if sess.Plan.PlatformTemplate != 0 {
		create.PlatformCouponTemplateId, create.PlatformCouponId = &sess.Plan.PlatformTemplate, &sess.Plan.PlatformCouponID
	}
	for _, ps := range sess.Plan.Shops {
		in := &order.ShopInput{ShopId: ps.ShopID, ShippingCents: ps.ShippingCents, ShopName: &ps.ShopName}
		if r, ok := sess.Remarks[fmt.Sprint(ps.ShopID)]; ok {
			in.Remark = &r
		}
		if ps.CouponTemplate != 0 {
			in.CouponTemplateId, in.CouponId = &ps.CouponTemplate, &ps.CouponID
			in.CouponProductIds = ps.CouponProductIDs
		}
		for _, l := range ps.Lines {
			in.Items = append(in.Items, &order.ItemInput{
				SkuId: l.SkuID, SpuId: l.SpuID, Title: l.Title, Spec: l.Spec, Image: l.Image, PriceCents: l.PriceCents, Quantity: l.Quantity,
				ShopDiscountCents: &l.ShopDiscount, PlatformDiscountCents: &l.PlatformDiscount, CommissionRateBp: &l.CommissionBp,
			})
		}
		create.Shops = append(create.Shops, in)
	}
	tradeCtx, finishTrade := checkoutStage(ctx, "submit.create_trade")
	created, err := s.CreateTrade(tradeCtx, create)
	finishTrade(err)
	if err != nil {
		return nil, err
	}
	// 会话用完即删，防止同一会话换请求号再下一单。删除失败按结果未知返回：
	// 客户端用同一请求号重试会先命中幂等，拿到这张已建的交易。
	if err := s.Checkout.Redis.Del(ctx, s.checkoutKey(sess.ID)).Err(); err != nil {
		return nil, fmt.Errorf("%w: 已下单 %s，删除结算会话失败: %v", errs.OutcomeUnknown, created.GetTrade().GetTradeNo(), err)
	}
	return created, nil
}

func (s *Service) repriceSubmission(ctx context.Context, req *order.PlaceOrderReq, sess *session) (*user.AddressSnapshot, error) {
	var addr *user.AddressSnapshot
	var snaps *product.SkuSnapshots
	var skuErr error
	group, readCtx := errgroup.WithContext(ctx)
	group.Go(func() error {
		var err error
		addr, err = s.Checkout.Addresses.GetAddressSnapshot(readCtx, &user.AddressRef{UserId: req.GetBuyerId(), Id: sess.AddressID})
		return err
	})
	group.Go(func() error {
		snaps, skuErr = s.checkoutSkus(readCtx, sess)
		// 地址校验具有原先的错误优先级；商品错误不提前取消地址查询。
		return nil
	})
	if err := group.Wait(); err != nil {
		return nil, err
	}
	if skuErr != nil {
		return nil, skuErr
	}
	display := &order.CheckoutAddress{Id: addr.GetId(), Receiver: addr.GetReceiver(), PhoneMasked: pii.MaskPhone(addr.GetPhone()),
		Region: addr.GetRegion(), Detail: addr.GetDetail()}
	if err := s.priceWithAddress(ctx, sess, display, addr.Phone, snaps); err != nil {
		return nil, err
	}
	return addr, nil
}

func checkoutStage(ctx context.Context, stage string) (context.Context, func(error)) {
	ctx, finish := observe.Begin(ctx, "checkout", stage, trace.SpanKindInternal)
	return ctx, func(err error) {
		if err == nil {
			finish("ok")
			return
		}
		// 业务拒绝与回滚或补偿失败可能一起返回，此时仍需告警。
		var joined interface{ Unwrap() []error }
		if e, ok := errs.As(err); ok && e.Status >= 400 && e.Status < 500 && !errors.As(err, &joined) {
			finish("rejected")
			return
		}
		finish("error")
	}
}

// receiverAAD 把收货地址密文绑定到买家，密文挪到别人的订单上无法解开。
func receiverAAD(buyer int64) string { return fmt.Sprintf("order.receiver:%d", buyer) }

// couponLocks 本交易要锁的券：店铺券 + 平台券的（模板, user_coupon）对，按模板升序便于锁顺序稳定。
// 给了模板就必须给出试算选中的那张券，锁定的正是买家确认过的券。
func couponLocks(req *order.CreateTradeReq) (templates, coupons []int64, err error) {
	type pair struct{ template, coupon int64 }
	var pairs []pair
	for _, shop := range req.GetShops() {
		if shop.CouponTemplateId != nil {
			pairs = append(pairs, pair{shop.GetCouponTemplateId(), shop.GetCouponId()})
		}
	}
	if req.PlatformCouponTemplateId != nil {
		pairs = append(pairs, pair{req.GetPlatformCouponTemplateId(), req.GetPlatformCouponId()})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].template < pairs[j].template })
	for _, p := range pairs {
		if p.coupon <= 0 {
			return nil, nil, errs.InvalidField("coupon_id", "用券时必须指定试算选中的券")
		}
		templates, coupons = append(templates, p.template), append(coupons, p.coupon)
	}
	return templates, coupons, nil
}
