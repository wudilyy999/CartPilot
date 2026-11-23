package service

import (
	"context"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
)

func (f *fixture) claimed(t *testing.T, user int64, in *marketing.TemplateInput) (template, coupon int64) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	in.Total, in.PerUserLimit = 100, 5
	in.ValidFromMs, in.ValidToMs = now.Add(-time.Hour).UnixMilli(), now.Add(time.Hour).UnixMilli()
	template, err := f.s.CreateTemplate(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ActivateTemplate(ctx, &marketing.ByIdReq{Id: template}); err != nil {
		t.Fatal(err)
	}
	resp, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: user, TemplateId: template})
	if err != nil {
		t.Fatal(err)
	}
	return template, resp.GetUserCouponId()
}

// 每店选最优店铺券，平台券按店铺券后的金额判断门槛；不满门槛给出差额。
func TestQuotePicksBestPerShopThenPlatform(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const user = 7
	_, small := f.claimed(t, user, &marketing.TemplateInput{Issuer: "shop", ShopId: 1, Type: "full_reduction", ThresholdCents: 10000, Value: 1000})
	_, rate := f.claimed(t, user, &marketing.TemplateInput{Issuer: "shop", ShopId: 1, Type: "discount", ThresholdCents: 0, Value: 900, MaxDiscountCents: 1500})
	_, far := f.claimed(t, user, &marketing.TemplateInput{Issuer: "shop", ShopId: 2, Type: "full_reduction", ThresholdCents: 50000, Value: 5000})
	_, platform := f.claimed(t, user, &marketing.TemplateInput{Issuer: "platform", Type: "full_reduction", ThresholdCents: 20000, Value: 2000})
	f.claimed(t, 8, &marketing.TemplateInput{Issuer: "platform", Type: "full_reduction", ThresholdCents: 0, Value: 9900})

	resp, err := f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, Shops: []*marketing.QuoteShop{
		{ShopId: 1, ItemsCents: 20000},
		{ShopId: 2, ItemsCents: 12000},
	}})
	if err != nil {
		t.Fatal(err)
	}
	shop1, shop2 := resp.GetShops()[0], resp.GetShops()[1]
	// 9 折封顶 15 元 > 满 100 减 10。
	if shop1.GetSelectedCouponId() != rate || shop1.GetDiscountCents() != 1500 || len(shop1.GetCoupons()) != 2 {
		t.Fatalf("shop1 = %+v", shop1)
	}
	if shop1.GetCoupons()[0].GetUserCouponId() != small || shop1.GetCoupons()[0].GetTitle() != "满100减10" || shop1.GetCoupons()[1].GetTitle() != "9折" {
		t.Fatalf("shop1 coupons = %+v", shop1.GetCoupons())
	}
	if shop2.SelectedCouponId != nil || shop2.GetDiscountCents() != 0 || shop2.GetCoupons()[0].GetUserCouponId() != far ||
		shop2.GetCoupons()[0].GetApplicable() || shop2.GetCoupons()[0].GetReason() != "还差 380.00 元可用" {
		t.Fatalf("shop2 = %+v", shop2)
	}
	// 店铺券后 18500+12000=30500 ≥ 20000；他人的券不出现。
	if len(resp.GetPlatformCoupons()) != 1 || resp.GetSelectedPlatformCouponId() != platform || resp.GetPlatformDiscountCents() != 2000 {
		t.Fatalf("platform = %+v", resp)
	}

	// 指定店铺券、不用平台券。
	resp, err = f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, NoPlatformCoupon: new(true), Shops: []*marketing.QuoteShop{
		{ShopId: 1, ItemsCents: 20000, SelectedCouponId: &small},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetShops()[0].GetSelectedCouponId() != small || resp.GetShops()[0].GetDiscountCents() != 1000 ||
		resp.SelectedPlatformCouponId != nil || resp.GetPlatformDiscountCents() != 0 {
		t.Fatalf("selected = %+v", resp)
	}

	// 被锁的券不再出现。商品 205 元：用满 100 减 10 后不满平台门槛，改为不用店铺券、用平台券多省 10 元。
	if _, err := f.s.Lock(ctx, &marketing.LockReq{UserId: user, TradeNo: "T1", TemplateIds: []int64{shop1.GetCoupons()[1].GetTemplateId()}}); err != nil {
		t.Fatal(err)
	}
	resp, err = f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, Shops: []*marketing.QuoteShop{{ShopId: 1, ItemsCents: 20500}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.GetShops()[0].GetCoupons()) != 1 || resp.GetShops()[0].SelectedCouponId != nil || resp.GetShops()[0].GetDiscountCents() != 0 ||
		!resp.GetShops()[0].GetCoupons()[0].GetApplicable() || resp.GetSelectedPlatformCouponId() != platform || resp.GetPlatformDiscountCents() != 2000 {
		t.Fatalf("after lock = %+v", resp)
	}
	// 商品 195 元不满平台门槛：平台券按选定方案（用满 100 减 10 后 185 元）展示差额。
	resp, err = f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, Shops: []*marketing.QuoteShop{{ShopId: 1, ItemsCents: 19500}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetShops()[0].GetDiscountCents() != 1000 || resp.SelectedPlatformCouponId != nil ||
		resp.GetPlatformCoupons()[0].GetApplicable() || resp.GetPlatformCoupons()[0].GetReason() != "还差 15.00 元可用" {
		t.Fatalf("below threshold = %+v", resp)
	}
}

// 审阅反例：店铺商品 210 元，贪心先取满 200 减 20 后不满平台门槛只省 20；最优为满 100 减 5 + 平台满 200 减 50，省 55。
func TestQuoteBeatsGreedy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const user = 7
	_, big := f.claimed(t, user, &marketing.TemplateInput{Issuer: "shop", ShopId: 1, Type: "full_reduction", ThresholdCents: 20000, Value: 2000})
	_, small := f.claimed(t, user, &marketing.TemplateInput{Issuer: "shop", ShopId: 1, Type: "full_reduction", ThresholdCents: 10000, Value: 500})
	_, platform := f.claimed(t, user, &marketing.TemplateInput{Issuer: "platform", Type: "full_reduction", ThresholdCents: 20000, Value: 5000})

	resp, err := f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, Shops: []*marketing.QuoteShop{{ShopId: 1, ItemsCents: 21000}}})
	if err != nil {
		t.Fatal(err)
	}
	shop := resp.GetShops()[0]
	if shop.GetSelectedCouponId() != small || shop.GetDiscountCents() != 500 ||
		resp.GetSelectedPlatformCouponId() != platform || resp.GetPlatformDiscountCents() != 5000 {
		t.Fatalf("组合 = %+v", resp)
	}
	// 店铺券都按商品金额展示：满 200 减 20 可用但未选中。
	if shop.GetCoupons()[0].GetUserCouponId() != big || !shop.GetCoupons()[0].GetApplicable() || shop.GetCoupons()[0].GetDiscountCents() != 2000 {
		t.Fatalf("店铺券展示 = %+v", shop.GetCoupons())
	}
	// 平台券按选定方案的店铺券后金额 205 元展示。
	if p := resp.GetPlatformCoupons()[0]; !p.GetApplicable() || p.GetDiscountCents() != 5000 {
		t.Fatalf("平台券展示 = %+v", p)
	}

	// 买家手动指定满 200 减 20：该店固定不动，平台券不满门槛。
	resp, err = f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, Shops: []*marketing.QuoteShop{{ShopId: 1, ItemsCents: 21000, SelectedCouponId: &big}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetShops()[0].GetSelectedCouponId() != big || resp.SelectedPlatformCouponId != nil ||
		resp.GetPlatformCoupons()[0].GetReason() != "还差 10.00 元可用" {
		t.Fatalf("指定店铺券 = %+v", resp)
	}
	// 买家指定平台券、该店不用券：只评估这张平台券。
	resp, err = f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, SelectedPlatformCouponId: &platform,
		Shops: []*marketing.QuoteShop{{ShopId: 1, ItemsCents: 21000, NoCoupon: new(true)}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetShops()[0].SelectedCouponId != nil || resp.GetPlatformDiscountCents() != 5000 {
		t.Fatalf("不用店铺券 = %+v", resp)
	}
}

// 优惠相同时少用券、再取 id 小的：店铺满 100 减 10 + 平台满 300 减 20 与平台满 310 减 30 同样省 30 元，选后者；
// 两张同规则平台券取先领的。
func TestQuoteTiePrefersFewerCoupons(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const user = 7
	f.claimed(t, user, &marketing.TemplateInput{Issuer: "shop", ShopId: 1, Type: "full_reduction", ThresholdCents: 10000, Value: 1000})
	f.claimed(t, user, &marketing.TemplateInput{Issuer: "platform", Type: "full_reduction", ThresholdCents: 30000, Value: 2000})
	_, first := f.claimed(t, user, &marketing.TemplateInput{Issuer: "platform", Type: "full_reduction", ThresholdCents: 31000, Value: 3000})
	f.claimed(t, user, &marketing.TemplateInput{Issuer: "platform", Type: "full_reduction", ThresholdCents: 31000, Value: 3000})

	resp, err := f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, Shops: []*marketing.QuoteShop{{ShopId: 1, ItemsCents: 31000}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetShops()[0].SelectedCouponId != nil || resp.GetSelectedPlatformCouponId() != first || resp.GetPlatformDiscountCents() != 3000 {
		t.Fatalf("同额 = %+v", resp)
	}
}

// 最低实付：全额店铺券封顶为商品金额 − 1 分；平台券封顶为店铺券后合计 − 店铺数 × 1 分。
func TestQuoteKeepsOneCentPerShop(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const user = 7
	_, full := f.claimed(t, user, &marketing.TemplateInput{Issuer: "shop", ShopId: 1, Type: "full_reduction", Value: 5000})
	f.claimed(t, user, &marketing.TemplateInput{Issuer: "shop", ShopId: 3, Type: "full_reduction", Value: 100})
	_, platform := f.claimed(t, user, &marketing.TemplateInput{Issuer: "platform", Type: "full_reduction", Value: 9800})

	// 店铺 1 商品 50 元、立减 50：只能减 49.99。
	resp, err := f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, NoPlatformCoupon: new(true), Shops: []*marketing.QuoteShop{{ShopId: 1, ItemsCents: 5000}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetShops()[0].GetSelectedCouponId() != full || resp.GetShops()[0].GetDiscountCents() != 4999 {
		t.Fatalf("全额店铺券 = %+v", resp.GetShops()[0])
	}
	// 店铺 3 商品 1 分、立减 1 元：封顶后为 0，不可用并给出原因。
	resp, err = f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, NoPlatformCoupon: new(true), Shops: []*marketing.QuoteShop{{ShopId: 3, ItemsCents: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if c := resp.GetShops()[0].GetCoupons()[0]; c.GetApplicable() || c.GetDiscountCents() != 0 || c.GetReason() != "每张店铺单至少实付 0.01 元" ||
		resp.GetShops()[0].SelectedCouponId != nil {
		t.Fatalf("1 分店铺单 = %+v", resp.GetShops()[0])
	}
	// 两店各 50 元、不用店铺券，平台立减 98：只能减 100 − 2 分。
	resp, err = f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, Shops: []*marketing.QuoteShop{
		{ShopId: 1, ItemsCents: 5000, NoCoupon: new(true)},
		{ShopId: 2, ItemsCents: 5000},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetSelectedPlatformCouponId() != platform || resp.GetPlatformDiscountCents() != 9800 {
		t.Fatalf("平台券未触顶 = %+v", resp)
	}
	resp, err = f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, Shops: []*marketing.QuoteShop{
		{ShopId: 1, ItemsCents: 4900, NoCoupon: new(true)},
		{ShopId: 2, ItemsCents: 4900},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetPlatformDiscountCents() != 9798 || resp.GetPlatformCoupons()[0].GetDiscountCents() != 9798 {
		t.Fatalf("平台券封顶 = %+v", resp)
	}
	// 店铺券用到只剩 1 分后，平台券封顶为 0：不可用。
	resp, err = f.s.Quote(ctx, &marketing.QuoteReq{UserId: user, SelectedPlatformCouponId: &platform, Shops: []*marketing.QuoteShop{
		{ShopId: 1, ItemsCents: 5000, SelectedCouponId: &full},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if p := resp.GetPlatformCoupons()[0]; resp.SelectedPlatformCouponId != nil || p.GetApplicable() || p.GetReason() != "每张店铺单至少实付 0.01 元" {
		t.Fatalf("平台券无余量 = %+v", resp)
	}
}

func TestQuoteDiscountTitleKeepsBothDigits(t *testing.T) {
	c := heldCoupon{kind: "discount", threshold: 20000, value: 999}
	if got := c.option(30000, 1).Title; got != "满200享9.99折" {
		t.Fatalf("试算券标题 = %q", got)
	}
}

func TestQuoteRejectsBadInput(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for name, shops := range map[string][]*marketing.QuoteShop{
		"empty":     nil,
		"zero":      {{ShopId: 1}},
		"duplicate": {{ShopId: 1, ItemsCents: 1}, {ShopId: 1, ItemsCents: 1}},
	} {
		if _, err := f.s.Quote(ctx, &marketing.QuoteReq{UserId: 7, Shops: shops}); err == nil {
			t.Fatalf("%s: want error", name)
		}
	}
}

// 小规模随机输入与穷举一致：优惠合计最大；同额时少用券，再比较升序排列的券号。
// 券额与门槛只取少数几档，同额、同门槛的券和 1 分封顶经常出现。
func TestQuoteMatchesExhaustiveSearch(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r := rand.New(rand.NewPCG(20261118, 1))
	rule := func(issuer string, shop int64) *marketing.TemplateInput {
		in := &marketing.TemplateInput{Issuer: issuer, ShopId: shop, Type: "full_reduction",
			ThresholdCents: []int64{0, 5000, 10000, 20000}[r.IntN(4)], Value: []int64{500, 1000, 2000, 5000}[r.IntN(4)]}
		if r.IntN(3) == 0 {
			in.Type, in.Value, in.MaxDiscountCents = "discount", []int64{800, 900, 950}[r.IntN(3)], []int64{0, 1500}[r.IntN(2)]
		}
		return in
	}
	held := func(id int64, in *marketing.TemplateInput) heldCoupon {
		return heldCoupon{id: id, shopID: in.GetShopId(), issuer: in.GetIssuer(), kind: in.GetType(), threshold: in.GetThresholdCents(), value: in.GetValue(), maxDiscountCents: in.GetMaxDiscountCents()}
	}
	for n := range 60 {
		user := int64(100 + n)
		req := &marketing.QuoteReq{UserId: user}
		var shopCoupons [][]heldCoupon
		var platforms []heldCoupon
		for s := range 1 + r.IntN(4) {
			shop := int64(s + 1)
			items := []int64{1, 4000, 5000, 10000, 12000, 20000, 21000}[r.IntN(7)] + int64(r.IntN(3))
			req.Shops = append(req.Shops, &marketing.QuoteShop{ShopId: shop, ItemsCents: items})
			var mine []heldCoupon
			for range r.IntN(4) {
				in := rule("shop", shop)
				_, id := f.claimed(t, user, in)
				mine = append(mine, held(id, in))
			}
			shopCoupons = append(shopCoupons, mine)
		}
		for range r.IntN(4) {
			in := rule("platform", 0)
			_, id := f.claimed(t, user, in)
			platforms = append(platforms, held(id, in))
		}

		// 穷举：每店不用券或任一张可用店铺券，平台券不用或任一张（须有优惠）。
		floor := int64(len(req.Shops))
		var bestTotal int64 = -1
		var bestIDs []int64
		var bestPicks []*heldCoupon
		var bestPlatform *heldCoupon
		var bestPlatformCents int64
		picks := make([]*heldCoupon, len(req.Shops))
		var walk func(i int)
		walk = func(i int) {
			if i < len(req.Shops) {
				picks[i] = nil
				walk(i + 1)
				for j := range shopCoupons[i] {
					if shopCoupons[i][j].discount(req.Shops[i].GetItemsCents(), 1) > 0 {
						picks[i] = &shopCoupons[i][j]
						walk(i + 1)
					}
				}
				picks[i] = nil
				return
			}
			var after, shopCents int64
			var ids []int64
			for s, c := range picks {
				after += req.Shops[s].GetItemsCents()
				if c != nil {
					d := c.discount(req.Shops[s].GetItemsCents(), 1)
					after -= d
					shopCents += d
					ids = append(ids, c.id)
				}
			}
			for p := -1; p < len(platforms); p++ {
				var platform *heldCoupon
				var platformCents int64
				all := slices.Clone(ids)
				if p >= 0 {
					platform = &platforms[p]
					if platformCents = platform.discount(after, floor); platformCents <= 0 {
						continue
					}
					all = append(all, platform.id)
				}
				slices.Sort(all)
				total := shopCents + platformCents
				if total > bestTotal || total == bestTotal && (len(all) < len(bestIDs) || len(all) == len(bestIDs) && slices.Compare(all, bestIDs) < 0) {
					bestTotal, bestIDs, bestPicks, bestPlatform, bestPlatformCents = total, all, slices.Clone(picks), platform, platformCents
				}
			}
		}
		walk(0)

		resp, err := f.s.Quote(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		for s, c := range bestPicks {
			got := resp.GetShops()[s]
			if c == nil && got.SelectedCouponId != nil || c != nil && (got.GetSelectedCouponId() != c.id || got.GetDiscountCents() != c.discount(req.Shops[s].GetItemsCents(), 1)) {
				t.Fatalf("第 %d 组店铺 %d：试算 = %+v，穷举 = %+v", n, s+1, got, c)
			}
		}
		if bestPlatform == nil && resp.SelectedPlatformCouponId != nil ||
			bestPlatform != nil && (resp.GetSelectedPlatformCouponId() != bestPlatform.id || resp.GetPlatformDiscountCents() != bestPlatformCents) {
			t.Fatalf("第 %d 组平台券：试算 = %+v，穷举 = %+v / %d", n, resp, bestPlatform, bestPlatformCents)
		}
	}
}

// seedCoupons 直接写入券模板并各发一张给 user（逐张领券太慢），返回与 in 同序的 user_coupon id。
func (f *fixture) seedCoupons(t testing.TB, user int64, in []*marketing.TemplateInput) []int64 {
	t.Helper()
	now := time.Now().UTC()
	from, to := now.Add(-time.Hour), now.Add(time.Hour)
	var templates, coupons []string
	var templateArgs, couponArgs []any
	ids := make([]int64, len(in))
	for i, c := range in {
		template, err := f.s.ids.Next()
		if err != nil {
			t.Fatal(err)
		}
		if ids[i], err = f.s.ids.Next(); err != nil {
			t.Fatal(err)
		}
		templates = append(templates, "(?, ?, ?, ?, ?, ?, ?, 1, 1, ?, ?, 'active', ?, ?)")
		templateArgs = append(templateArgs, template, c.GetIssuer(), c.GetShopId(), c.GetType(), c.GetThresholdCents(), c.GetValue(), c.GetMaxDiscountCents(), from, to, now, now)
		coupons = append(coupons, "(?, ?, ?, 1, 'unused', ?, ?, ?)")
		couponArgs = append(couponArgs, ids[i], template, user, to, now, now)
	}
	if _, err := f.s.db.Exec(`INSERT INTO coupon_template
(id, issuer, shop_id, type, threshold_cents, value, max_discount_cents, total, per_user_limit, valid_from, valid_to, status, created_at, updated_at) VALUES `+strings.Join(templates, ","), templateArgs...); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(`INSERT INTO user_coupon (id, template_id, user_id, claim_seq, status, expires_at, created_at, updated_at) VALUES `+strings.Join(coupons, ","), couponArgs...); err != nil {
		t.Fatal(err)
	}
	return ids
}

// 50 家店、每店 perShop 张店铺券、platform 张平台券时，单次试算的耗时有上限，同输入两次结果相同且合法；
// 超过精确搜索运算量上限时记 Warn 日志，没超过时不记。
// 整额：券额都是 5 元的倍数，可达合计大量重合；分散：券额两两不同，可达合计成倍增长。
// 选中结果按“店铺#第几张 / 平台#第几张”记录，便于和修复前的输出逐项比较。
func TestQuoteFiftyShopsBounded(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for n, c := range []struct {
		name              string
		perShop, platform int
		round             bool
		budget            int64 // 大于 0 时只发一张平台券，门槛为商品合计 − budget：店铺券合计不能超过 budget
		greedy            bool  // 预期超过运算量上限、按贪心评估
	}{
		{"整额 50店×4券×10平台券", 4, 10, true, 0, false},
		{"分散 50店×20券×30平台券", 20, 30, false, 0, true},
		{"整额 50店×10券×30平台券", 10, 30, true, 0, true},
		{"整额 50店×20券×30平台券", 20, 30, true, 0, true},
		// 小额分散的店铺券在 40 元预算内几乎每个金额都可达：可达合计个数不超过上限，但每家店都要扩展约 4000 个合计。
		// 退回贪心时仍按预算选店铺券，平台券照样可用。
		{"预算 40 元 50店×20券×1平台券", 20, 1, false, 4000, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			user := int64(1000 + n)
			req := &marketing.QuoteReq{UserId: user}
			var in []*marketing.TemplateInput
			var labels []string
			var itemsTotal int64
			for s := range int64(50) {
				req.Shops = append(req.Shops, &marketing.QuoteShop{ShopId: s + 1, ItemsCents: 20000 + 37*s})
				itemsTotal += 20000 + 37*s
				for j := range int64(c.perShop) {
					value := 500 * (j + 1)
					switch {
					case c.budget > 0:
						value = 1 + (7*s+13*j)%199
					case !c.round:
						value += 7*s + j
					}
					in = append(in, &marketing.TemplateInput{Issuer: "shop", ShopId: s + 1, Type: "full_reduction", ThresholdCents: 1000 * j, Value: value})
					labels = append(labels, fmt.Sprintf("店%d#%d", s+1, j))
				}
			}
			for p := range int64(c.platform) {
				threshold := 900000 - 20000*p
				if c.budget > 0 {
					threshold = itemsTotal - c.budget
				}
				in = append(in, &marketing.TemplateInput{Issuer: "platform", Type: "full_reduction", ThresholdCents: threshold, Value: 30000 + 1000*p})
				labels = append(labels, fmt.Sprintf("平台#%d", p))
			}
			ids := f.seedCoupons(t, user, in)
			rules := map[int64]*marketing.TemplateInput{}
			label := map[int64]string{}
			for i, id := range ids {
				rules[id], label[id] = in[i], labels[i]
			}

			var first *marketing.QuoteResp
			for round := range 2 {
				f.serviceLogs.Reset()
				start := time.Now()
				resp, err := f.s.Quote(ctx, req)
				elapsed := time.Since(start)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("第 %d 次试算耗时 %v；日志：%s", round+1, elapsed, strings.TrimSpace(f.serviceLogs.String()))
				if elapsed > time.Second {
					t.Errorf("试算耗时 %v 超过 1s", elapsed)
				}
				if logged := strings.Contains(f.serviceLogs.String(), "level=WARN msg=试算选券超过精确搜索运算量上限"); logged != c.greedy {
					t.Errorf("退回贪心的日志 = %v, want %v", logged, c.greedy)
				}
				if first == nil {
					first = resp
				} else if !reflect.DeepEqual(first, resp) {
					t.Fatal("同一输入两次试算结果不同")
				}
			}

			// 合法性：店铺券属于该店、满足门槛、每店至少实付 1 分；平台券满足门槛、合计至少留店铺数 × 1 分。
			var picked []string
			var after, shopTotal int64
			for i, s := range first.GetShops() {
				items := req.Shops[i].GetItemsCents()
				after += items - s.GetDiscountCents()
				shopTotal += s.GetDiscountCents()
				if s.SelectedCouponId == nil {
					continue
				}
				rule := rules[s.GetSelectedCouponId()]
				if rule.GetIssuer() != "shop" || rule.GetShopId() != s.GetShopId() || items < rule.GetThresholdCents() ||
					s.GetDiscountCents() != min(rule.GetValue(), items-1) {
					t.Fatalf("店铺 %d 选券不合法: %+v", s.GetShopId(), s)
				}
				picked = append(picked, label[s.GetSelectedCouponId()])
			}
			if first.SelectedPlatformCouponId != nil {
				rule := rules[first.GetSelectedPlatformCouponId()]
				if rule.GetIssuer() != "platform" || after < rule.GetThresholdCents() || first.GetPlatformDiscountCents() != min(rule.GetValue(), after-50) {
					t.Fatalf("平台券不合法: %+v", first)
				}
				picked = append(picked, label[first.GetSelectedPlatformCouponId()])
			}
			t.Logf("店铺券优惠 %d 分，平台券优惠 %d 分，选中 %s", shopTotal, first.GetPlatformDiscountCents(), strings.Join(picked, " "))
			if c.budget > 0 && (first.GetPlatformDiscountCents() != 30000 || shopTotal > c.budget) {
				t.Errorf("预算内贪心应保住平台券: 店铺券 %d 分，平台券 %d 分", shopTotal, first.GetPlatformDiscountCents())
			}
		})
	}
}
