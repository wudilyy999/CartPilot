package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// 页面内助手提示（B-AG-12、M-AG-07）：规则由本文件实现，所有数字取自平台正式工具结果，不调用模型、不产生写操作。
// 对话中的同名卡片（凑单方案、对比、物流、可退金额）走同一套工具与规则，保证页面提示与对话数字一致。

type InsightAsk struct {
	Label  string `json:"label"`
	Prompt string `json:"prompt"`
}
type InsightLink struct {
	Label string `json:"label"`
	To    string `json:"to"`
}
type Insight struct {
	Headline   string          `json:"headline"`
	Detail     string          `json:"detail"`
	Tone       string          `json:"tone"`
	Sources    []string        `json:"sources"`
	VerifiedAt time.Time       `json:"verified_at"`
	Ask        InsightAsk      `json:"ask"`
	Link       *InsightLink    `json:"link,omitempty"`
	Card       json.RawMessage `json:"card,omitempty"`
}

// cst 用于面向用户的日期文案（平台时间一律按北京时间展示）。
var cst = time.FixedZone("CST", 8*3600)

// lookupTool 按角色查工具：买家与商家可以有同名工具（例如 propose_automation），规则与权限不同。
func lookupTool(role, name string) (Definition, bool) {
	for _, t := range Registry() {
		if t.Role == role && t.Name == name {
			return t, true
		}
	}
	return Definition{}, false
}

// checkFacts 校验平台工具结果：来源与核对时间、结果大小、卡片类型归属与时效、商品卡归属。
func checkFacts(t Definition, result ToolResult) error {
	if err := fresh(result.Source, result.VerifiedAt); err != nil {
		return err
	}
	if !json.Valid(result.Data) || len(result.Data) > 256*1024 {
		return errs.New(502, "TOOL_RESULT_INVALID", "平台工具结果不是受限 JSON")
	}
	if len(result.Card) > 0 {
		var card Card
		if err := json.Unmarshal(result.Card, &card); err != nil {
			return errors.Join(errs.New(502, "TOOL_CARD_INVALID", "卡片不是 JSON 对象"), err)
		}
		if card.Kind != t.CardKind || t.CardKind == "" {
			return errs.New(502, "TOOL_CARD_INVALID", "卡片不属于该正式工具")
		}
		if err := fresh(card.Source, card.VerifiedAt); err != nil {
			return err
		}
	}
	if len(result.Products) > 0 {
		if t.Name != "search_products" && t.Name != "get_product" {
			return errs.New(502, "TOOL_PRODUCTS_INVALID", "工具不可呈现商品卡")
		}
		if !json.Valid(result.Products) {
			return errs.New(502, "TOOL_PRODUCTS_INVALID", "商品卡不是 JSON")
		}
	}
	return nil
}

// read 以给定身份调用一个平台读工具，校验事实并把 data 解码到 out。
func (s *Service) read(ctx context.Context, a Authority, name string, args any, out any) (ToolResult, error) {
	t, ok := lookupTool(a.Principal.Role, name)
	if !ok || t.Kind != "" || !a.Principal.Has(t.Scope) {
		return ToolResult{}, errs.PermissionDenied
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return ToolResult{}, err
	}
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	v, err := s.Commerce.Read(c, a, name, raw)
	if err != nil {
		return v, err
	}
	if err := checkFacts(t, v); err != nil {
		return v, err
	}
	if out != nil {
		if err := json.Unmarshal(v.Data, out); err != nil {
			return v, errors.Join(errs.New(502, "TOOL_RESULT_INVALID", name+" 结果字段不符合约定"), err)
		}
	}
	return v, nil
}

func older(a, b time.Time) time.Time {
	if a.IsZero() || b.Before(a) {
		return b
	}
	return a
}
func malformed(name string) error {
	return errs.New(502, "TOOL_RESULT_INVALID", name+" 结果缺少必要字段")
}

// degrade 把平台不可用（5xx 或非业务错误）统一为 503 DEGRADED，页面据此隐藏提示；4xx 业务错误原样返回。
func degrade(err error) error {
	if e, ok := errs.As(err); ok && e.Status < 500 {
		return err
	}
	return errors.Join(errs.Degraded("agent"), err)
}

// yuan 是买家侧金额文案：¥12、¥12.50。
func yuan(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return sign + "¥" + strings.TrimSuffix(fmt.Sprintf("%d.%02d", cents/100, cents%100), ".00")
}

