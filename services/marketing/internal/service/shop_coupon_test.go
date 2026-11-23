package service

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func TestShopCouponScopeStopAndReplay(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	now := time.Now().UTC()
	in := &marketing.TemplateInput{Issuer: "shop", ShopId: 117, Type: "full_reduction", ThresholdCents: 9900, Value: 1500,
		Total: 1, PerUserLimit: 1, ValidFromMs: now.Add(-time.Hour).UnixMilli(), ValidToMs: now.Add(time.Hour).UnixMilli(),
		CampaignTitle: new("复购券"), OperationId: new("11111111111111111111111111111111")}
	first, err := f.s.CreateShopTemplate(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	id := first.Template.Id
	replay, err := f.s.CreateShopTemplate(ctx, in)
	if err != nil || replay.GetTemplate().GetId() != id {
		t.Fatalf("模板重放 %v %v", replay, err)
	}
	claim := &marketing.ClaimReq{UserId: 12, TemplateId: id, IdempotencyKey: new("claim-repeat")}
	coupon, err := f.s.Claim(ctx, claim)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.StopShopTemplate(ctx, &marketing.ShopTemplateRef{ShopId: 118, Id: id}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("其他店铺停止 %v", err)
	}
	if _, err := f.s.StopShopTemplate(ctx, &marketing.ShopTemplateRef{ShopId: 117, Id: id}); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.Claim(ctx, claim)
	if err != nil || got.GetUserCouponId() != coupon.GetUserCouponId() {
		t.Fatalf("原领券回执丢失 %v %v", got, err)
	}
	if _, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 13, TemplateId: id}); err == nil {
		t.Fatal("停止后仍可领取")
	}
	quote, err := f.s.Quote(ctx, &marketing.QuoteReq{UserId: 12, Shops: []*marketing.QuoteShop{{ShopId: 117, ItemsCents: 9900}}})
	if err != nil || len(quote.GetShops()) != 1 || quote.Shops[0].DiscountCents != 1500 {
		t.Fatalf("停止发放不可影响已领券 %v %v", quote, err)
	}
	stats, err := f.s.GetShopTemplateStats(ctx, &marketing.ShopTemplateRef{ShopId: 117, Id: id})
	if err != nil || stats.GetClaimed() != 1 || len(stats.GetDaily()) != 1 {
		t.Fatalf("统计与领取不一致 %v %v", stats, err)
	}
}

