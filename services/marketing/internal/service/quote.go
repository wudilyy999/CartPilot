package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// maxSearchSteps 单次试算精确搜索的运算量上限：扩展一个可达合计、比较平局时回溯一层、在末层核算一个合计各记一次。
// 保留的可达状态也不超过这个数，用满时本机约 3–12 ms。用完后其余平台券按贪心评估并记 Warn 日志。
// 运算量只取决于输入，同一输入的试算与下单复算走同一条路径、结果相同。
const maxSearchSteps = 500_000

// heldCoupon 用户持有的一张可用券及其模板规则。
type heldCoupon struct {
	id, templateID, shopID             int64
	issuer, kind                       string
	threshold, value, maxDiscountCents int64
	productIDs                         []int64
}

// appliesTo 旧券或全店券适用于该店全部商品。
func (c heldCoupon) appliesTo(spuID int64) bool {
	return len(c.productIDs) == 0 || slices.Contains(c.productIDs, spuID)
}

// discount 按金额计算优惠：不满门槛为 0；封顶为 amount − floor，给店铺单留出每单至少 1 分的实付。
func (c heldCoupon) discount(amount, floor int64) int64 {
	if amount <= floor || amount < c.threshold {
		return 0
	}
	discount := c.value
	if c.kind == "discount" {
		discount = (amount*(1000-c.value) + 500) / 1000
		if c.maxDiscountCents > 0 {
			discount = min(discount, c.maxDiscountCents)
		}
	}
	return min(discount, amount-floor)
}

// option 按给定金额展示这张券；不可用时给出原因。
func (c heldCoupon) option(amount, floor int64) *marketing.CouponOption {
	o := &marketing.CouponOption{UserCouponId: c.id, TemplateId: c.templateID, Title: c.title(), DiscountCents: c.discount(amount, floor)}
	o.ProductIds = c.productIDs
	o.Applicable = o.DiscountCents > 0
	switch {
	case len(c.productIDs) > 0 && amount == 0:
		reason := "订单中没有适用商品"
		o.Reason = &reason
	case amount < c.threshold:
		gap := c.threshold - amount
		reason := fmt.Sprintf("还差 %d.%02d 元可用", gap/100, gap%100)
		o.Reason = &reason
	case amount <= floor:
		reason := "每张店铺单至少实付 0.01 元"
		o.Reason = &reason
	}
	return o
}

func (c heldCoupon) title() string {
	prefix := ""
	if c.threshold > 0 {
		prefix = fmt.Sprintf("满%s", yuan(c.threshold))
	}
	if c.kind == "discount" {
		// 有门槛时用“享”隔开，避免“满2008.5折”这种数字连在一起读不出门槛。
		rate := yuan(c.value) + "折"
		if prefix == "" {
			return rate
		}
		return prefix + "享" + rate
	}
	if prefix == "" {
		return fmt.Sprintf("立减%s", yuan(c.value))
	}
	return fmt.Sprintf("%s减%s", prefix, yuan(c.value))
}

func yuan(cents int64) string {
	return trimZero(fmt.Sprintf("%d.%02d", cents/100, cents%100))
}

func trimZero(s string) string {
	for s[len(s)-1] == '0' {
		s = s[:len(s)-1]
	}
	if s[len(s)-1] == '.' {
		s = s[:len(s)-1]
	}
	return s
}

// plan 一种选券方案：picks 与请求店铺同序，nil 表示该店不用券。
type plan struct {
	picks         []*heldCoupon
	platform      *heldCoupon
	afterShop     int64 // 店铺券后合计
	platformCents int64
	total         int64 // 店铺券与平台券优惠合计
}

// better 优惠合计更多者胜；相同时按 prefer 取舍。
func (p plan) better(q plan) bool {
	if p.total != q.total {
		return p.total > q.total
	}
	return prefer(append(slices.Clone(p.picks), p.platform), append(slices.Clone(q.picks), q.platform))
}

// prefer 优惠相同时 a 是否优于 b：少用券优先，再比较升序排列的 user_coupon id，小者优先。
// 每张券只属于一个店铺，两种选法并上同一批券后先后关系不变，所以背包里同额只留一种选法不会丢掉最终最优。
func prefer(a, b []*heldCoupon) bool {
	ids := func(coupons []*heldCoupon) []int64 {
		var out []int64
		for _, c := range coupons {
			if c != nil {
				out = append(out, c.id)
			}
		}
		slices.Sort(out)
		return out
	}
	x, y := ids(a), ids(b)
	if len(x) != len(y) {
		return len(x) < len(y)
	}
	return slices.Compare(x, y) < 0
}