// grouped 按千分位分组：12345 → 12,345。
func grouped(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// floorHours 返回 d 的整小时数（向下取整，负数同样向下）。
func floorHours(d time.Duration) int64 { return int64(math.Floor(d.Hours())) }

// BuyerInsight 实现 B-AG-12：商品页同类比价、购物车凑单、订单发货/物流/可退金额。没有值得提示的内容时返回 nil。
func (s *Service) BuyerInsight(ctx context.Context, p Principal, credential string, page PageContext) (*Insight, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if p.Role != "buyer" || p.Act != "user" {
		return nil, errs.PermissionDenied
	}
	if credential == "" {
		return nil, errs.Unauthenticated
	}
	a := Authority{Principal: p, Token: credential}
	var v *Insight
	var err error
	switch page.Page {
	case "product":
		if page.ProductID == "" || len(page.ProductID) > 30 {
			return nil, errs.InvalidField("product_id", "必填")
		}
		v, err = s.productInsight(ctx, a, page.ProductID)
	case "cart":
		v, err = s.cartInsight(ctx, a)
	case "order":
		if page.OrderNo == "" || len(page.OrderNo) > 64 {
			return nil, errs.InvalidField("order_no", "必填")
		}
		v, err = s.orderInsight(ctx, a, page.OrderNo)
	default:
		return nil, errs.Invalid("page 只能是 product、cart 或 order")
	}
	if err != nil {
		return nil, degrade(err)
	}
	return v, nil
}

type skuFacts struct {
	SkuID     string `json:"sku_id"`
	SpecLabel string `json:"spec_label"`
	Available int64  `json:"available"`
}
type productFacts struct {
	SpuID       string     `json:"spu_id"`
	ShopID      string     `json:"shop_id"`
	Title       string     `json:"title"`
	Image       string     `json:"image"`
	Skus        []skuFacts `json:"skus"`
	Status      string     `json:"status"`
	Category    string     `json:"category"`
	MinPrice    int64      `json:"min_price_cents"`
	Rating      float64    `json:"rating"`
	ReviewCount int64      `json:"review_count"`
	HasPhoto    bool       `json:"has_photo"`
}

func (p productFacts) valid() bool { return p.SpuID != "" && p.Title != "" && p.MinPrice > 0 }
func (p productFacts) score() float64 {
	return p.Rating*1000 + math.Log10(float64(p.ReviewCount)+1)
}

// productInsight：同二级分类在售商品不足 2 件时不提示；中位价取排序后第 n/2 个；评分排名按“比它高的件数 + 1”占比向上取整。
func (s *Service) productInsight(ctx context.Context, a Authority, spuID string) (*Insight, error) {
	var target productFacts
	got, err := s.read(ctx, a, "get_product", map[string]string{"spu_id": spuID}, &target)
	if err != nil {
		return nil, err
	}
	if !target.valid() || target.Category == "" {
		return nil, malformed("get_product")
	}
	if target.Status != "on_sale" {
		return nil, errs.New(404, "NOT_FOUND", "商品不存在或已下架")
	}
	at := got.VerifiedAt
	var similar struct {
		Items []productFacts `json:"items"`
	}
	got, err = s.read(ctx, a, "list_similar_products", map[string]string{"spu_id": spuID}, &similar)
	if err != nil {
		return nil, err
	}
	at = older(at, got.VerifiedAt)
	peers := similar.Items
	for _, peer := range peers {
		if !peer.valid() || peer.SpuID == target.SpuID {
			return nil, malformed("list_similar_products")
		}
	}
	if len(peers) < 2 {
		return nil, nil
	}
	prices := make([]int64, len(peers))
	higher := 0
	for i, peer := range peers {
		prices[i] = peer.MinPrice
		if peer.Rating > target.Rating {
			higher++
		}
	}
	slices.Sort(prices)
	median := prices[len(prices)/2]
	// 整数向上取整，避免 0.4*100 这类浮点误差把 40% 算成 41%。
	top := max(1, ((higher+1)*100+len(peers))/(len(peers)+1))
	rated := "评分低于同类一半以上"
	if top <= 50 {
		rated = fmt.Sprintf("评分排同类前 %d%%", top)
	}
	diff := target.MinPrice - median
	headline := "和同类中位价持平，" + rated
	if diff < 0 {
		headline = "比同类中位价低 " + yuan(-diff) + "，" + rated
	} else if diff > 0 {
		headline = "比同类中位价高 " + yuan(diff) + "，" + rated
	}
	tone := "neutral"
	if diff < 0 && top <= 50 {
		tone = "positive"
	} else if diff >= 0 && top > 50 {
		tone = "attention"
	}
	v := &Insight{
		Headline: headline,
		Detail:   fmt.Sprintf("同类「%s」在售 %d 件，中位价 %s。这件 %s 起，评分 %.1f。", target.Category, len(peers)+1, yuan(median), yuan(target.MinPrice), target.Rating),
		Tone:     tone,
		Sources:  []string{"平台实时价格", fmt.Sprintf("同类在售 %d 件", len(peers)+1), grouped(target.ReviewCount) + " 条评价"},
		Ask:      InsightAsk{Label: "贵在哪、值不值", Prompt: "「" + target.Title + "」和同类比贵在哪？值得买吗？"},
	}
	// 对比表：价位在 0.5–2 倍之间的同类，先有实拍图、再按评分取两件；表格与推荐由平台对比工具给出。
	near := []productFacts{}
	for _, peer := range peers {
		if 2*peer.MinPrice >= target.MinPrice && peer.MinPrice <= 2*target.MinPrice {
			near = append(near, peer)
		}
	}
	if len(near) > 0 {
		slices.SortStableFunc(near, func(x, y productFacts) int {
			if x.HasPhoto != y.HasPhoto {
				if x.HasPhoto {
					return -1
				}
				return 1
			}
			return compareFloat(y.score(), x.score())
		})
		ids := []string{target.SpuID}
		for _, peer := range near[:min(2, len(near))] {
			ids = append(ids, peer.SpuID)
		}
		got, err = s.read(ctx, a, "compare_products", map[string][]string{"spu_ids": ids}, nil)
		if err != nil {
			return nil, err
		}
		if len(got.Card) == 0 {
			return nil, malformed("compare_products")
		}
		var card map[string]json.RawMessage
		if err := json.Unmarshal(got.Card, &card); err != nil {
			return nil, err
		}
		title, err := json.Marshal("和同类「" + target.Category + "」比一比")
		if err != nil {
			return nil, err
		}
		card["title"] = title
		if v.Card, err = json.Marshal(card); err != nil {
			return nil, err
		}
		at = older(at, got.VerifiedAt)
	}
	v.VerifiedAt = at
	return v, nil
}

func compareFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

type PriceBreakdown struct {
	ItemsCents            int64 `json:"items_cents"`
	ShopDiscountCents     int64 `json:"shop_discount_cents"`
	PlatformDiscountCents int64 `json:"platform_discount_cents"`
	ShippingCents         int64 `json:"shipping_cents"`
	PayableCents          int64 `json:"payable_cents"`
}

// savings 是“相对原价省下的钱”：店铺优惠 + 平台优惠 − 运费。
func (b PriceBreakdown) savings() int64 {
	return b.ShopDiscountCents + b.PlatformDiscountCents - b.ShippingCents
}

type savingsStep struct {
	Kind       string `json:"kind"`
	TemplateID string `json:"template_id,omitempty"`
	SkuID      string `json:"sku_id,omitempty"`
	ProductID  string `json:"product_id,omitempty"`
	Label      string `json:"label"`
	Detail     string `json:"detail"`
	Image      string `json:"image,omitempty"`
	PriceCents int64  `json:"price_cents,omitempty"`
	GainCents  int64  `json:"gain_cents"`
}
type SavingsCard struct {
	Kind       string         `json:"kind"`
	Title      string         `json:"title"`
	Source     string         `json:"source"`
	VerifiedAt time.Time      `json:"verified_at"`
	Before     PriceBreakdown `json:"before"`
	After      PriceBreakdown `json:"after"`
	Steps      []savingsStep  `json:"steps"`
	selected   int
}
type quoteItem struct {
	SkuID    string `json:"sku_id"`
	Quantity int64  `json:"quantity"`
}
type couponFacts struct {
	TemplateID     string `json:"template_id"`
	Title          string `json:"title"`
	Issuer         string `json:"issuer"`
	ShopID         string `json:"shop_id"`
	ShopName       string `json:"shop_name"`
	ThresholdCents int64  `json:"threshold_cents"`
}

// savingsPlan 实现凑单与用券方案：先按顺序试算领取每张能用上的券，再为差一点满减的店铺挑一件最便宜的凑单品。
// 每一步的“多省”是相邻两次平台试算的优惠差，合计等于前后对比；没有更省的方案时返回 nil。
func (s *Service) savingsPlan(ctx context.Context, a Authority) (*SavingsCard, error) {
	var cart struct {
		Items []struct {
			SkuID      string `json:"sku_id"`
			SpuID      string `json:"spu_id"`
			ShopID     string `json:"shop_id"`
			PriceCents int64  `json:"price_cents"`
			Quantity   int64  `json:"quantity"`
			Selected   bool   `json:"selected"`
		} `json:"items"`
	}
	got, err := s.read(ctx, a, "view_cart", map[string]any{}, &cart)
	if err != nil {
		return nil, err
	}
	at := got.VerifiedAt
	selected := []quoteItem{}
	shopOf := map[string]string{}
	priceOf := map[string]int64{}
	inCart := map[string]bool{}
	shops := []string{}
	for _, line := range cart.Items {
		if line.SkuID == "" || line.SpuID == "" || line.ShopID == "" || line.PriceCents <= 0 || line.Quantity <= 0 {
			return nil, malformed("view_cart")
		}
		inCart[line.SpuID] = true
		if !line.Selected {
			continue
		}
		selected = append(selected, quoteItem{line.SkuID, line.Quantity})
		shopOf[line.SkuID] = line.ShopID
		priceOf[line.SkuID] = line.PriceCents
		if !slices.Contains(shops, line.ShopID) {
			shops = append(shops, line.ShopID)
		}
	}
	if len(selected) == 0 {
		return nil, nil
	}
	quote := func(items []quoteItem, templates []string) (PriceBreakdown, error) {
		var out struct {
			Price *PriceBreakdown `json:"price"`
		}
		got, err := s.read(ctx, a, "quote_price", map[string]any{"items": items, "template_ids": templates}, &out)
		if err != nil {
			return PriceBreakdown{}, err
		}
		if out.Price == nil || out.Price.ItemsCents <= 0 || out.Price.PayableCents < 0 {
			return PriceBreakdown{}, malformed("quote_price")
		}
		at = older(at, got.VerifiedAt)
		return *out.Price, nil
	}
	before, err := quote(selected, []string{})
	if err != nil {
		return nil, err
	}
	var coupons struct {
		Claimable []couponFacts `json:"claimable"`
		Owned     []couponFacts `json:"owned"`
	}
	got, err = s.read(ctx, a, "list_coupons", map[string]any{"shop_ids": shops}, &coupons)
	if err != nil {
		return nil, err
	}
	at = older(at, got.VerifiedAt)
	claims := []string{}
	byTemplate := map[string]couponFacts{}
	for _, c := range append(slices.Clone(coupons.Owned), coupons.Claimable...) {
		if c.TemplateID == "" || c.Title == "" || (c.Issuer != "platform" && c.Issuer != "shop") || (c.Issuer == "shop" && c.ShopID == "") {
			return nil, malformed("list_coupons")
		}
		byTemplate[c.TemplateID] = c
	}
	for _, c := range coupons.Claimable {
		if c.Issuer == "platform" || slices.Contains(shops, c.ShopID) {
			claims = append(claims, c.TemplateID)
		}
	}
	steps := []savingsStep{}
	current := before
	for i, id := range claims {
		next, err := quote(selected, claims[:i+1])
		if err != nil {
			return nil, err
		}
		c := byTemplate[id]
		detail := c.ShopName
		if c.Issuer == "platform" {
			detail = "平台券"
		}
		steps = append(steps, savingsStep{Kind: "claim", TemplateID: id, Label: "领取「" + c.Title + "」", Detail: detail, GainCents: next.savings() - current.savings()})
		current = next
	}
	held := map[string]bool{}
	for _, c := range coupons.Owned {
		held[c.TemplateID] = true
	}
	for _, id := range claims {
		held[id] = true
	}
	items := selected
	enabling := map[string]bool{}
	for _, shop := range shops {
		var amount int64
		for _, item := range items {
			if shopOf[item.SkuID] == shop {
				amount += priceOf[item.SkuID] * item.Quantity
			}
		}
		var target *couponFacts
		for id := range held {
			c := byTemplate[id]
			if c.Issuer == "shop" && c.ShopID == shop && amount < c.ThresholdCents && (target == nil || c.ThresholdCents < target.ThresholdCents || (c.ThresholdCents == target.ThresholdCents && c.TemplateID < target.TemplateID)) {
				target = &c
			}
		}
		if target == nil {
			continue
		}
		gap := target.ThresholdCents - amount
		exclude := []string{}
		for spu := range inCart {
			exclude = append(exclude, spu)
		}
		slices.Sort(exclude)
		var fillers struct {
			Items []struct {
				SkuID      string `json:"sku_id"`
				SpuID      string `json:"spu_id"`
				Title      string `json:"title"`
				SpecLabel  string `json:"spec_label"`
				Image      string `json:"image"`
				PriceCents int64  `json:"price_cents"`
			} `json:"items"`
		}
		got, err = s.read(ctx, a, "find_add_on_items", map[string]any{"shop_id": shop, "min_price_cents": gap, "exclude_spu_ids": exclude}, &fillers)
		if err != nil {
			return nil, err
		}
		at = older(at, got.VerifiedAt)
		if len(fillers.Items) == 0 {
			continue
		}
		f := fillers.Items[0]
		if f.SkuID == "" || f.SpuID == "" || f.Title == "" || f.PriceCents < gap || inCart[f.SpuID] {
			return nil, malformed("find_add_on_items")
		}
		nextItems := append(slices.Clone(items), quoteItem{f.SkuID, 1})
		next, err := quote(nextItems, claims)
		if err != nil {
			return nil, err
		}
		gain := next.savings() - current.savings()
		if gain <= 0 {
			continue
		}
		enabling[target.TemplateID] = true
		shopOf[f.SkuID] = shop
		priceOf[f.SkuID] = f.PriceCents
		inCart[f.SpuID] = true
		steps = append(steps, savingsStep{Kind: "add", SkuID: f.SkuID, ProductID: f.SpuID, Label: f.Title, Detail: f.SpecLabel + " · 凑满「" + target.Title + "」", Image: f.Image, PriceCents: f.PriceCents, GainCents: gain})
		items = nextItems
		current = next
	}
	if current.savings() <= before.savings() {
		return nil, nil
	}
	kept := []savingsStep{}
	for _, step := range steps {
		if step.Kind == "add" || step.GainCents > 0 || enabling[step.TemplateID] {
			kept = append(kept, step)
		}
	}
	return &SavingsCard{Kind: "savings", Title: "凑单与用券方案", Source: "平台价格试算", VerifiedAt: at, Before: before, After: current, Steps: kept, selected: len(selected)}, nil
}

func (s *Service) cartInsight(ctx context.Context, a Authority) (*Insight, error) {
	plan, err := s.savingsPlan(ctx, a)
	if err != nil || plan == nil {
		return nil, err
	}
	var claimGain, addGain int64
	claims := 0
	for _, step := range plan.Steps {
		if step.Kind == "claim" {
			claimGain += step.GainCents
			claims++
		} else {
			addGain += step.GainCents
		}
	}
	extra := plan.After.ItemsCents - plan.Before.ItemsCents
	total := plan.After.savings() - plan.Before.savings()
	v := &Insight{
		Headline:   fmt.Sprintf("领 %d 张券，能多省 %s", claims, yuan(total)),
		Detail:     "不用多买，领了结算时自动使用。",
		Tone:       "positive",
		Sources:    []string{"平台价格试算", fmt.Sprintf("已选 %d 种商品", plan.selected)},
		VerifiedAt: plan.VerifiedAt,
		Ask:        InsightAsk{Label: "还有更省的吗", Prompt: "帮我凑单省钱：看看购物车怎么搭配用券最划算"},
	}
	if extra > 0 {
		v.Headline = "再加 " + yuan(extra) + "，一共能多省 " + yuan(total)
		v.Detail = ""
		if claimGain > 0 {
			v.Detail = "领券直接省 " + yuan(claimGain) + "，"
		}
		v.Detail += "凑单再省 " + yuan(addGain) + "，凑单品实际只多花 " + yuan(extra-addGain) + "。"
	}
	if v.Card, err = json.Marshal(plan); err != nil {
		return nil, err
	}
	return v, nil
}

type orderFacts struct {
	OrderNo  string     `json:"order_no"`
	Status   string     `json:"status"`
	ShopName string     `json:"shop_name"`
	PaidAt   *time.Time `json:"paid_at"`
	Items    []struct {
		OrderItemID string `json:"order_item_id"`
		Title       string `json:"title"`
		Image       string `json:"image"`
	} `json:"items"`
}

// orderInsight：已付款看发货等待时长，已发货看物流停滞（48 小时），已完成找第一件还能申请售后的商品；只能查本人订单（由平台工具按身份过滤）。
func (s *Service) orderInsight(ctx context.Context, a Authority, orderNo string) (*Insight, error) {
	var o orderFacts
	got, err := s.read(ctx, a, "get_order", map[string]string{"order_no": orderNo}, &o)
	if err != nil {
		return nil, err
	}
	if o.OrderNo != orderNo || o.Status == "" || len(o.Items) == 0 {
		return nil, malformed("get_order")
	}
	at := got.VerifiedAt
	switch o.Status {
	case "paid":
		if o.PaidAt == nil || o.ShopName == "" {
			return nil, malformed("get_order")
		}
		hours := floorHours(time.Since(*o.PaidAt))
		v := &Insight{
			Headline:   fmt.Sprintf("付款 %d 小时，商家正在备货", hours),
			Detail:     "一般 48 小时内发货，发货后这里会显示物流轨迹。",
			Tone:       "neutral",
			Sources:    []string{"订单状态", o.ShopName},
			VerifiedAt: at,
			Ask:        InsightAsk{Label: "要不要催商家", Prompt: "订单 " + orderNo + " 还没发货，要不要催一下商家？"},
		}
		if hours < 1 {
			v.Headline = "付款不到 1 小时，商家正在备货"
		}
		if hours >= 24 {
			v.Headline = fmt.Sprintf("付款 %d 小时了，商家还没发货", hours)
			v.Detail = "可以提醒商家尽快发货，每天能提醒一次。"
			v.Tone = "attention"
		}
		return v, nil
	case "shipped":
		got, err := s.read(ctx, a, "get_tracking", map[string]string{"order_no": orderNo}, nil)
		if err != nil {
			return nil, err
		}
		var card struct {
			Carrier    string `json:"carrier"`
			Status     string `json:"status"`
			QuietHours *int64 `json:"quiet_hours"`
			Events     []struct {
				Description string `json:"description"`
			} `json:"events"`
		}
		if len(got.Card) == 0 {
			return nil, malformed("get_tracking")
		}
		if err := json.Unmarshal(got.Card, &card); err != nil {
			return nil, errors.Join(malformed("get_tracking"), err)
		}
		if card.Carrier == "" || card.Status == "" || card.QuietHours == nil || len(card.Events) == 0 {
			return nil, malformed("get_tracking")
		}
		quiet := *card.QuietHours
		v := &Insight{
			Headline:   card.Status + " · " + strconv.FormatInt(quiet, 10) + " 小时前更新",
			Detail:     card.Events[0].Description,
			Tone:       "neutral",
			Sources:    []string{card.Carrier + " 物流轨迹"},
			VerifiedAt: older(at, got.VerifiedAt),
			Ask:        InsightAsk{Label: "物流有问题？", Prompt: "订单 " + orderNo + " 的物流有问题，帮我看看现在到哪了、要不要催一下？"},
			Card:       got.Card,
		}
		if quiet < 1 {
			v.Headline = card.Status + " · 刚刚更新"
		}
		if quiet >= 48 {
			v.Headline = fmt.Sprintf("物流 %d 天没有更新了", quiet/24)
			v.Detail = "可以让助手帮你设一个物流跟进提醒，有变化时第一时间告诉你。"
			v.Tone = "attention"
			v.Ask.Label = "帮我盯着物流"
		}
		return v, nil
	case "completed":
		for _, item := range o.Items {
			got, err := s.read(ctx, a, "check_aftersale_eligibility", map[string]string{"order_item_id": item.OrderItemID}, nil)
			if err != nil {
				return nil, err
			}
			var card struct {
				Item struct {
					Title string `json:"title"`
				} `json:"item"`
				MaxRefund *int64    `json:"max_refund_cents"`
				Types     []string  `json:"types"`
				Deadline  time.Time `json:"deadline"`
			}
			if len(got.Card) == 0 {
				return nil, malformed("check_aftersale_eligibility")
			}
			if err := json.Unmarshal(got.Card, &card); err != nil {
				return nil, errors.Join(malformed("check_aftersale_eligibility"), err)
			}
			if card.Item.Title == "" || card.MaxRefund == nil || card.Deadline.IsZero() {
				return nil, malformed("check_aftersale_eligibility")
			}
			// 平台规则：有进行中售后或已退完时 types 为空；过了售后期不再提示。
			if len(card.Types) == 0 || *card.MaxRefund <= 0 || !card.Deadline.After(time.Now()) {
				continue
			}
			return &Insight{
				Headline:   "「" + card.Item.Title + "」还能退 " + yuan(*card.MaxRefund),
				Detail:     "售后期到 " + card.Deadline.In(cst).Format("1月2日") + "，有问题可以随时申请。",
				Tone:       "neutral",
				Sources:    []string{"平台售后规则", "订单实付金额"},
				VerifiedAt: older(at, got.VerifiedAt),
				Ask:        InsightAsk{Label: "帮我申请售后", Prompt: "订单 " + orderNo + " 的「" + card.Item.Title + "」有问题，帮我申请售后"},
				Card:       got.Card,
			}, nil
		}
		return nil, nil
	}
	return nil, nil
}

// merchantKinds 是商家页面与提示类别的对应；工作台按发货、售后、补货、周转慢的顺序汇总。
var merchantKinds = map[string][]string{
	"dashboard": {"list_shipping_deadlines", "list_aftersale_deadlines", "list_low_stock", "list_slow_movers"},
	"orders":    {"list_shipping_deadlines"},
	"aftersale": {"list_aftersale_deadlines"},
	"inventory": {"list_low_stock"},
	"products":  {"list_slow_movers"},
}

type MerchantInsightPage struct {
	Items       []Insight `json:"items"`
	Unavailable []string  `json:"unavailable,omitempty"`
}

// MerchantInsights 实现 M-AG-07。工作台某类数据不可用时，保留其他类别及不可用标记。
func (s *Service) MerchantInsights(ctx context.Context, p Principal, credential, page string) (MerchantInsightPage, error) {
	var out MerchantInsightPage
	if err := p.Validate(); err != nil {
		return out, err
	}
	if p.Role != "merchant" || p.Act != "user" {
		return out, errs.PermissionDenied
	}
	if credential == "" {
		return out, errs.Unauthenticated
	}
	names, ok := merchantKinds[page]
	if !ok {
		return out, errs.Invalid("page 只能是 dashboard、orders、aftersale、inventory 或 products")
	}
	a := Authority{Principal: p, Token: credential}
	out.Items = []Insight{}
	type readResult struct {
		kind string
		got  ToolResult
		data merchantSummary
		err  error
	}
	results := make([]readResult, len(names))
	deadline, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	var reads sync.WaitGroup
	for i, name := range names {
		t, _ := lookupTool("merchant", name)
		if !p.Has(t.Scope) {
			continue
		}
		reads.Go(func() {
			r := &results[i]
			r.kind = t.CardKind
			r.got, r.err = s.read(deadline, a, name, map[string]any{}, &r.data)
		})
	}
	reads.Wait()
	now := time.Now()
	for i, r := range results {
		if r.err != nil {
			e, business := errs.As(r.err)
			if page == "dashboard" && ctx.Err() == nil && (!business || e.Status >= 500) {
				out.Unavailable = append(out.Unavailable, r.kind)
				continue
			}
			return out, degrade(r.err)
		}
		if len(r.got.Card) == 0 {
			continue
		}
		v, err := merchantInsight(names[i], r.got, r.data, now)
		if err != nil {
			return out, degrade(err)
		}
		out.Items = append(out.Items, v)
	}
	return out, nil
}

// merchantSummary 是四个商家规则工具 data 中的汇总数（只列当前类别需要的那个）。
type merchantSummary struct {
	Overdue         *int64 `json:"overdue"`
	SoldOut         *int64 `json:"sold_out"`
	StockValueCents *int64 `json:"stock_value_cents"`
}

func merchantInsight(name string, got ToolResult, data merchantSummary, now time.Time) (Insight, error) {
	v := Insight{VerifiedAt: got.VerifiedAt, Card: got.Card, Tone: "attention"}
	switch name {
	case "list_shipping_deadlines":
		var card struct {
			Total int64 `json:"total"`
			Items []struct {
				Deadline time.Time `json:"deadline"`
			} `json:"items"`
		}
		if err := json.Unmarshal(got.Card, &card); err != nil || data.Overdue == nil || card.Total <= 0 || len(card.Items) == 0 || card.Items[0].Deadline.IsZero() {
			return v, errors.Join(malformed(name), err)
		}
		left := floorHours(card.Items[0].Deadline.Sub(now))
		v.Headline = fmt.Sprintf("%d 笔订单 12 小时内要发货", card.Total)
		v.Detail = fmt.Sprintf("最急的一笔还剩 %d 小时。超时发货会影响店铺评分。", left)
		if left < 1 {
			v.Detail = "最急的一笔不到 1 小时。超时发货会影响店铺评分。"
		}
		if *data.Overdue > 0 {
			v.Headline = fmt.Sprintf("%d 笔订单已经超过发货时限", *data.Overdue)
			lateHours := floorHours(now.Sub(card.Items[0].Deadline))
			v.Detail = fmt.Sprintf("超时最久的一笔已超过 %d 小时。超时发货会影响店铺评分。", lateHours)
			if lateHours < 1 {
				v.Detail = "超时最久的一笔还不到 1 小时。超时发货会影响店铺评分。"
			}
		}
		v.Sources = []string{"订单状态", "付款后 48 小时内发货"}
		v.Ask = InsightAsk{Label: "先发哪几单", Prompt: "哪些订单快到发货时限了，先发哪几单？"}
		v.Link = &InsightLink{Label: "去发货", To: "/orders?status=paid&overdue=1"}
	case "list_aftersale_deadlines":
		var card struct {
			Total int64 `json:"total"`
			Items []struct {
				Title       string    `json:"title"`
				Type        string    `json:"type"`
				Stage       string    `json:"stage"`
				AmountCents int64     `json:"amount_cents"`
				Deadline    time.Time `json:"deadline"`
				OnExpire    string    `json:"on_expire"`
			} `json:"items"`
		}
		if err := json.Unmarshal(got.Card, &card); err != nil || card.Total <= 0 || len(card.Items) == 0 || card.Items[0].Title == "" || card.Items[0].Deadline.IsZero() {
			return v, errors.Join(malformed(name), err)
		}
		first := card.Items[0]
		left := floorHours(first.Deadline.Sub(now))
		when := fmt.Sprintf("还剩 %d 小时", left)
		if left < 0 {
			when = fmt.Sprintf("已超过处理时限 %d 小时", max(1, -left))
		} else if left < 1 {
			when = "不到 1 小时就到期"
		}
		what := "买家已寄回，等你确认收货"
		if first.Stage != "returned" {
			kind := "退货退款"
			if first.Type == "refund_only" {
				kind = "仅退款"
			}
			what = kind + "申请 ¥" + fmt.Sprintf("%d.%02d", first.AmountCents/100, first.AmountCents%100)
		}
		expire := ""
		if first.OnExpire != "" {
			expire = "，" + first.OnExpire
		}
		v.Headline = fmt.Sprintf("%d 个售后 12 小时内要处理", card.Total)
		v.Detail = "最急的是「" + first.Title + "」：" + what + "，" + when + expire + "。"
		v.Sources = []string{"售后状态", "平台超时规则"}
		v.Ask = InsightAsk{Label: "先处理哪几个", Prompt: "哪些售后快到处理时限了，先处理哪几个？"}
		v.Link = &InsightLink{Label: "去处理", To: "/aftersale"}
	case "list_low_stock":
		var card struct {
			Total int64 `json:"total"`
			Items []struct {
				Title      string  `json:"title"`
				SpecLabel  string  `json:"spec_label"`
				DailySales float64 `json:"daily_sales"`
			} `json:"items"`
		}
		if err := json.Unmarshal(got.Card, &card); err != nil || data.SoldOut == nil || card.Total <= 0 || len(card.Items) == 0 || card.Items[0].Title == "" {
			return v, errors.Join(malformed(name), err)
		}
		top := card.Items[0]
		v.Headline = fmt.Sprintf("%d 个规格需要补货", card.Total)
		if soldOut := *data.SoldOut; soldOut > 0 {
			v.Headline = fmt.Sprintf("%d 个规格已售罄", soldOut)
			if low := card.Total - soldOut; low > 0 {
				v.Headline += fmt.Sprintf("，另有 %d 个需要补货", low)
			}
		}
		v.Detail = "优先看「" + top.Title + "」" + top.SpecLabel + "，近 30 天日均确认 " + strconv.FormatFloat(top.DailySales, 'f', -1, 64) + " 件。建议量结合预警线与近期销量估算。"
		v.Sources = []string{"实时库存", "近 30 天普通订单确认件数"}
		v.Ask = InsightAsk{Label: "生成补货单", Prompt: "帮我按销量生成补货单"}
		v.Link = &InsightLink{Label: "去库存", To: "/inventory"}
	case "list_slow_movers":
		var card struct {
			Total int64 `json:"total"`
			Items []struct {
				Title     string `json:"title"`
				CoverDays *int64 `json:"cover_days"`
			} `json:"items"`
		}
		if err := json.Unmarshal(got.Card, &card); err != nil || data.StockValueCents == nil || card.Total <= 0 || len(card.Items) == 0 || card.Items[0].Title == "" {
			return v, errors.Join(malformed(name), err)
		}
		top := card.Items[0]
		pace := "近 30 天没有卖出"
		if top.CoverDays != nil {
			pace = fmt.Sprintf("按近 30 天销量要 %d 天才能卖完", *top.CoverDays)
		}
		v.Tone = "neutral"
		v.Headline = fmt.Sprintf("%d 个商品周转慢，库存货值约 ¥%s", card.Total, grouped((*data.StockValueCents+50)/100))
		v.Detail = "其中货值最高的是「" + top.Title + "」，" + pace + "。货值按当前售价计算。"
		v.Sources = []string{"实时库存", "近 30 天普通订单确认件数"}
		v.Ask = InsightAsk{Label: "怎么清库存", Prompt: "这些滞销商品怎么清库存？"}
		v.Link = &InsightLink{Label: "去商品", To: "/products"}
	}
	return v, nil
}