// 指定 SPU 的领券与实际锁券口径；SQL 旧券空范围仍表示全店通用。
func TestShopCouponProductScope(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	now := time.Now().UTC()
	var calls atomic.Int32
	f.s.GetProduct = func(_ context.Context, req *product.GetReq) (*product.ProductDetail, error) {
		calls.Add(1)
		switch req.GetId() {
		case 101, 102:
			return &product.ProductDetail{Id: req.GetId(), Shop: &product.ShopBrief{Id: 117}}, nil
		case 103:
			return &product.ProductDetail{Id: 103, Shop: &product.ShopBrief{Id: 118}}, nil
		default:
			return nil, errs.NotFound
		}
	}
	in := &marketing.TemplateInput{Issuer: "shop", ShopId: 117, Type: "full_reduction", ThresholdCents: 5000, Value: 6000,
		Total: 10, PerUserLimit: 2, ValidFromMs: now.Add(-time.Hour).UnixMilli(), ValidToMs: now.Add(time.Hour).UnixMilli(),
		CampaignTitle: new("指定商品券"), OperationId: new("22222222222222222222222222222222")}
	for _, ids := range [][]int64{{103}, {999}, {0}} {
		in.ProductIds = ids
		if _, err := f.s.CreateShopTemplate(ctx, in); !errs.Is(err, errs.Invalid("")) {
			t.Fatalf("无效商品 %v: %v", ids, err)
		}
	}
	calls.Store(0)
	in.ProductIds = []int64{102, 101, 102}
	row, err := f.s.CreateShopTemplate(ctx, in)
	if err != nil || !slices.Equal(row.GetTemplate().GetInput().GetProductIds(), []int64{101, 102}) || calls.Load() != 2 {
		t.Fatalf("范围持久化、去重失败：%+v %v，商品查询 %d", row, err, calls.Load())
	}
	tpl := row.GetTemplate().GetId()
	// 商品后来下架，原操作重放不得重新校验或改变已创建范围。
	f.s.GetProduct = func(context.Context, *product.GetReq) (*product.ProductDetail, error) {
		calls.Add(1)
		return nil, errs.NotFound
	}
	in.ProductIds = []int64{101, 102}
	if again, err := f.s.CreateShopTemplate(ctx, in); err != nil || again.GetTemplate().GetId() != tpl || calls.Load() != 2 {
		t.Fatalf("原请求重放：%+v %v", again, err)
	}
	in.ProductIds = []int64{101}
	if _, err := f.s.CreateShopTemplate(ctx, in); err == nil {
		t.Fatal("同请求修改范围被接受")
	}
	all, _ := f.claimed(t, 12, &marketing.TemplateInput{Issuer: "shop", ShopId: 117, Type: "full_reduction", ThresholdCents: 100000, Value: 1000})
	for _, spu := range []int64{101, 103} {
		resp, err := f.s.ListAvailable(ctx, &marketing.ListAvailableReq{ShopId: new(int64(117)), SpuId: &spu, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		ids := []int64{}
		for _, item := range resp.GetItems() {
			ids = append(ids, item.GetTemplate().GetId())
		}
		if !slices.Contains(ids, all) || slices.Contains(ids, tpl) != (spu == 101) {
			t.Fatalf("商品 %d 的可领券：%v", spu, ids)
		}
	}
	page, err := f.s.ListShopTemplates(ctx, &marketing.ShopTemplatePage{ShopId: 117, Limit: 10})
	if err != nil || len(page.GetItems()) != 2 {
		t.Fatalf("列表：%+v %v", page, err)
	}
	stats, err := f.s.GetShopTemplateStats(ctx, &marketing.ShopTemplateRef{ShopId: 117, Id: tpl})
	if err != nil || !slices.Equal(stats.GetProductIds(), []int64{101, 102}) {
		t.Fatalf("详情范围：%+v %v", stats, err)
	}
	claim, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 12, TemplateId: tpl, IdempotencyKey: new("scope-claim")})
	if err != nil || !slices.Equal(claim.GetCoupon().GetTemplate().GetInput().GetProductIds(), []int64{101, 102}) {
		t.Fatalf("领券回执：%+v %v", claim, err)
	}
	coupon := claim.GetUserCouponId()
	shop := &marketing.QuoteShop{ShopId: 117, ItemsCents: 10000, Items: []*marketing.QuoteItem{
		{SpuId: 101, AmountCents: 3000}, {SpuId: 103, AmountCents: 7000},
	}}
	req := &marketing.QuoteReq{UserId: 12, Shops: []*marketing.QuoteShop{shop}}
	quote, err := f.s.Quote(ctx, req)
	if err != nil || quote.GetShops()[0].GetDiscountCents() != 0 {
		t.Fatalf("非适用商品凑门槛：%+v %v", quote, err)
	}
	shop.Items = []*marketing.QuoteItem{{SpuId: 101, AmountCents: 2500}, {SpuId: 101, AmountCents: 3000}, {SpuId: 103, AmountCents: 4500}}
	quote, err = f.s.Quote(ctx, req)
	if err != nil || quote.GetShops()[0].GetDiscountCents() != 5500 || quote.GetShops()[0].GetSelectedCouponId() != coupon {
		t.Fatalf("同 SPU 多行凑门槛、范围抵满：%+v %v", quote, err)
	}
	// 全部为适用商品时仍须给店铺单留 1 分。
	shop.ItemsCents = 5500
	shop.Items = shop.Items[:2]
	quote, err = f.s.Quote(ctx, req)
	if err != nil || quote.GetShops()[0].GetDiscountCents() != 5499 {
		t.Fatalf("店铺单 1 分下限：%+v %v", quote, err)
	}
	lock := &marketing.LockReq{UserId: 12, TradeNo: "T-scope", TemplateIds: []int64{tpl}, CouponIds: []int64{coupon}}
	if _, err := f.s.Lock(ctx, lock); err == nil {
		t.Fatal("没有适用行的指定商品券锁定成功")
	}
	detail := &marketing.LockShop{ShopId: 117, CouponId: coupon, ProductIds: []int64{101, 102}, Items: []*marketing.QuoteItem{
		{SpuId: 101, AmountCents: 5500, ShopDiscountCents: new(int64(4500))},
		{SpuId: 103, AmountCents: 4500, ShopDiscountCents: new(int64(1000))},
	}}
	lock.Shops = []*marketing.LockShop{detail}
	if _, err := f.s.Lock(ctx, lock); err == nil {
		t.Fatal("非适用商品分得店铺券优惠")
	}
	detail.Items[0].ShopDiscountCents, detail.Items[1].ShopDiscountCents = new(int64(5500)), new(int64(0))
	detail.ProductIds = []int64{101}
	if _, err := f.s.Lock(ctx, lock); err == nil {
		t.Fatal("试算范围与当前范围不一致仍锁券")
	}
	detail.ProductIds = []int64{101, 102}
	locked, err := f.s.Lock(ctx, lock)
	if err != nil || !slices.Equal(locked.GetLockedIds(), []int64{coupon}) {
		t.Fatalf("正确锁券：%+v %v", locked, err)
	}
	if _, err := f.s.Consume(ctx, &marketing.ByTradeReq{TradeNo: lock.TradeNo}); err != nil {
		t.Fatal(err)
	}
	// 锁券记录即历史回执，不受后续模板范围影响。
	if _, err := f.s.db.ExecContext(ctx, "UPDATE coupon_template SET scope=JSON_ARRAY(102) WHERE id=?", tpl); err != nil {
		t.Fatal(err)
	}
	if replay, err := f.s.Lock(ctx, lock); err != nil || !slices.Equal(replay.GetLockedIds(), []int64{coupon}) {
		t.Fatalf("历史锁券重放失败：%+v %v", replay, err)
	}
}