// reachState 分组背包的一个可达状态：在前若干家自动选券的店铺上，店铺券合计为 sum、共 count 张，
// 由上一层第 parent 个状态在本店加上 pick（nil 表示本店不用券）得到。
type reachState struct {
	sum    int64
	parent int32
	count  int32
	pick   *heldCoupon
}

// Quote 结算试算（docs/platform/04 B-CHK-01）：求店铺券与平台券优惠合计最大的组合，每张店铺单至少实付 1 分。
// 可用条件与 Lock 一致（unused 且未过期），保证试算选中的券在下单时能锁上。
func (s *Service) Quote(ctx context.Context, req *marketing.QuoteReq) (*marketing.QuoteResp, error) {
	if len(req.GetShops()) == 0 || len(req.GetShops()) > 50 {
		return nil, errs.InvalidField("shops", "店铺数须在 1–50")
	}
	seen := map[int64]bool{}
	for _, shop := range req.GetShops() {
		if shop.GetItemsCents() <= 0 {
			return nil, errs.InvalidField("items_cents", "商品金额须大于 0")
		}
		if seen[shop.GetShopId()] {
			return nil, errs.InvalidField("shop_id", "店铺重复")
		}
		seen[shop.GetShopId()] = true
		if shop.IsSetItems() {
			var total int64
			for _, item := range shop.GetItems() {
				if item.GetSpuId() <= 0 || item.GetAmountCents() < 0 {
					return nil, errs.InvalidField("items", "商品或金额不合法")
				}
				total += item.GetAmountCents()
			}
			if total != shop.GetItemsCents() {
				return nil, errs.InvalidField("items_cents", "商品金额与店铺金额不一致")
			}
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.template_id, t.issuer, t.shop_id, t.type, t.threshold_cents, t.value, t.max_discount_cents, t.scope
FROM user_coupon c JOIN coupon_template t ON t.id=c.template_id
WHERE c.user_id=? AND c.status='unused' AND c.expires_at > UTC_TIMESTAMP(3) ORDER BY c.id`, req.GetUserId())
	if err != nil {
		return nil, fmt.Errorf("marketing: 查询可用券: %w", err)
	}
	defer rows.Close()
	var held []heldCoupon
	for rows.Next() {
		var c heldCoupon
		var scope []byte
		if err := rows.Scan(&c.id, &c.templateID, &c.issuer, &c.shopID, &c.kind, &c.threshold, &c.value, &c.maxDiscountCents, &scope); err != nil {
			return nil, err
		}
		if len(scope) > 0 {
			if err := json.Unmarshal(scope, &c.productIDs); err != nil {
				return nil, err
			}
		}
		held = append(held, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	shops := req.GetShops()
	floor := int64(len(shops)) // 平台券封顶：每张店铺单至少留 1 分
	resp := &marketing.QuoteResp{PlatformCoupons: []*marketing.CouponOption{}}
	shopCents := map[int64]int64{}           // 可用店铺券 user_coupon id → 优惠
	fixed := make([]*heldCoupon, len(shops)) // 买家指定且可用的店铺券；不用券和自动选券的店铺为 nil
	var auto []int                           // 自动选券的店铺下标
	var usable [][]*heldCoupon               // 与 auto 同序：该店可用的店铺券，按优惠升序
	var itemsTotal, fixedCents int64
	for i, shop := range shops {
		itemsTotal += shop.GetItemsCents()
		quote := &marketing.ShopQuote{ShopId: shop.GetShopId(), Coupons: []*marketing.CouponOption{}}
		var candidates []*heldCoupon
		seen := map[int64]bool{} // 已有候选券的优惠金额
		for j := range held {
			c := &held[j]
			if c.issuer != "shop" || c.shopID != shop.GetShopId() {
				continue
			}
			amount := shop.GetItemsCents()
			if len(c.productIDs) > 0 {
				amount = 0
				for _, item := range shop.GetItems() {
					if c.appliesTo(item.GetSpuId()) {
						amount += item.GetAmountCents()
					}
				}
			}
			// 范围内金额可抵满，但店铺单整体须至少实付 1 分。
			o := c.option(amount, max(0, amount-shop.GetItemsCents()+1))
			quote.Coupons = append(quote.Coupons, o)
			if !o.Applicable {
				continue
			}
			shopCents[c.id] = o.DiscountCents
			if c.id == shop.GetSelectedCouponId() && !shop.GetNoCoupon() {
				fixed[i] = c
			}
			// 同一家店优惠相同的券可以互换，同额时 prefer 本来就选 id 小的（held 按 id 升序），只留第一张。
			if !seen[o.DiscountCents] {
				seen[o.DiscountCents] = true
				candidates = append(candidates, c)
			}
		}
		slices.SortFunc(candidates, func(a, b *heldCoupon) int { return cmp.Compare(shopCents[a.id], shopCents[b.id]) })
		resp.Shops = append(resp.Shops, quote)
		switch {
		case fixed[i] != nil:
			fixedCents += shopCents[fixed[i].id]
		case !shop.GetNoCoupon() && len(candidates) > 0:
			// 没有可用店铺券的店铺不参与背包，回溯链因此只经过有券的店铺。
			auto = append(auto, i)
			usable = append(usable, candidates)
		}
	}

	// 不用平台券时没有预算约束，各店取最大店铺券即最优（同额取 id 小的，held 按 id 升序）。
	greedy := slices.Clone(fixed)
	for k, i := range auto {
		for _, c := range usable[k] {
			if greedy[i] == nil || shopCents[c.id] > shopCents[greedy[i].id] {
				greedy[i] = c
			}
		}
	}
	finish := func(picks []*heldCoupon, platform *heldCoupon) plan {
		p := plan{picks: picks, platform: platform, afterShop: itemsTotal}
		for _, c := range picks {
			if c != nil {
				p.afterShop -= shopCents[c.id]
			}
		}
		if platform != nil {
			p.platformCents = platform.discount(p.afterShop, floor)
		}
		p.total = itemsTotal - p.afterShop + p.platformCents
		return p
	}

	// layers[k] 是在前 k 家自动选券的店铺上可达的状态，每个合计只留一个；steps 为精确搜索已用的运算量。
	// 店铺券优惠都大于 0，合计沿回溯链只增不减：按较大预算构建的末层，筛出合计不超过较小预算的状态，
	// 与按较小预算构建的结果相同（同一合计的选法集合一样，留下的也是同一个）。所以只在预算变大时重建。
	var layers [][]reachState
	builtBudget := int64(-1)
	steps := 0
	// prefers 第 layer 层的两个状态 a 是否优于 b，与 prefer 同序：少用券优先；张数相同时，两种选法不同的券里
	// id 最小的那张属于 a 则 a 优先，等价于比较升序排列的券号。指定店铺券与平台券两边相同，不影响比较。
	// 沿回溯链逐层比较到共同祖先：同一层每家店只出一张券，同层 pick 不同即两边各自独有。
	prefers := func(layer int, a, b reachState) bool {
		if a.count != b.count {
			return a.count < b.count
		}
		minA, minB := int64(math.MaxInt64), int64(math.MaxInt64)
		for {
			steps++
			if a.pick != b.pick {
				if a.pick != nil {
					minA = min(minA, a.pick.id)
				}
				if b.pick != nil {
					minB = min(minB, b.pick.id)
				}
			}
			if a.parent == b.parent {
				return minA < minB
			}
			layer--
			a, b = layers[layer][a.parent], layers[layer][b.parent]
		}
	}
	// build 分组背包：在自动选券的店铺上逐店扩展可达的店铺券合计，超过预算剪枝（候选券按优惠升序，遇到超预算即停），
	// 同一合计只留 prefers 更优的选法，选法记在回溯链上。运算量用完时返回 false。
	build := func(budget int64) bool {
		if budget <= builtBudget {
			return true
		}
		builtBudget = -1
		layers = [][]reachState{{{parent: -1}}}
		index := map[int64]int32{} // 本层合计 → 下标
		for k := range auto {
			var next []reachState
			clear(index)
			add := func(s reachState) {
				steps++
				if at, found := index[s.sum]; !found {
					index[s.sum] = int32(len(next))
					next = append(next, s)
				} else if prefers(k+1, s, next[at]) {
					next[at] = s
				}
			}
			for parent, prior := range layers[k] {
				add(reachState{sum: prior.sum, parent: int32(parent), count: prior.count})
				for _, coupon := range usable[k] {
					sum := prior.sum + shopCents[coupon.id]
					if sum > budget || steps > maxSearchSteps {
						break
					}
					add(reachState{sum: sum, parent: int32(parent), count: prior.count + 1, pick: coupon})
				}
				if steps > maxSearchSteps {
					return false
				}
			}
			layers = append(layers, next)
		}
		builtBudget = budget
		return true
	}
	// exact 用平台券 c 时的最优方案：预算为“商品合计 − 平台券门槛 − 指定店铺券”。
	// 满减与折扣平台券的优惠都随店铺券合计单调不减，预算内店铺券合计最大即总优惠最大；
	// 这里逐个比较可达合计，是为了总优惠相同时也能少用券。c 怎么选都用不上时 ok 为 false；运算量用完时 exceeded 为 true。
	exact := func(c *heldCoupon) (p plan, ok, exceeded bool) {
		budget := itemsTotal - c.threshold - fixedCents
		if budget < 0 {
			return plan{}, false, false
		}
		if !build(budget) {
			return plan{}, false, true
		}
		last := layers[len(auto)]
		at, total := -1, int64(0)
		for i, s := range last {
			steps++
			if s.sum > budget {
				continue
			}
			platformCents := c.discount(itemsTotal-fixedCents-s.sum, floor)
			sum := fixedCents + s.sum + platformCents
			if platformCents > 0 && (at < 0 || sum > total || sum == total && prefers(len(auto), s, last[at])) {
				at, total = i, sum
			}
			if steps > maxSearchSteps {
				return plan{}, false, true
			}
		}
		if at < 0 {
			return plan{}, false, false
		}
		picks := slices.Clone(fixed)
		for k, s := len(auto), last[at]; k > 0; k-- {
			picks[auto[k-1]] = s.pick
			s = layers[k-1][s.parent]
		}
		return finish(picks, c), true, false
	}
	greedyCoupons := 0 // 按贪心评估的平台券张数
	evaluate := func(c *heldCoupon) (plan, bool) {
		if steps <= maxSearchSteps {
			if p, ok, exceeded := exact(c); !exceeded {
				return p, ok
			}
		}
		// 精确搜索的运算量已用完：退回贪心。按店铺顺序，每店取不超出剩余预算的最大店铺券，再算这张平台券；
		// 预算够用时与“各店取最大店铺券”相同，不够时也不会因店铺券用多了而让平台券不满门槛。
		greedyCoupons++
		budget := itemsTotal - c.threshold - fixedCents
		if budget < 0 {
			return plan{}, false
		}
		picks := slices.Clone(fixed)
		for k, i := range auto {
			for _, coupon := range slices.Backward(usable[k]) {
				if shopCents[coupon.id] <= budget {
					picks[i] = coupon
					budget -= shopCents[coupon.id]
					break
				}
			}
		}
		p := finish(picks, c)
		return p, p.platformCents > 0
	}

	var platforms, distinct []*heldCoupon
	type platformRule struct {
		kind                  string
		threshold, value, max int64
	}
	seenRules := map[platformRule]bool{}
	for j := range held {
		c := &held[j]
		if c.issuer != "platform" {
			continue
		}
		platforms = append(platforms, c)
		// 规则相同的平台券可以互换，同额时 prefer 本来就选 id 小的，自动选券只评估第一张。
		rule := platformRule{c.kind, c.threshold, c.value, c.maxDiscountCents}
		if !seenRules[rule] {
			seenRules[rule] = true
			distinct = append(distinct, c)
		}
	}
	best := finish(greedy, nil)
	if !req.GetNoPlatformCoupon() {
		// 买家指定的平台券只评估这一张；它怎么选都用不上时按自动最优处理。
		chosen := false
		for _, c := range platforms {
			if c.id == req.GetSelectedPlatformCouponId() {
				var p plan
				if p, chosen = evaluate(c); chosen {
					best = p
				}
			}
		}
		if !chosen {
			// 门槛最低（预算最大）的先算，一次构建供其余平台券共用。
			slices.SortStableFunc(distinct, func(a, b *heldCoupon) int { return cmp.Compare(a.threshold, b.threshold) })
			for _, c := range distinct {
				if p, ok := evaluate(c); ok && p.better(best) {
					best = p
				}
			}
		}
	}
	if greedyCoupons > 0 {
		s.log.WarnContext(ctx, "试算选券超过精确搜索运算量上限，部分平台券按贪心评估", "user_id", req.GetUserId(),
			"shops", len(shops), "platform_rules", len(distinct), "greedy_platform_coupons", greedyCoupons, "steps", steps)
	}

	// 展示按最终方案下的金额：店铺券按该店商品金额，平台券按选定店铺券后的合计。
	for i, c := range best.picks {
		if c != nil {
			resp.Shops[i].SelectedCouponId = &c.id
			resp.Shops[i].DiscountCents = shopCents[c.id]
		}
	}
	for _, c := range platforms {
		resp.PlatformCoupons = append(resp.PlatformCoupons, c.option(best.afterShop, floor))
	}
	if best.platform != nil {
		resp.SelectedPlatformCouponId = &best.platform.id
		resp.PlatformDiscountCents = best.platformCents
	}
	return resp, nil
}
