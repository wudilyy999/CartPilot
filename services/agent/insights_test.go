package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func factAt(data string, at time.Time) ToolResult {
	return ToolResult{Data: json.RawMessage(data), Source: "测试平台", VerifiedAt: at}
}
func withCard(v ToolResult, c json.RawMessage) ToolResult { v.Card = c; return v }

func (e *env) readArgs(name string) []string {
	e.commerce.mu.Lock()
	defer e.commerce.mu.Unlock()
	out := []string{}
	for _, line := range e.commerce.readLog {
		if strings.HasPrefix(line, name+" ") {
			out = append(out, strings.TrimPrefix(line, name+" "))
		}
	}
	return out
}

func TestBuyerProductInsight(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	old := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Millisecond)
	e.commerce.reads["get_product"] = func(_ Authority, args json.RawMessage) (ToolResult, error) {
		return factAt(`{"spu_id":"P1","title":"真空保温杯","status":"on_sale","category":"保温杯","min_price_cents":9900,"rating":4.8,"review_count":1234,"has_photo":true}`, old), nil
	}
	e.commerce.reads["list_similar_products"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return fact(`{"items":[
			{"spu_id":"P2","title":"B","min_price_cents":12900,"rating":4.5,"review_count":300,"has_photo":true},
			{"spu_id":"P3","title":"C","min_price_cents":8900,"rating":4.9,"review_count":50,"has_photo":false},
			{"spu_id":"P4","title":"D","min_price_cents":30000,"rating":4.7,"review_count":10,"has_photo":true},
			{"spu_id":"P5","title":"E","min_price_cents":4000,"rating":4.0,"review_count":1,"has_photo":true}]}`), nil
	}
	e.commerce.reads["compare_products"] = func(_ Authority, args json.RawMessage) (ToolResult, error) {
		return withCard(fact(`{}`), card("compare", time.Now().UTC(), `,"products":[],"rows":[],"pick":2,"pick_reason":"评分 4.9，这几件里最高"`)), nil
	}
	v, err := e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "product", ProductID: "P1"})
	if err != nil || v == nil {
		t.Fatalf("商品提示 %+v %v", v, err)
	}
	// 中位价：4000、8900、12900、30000 取第 2 个（0 起）= ¥129；评分更高的只有 P3，排名 ceil(2/5) = 前 40%。
	if v.Headline != "比同类中位价低 ¥30，评分排同类前 40%" || v.Tone != "positive" {
		t.Fatalf("headline %q tone %s", v.Headline, v.Tone)
	}
	if v.Detail != "同类「保温杯」在售 5 件，中位价 ¥129。这件 ¥99 起，评分 4.8。" || v.Sources[2] != "1,234 条评价" {
		t.Fatalf("detail %q sources %v", v.Detail, v.Sources)
	}
	if !v.VerifiedAt.Equal(old) {
		t.Fatalf("核对时间取最早的一次工具查询: %v", v.VerifiedAt)
	}
	// 0.5–2 倍价位内的同类：P2（有实拍图）在前、P3 次之；P4 太贵、P5 太便宜不进对比。
	if got := e.readArgs("compare_products"); len(got) != 1 || got[0] != `{"spu_ids":["P1","P2","P3"]}` {
		t.Fatalf("对比参数 %v", got)
	}
	if !strings.Contains(string(v.Card), `"title":"和同类「保温杯」比一比"`) || !strings.Contains(string(v.Card), `"pick":2`) {
		t.Fatalf("对比卡 %s", v.Card)
	}
	for _, a := range e.commerce.authorities {
		if a.Principal.Act != "user" || a.Token != "user-session" {
			t.Fatalf("页面提示以用户本人身份查询: %+v", a)
		}
	}

	// 同类不足两件：不提示，也不调用对比。
	e.commerce.reads["list_similar_products"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return fact(`{"items":[{"spu_id":"P2","title":"B","min_price_cents":12900,"rating":4.5,"review_count":3}]}`), nil
	}
	if v, err := e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "product", ProductID: "P1"}); err != nil || v != nil {
		t.Fatalf("同类不足 %+v %v", v, err)
	}
	if len(e.readArgs("compare_products")) != 1 {
		t.Fatal("同类不足时不应对比")
	}
	// 已下架：404；平台事实过期：503 DEGRADED，页面隐藏提示。
	e.commerce.reads["get_product"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return fact(`{"spu_id":"P1","title":"真空保温杯","status":"off_sale","category":"保温杯","min_price_cents":9900}`), nil
	}
	_, err = e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "product", ProductID: "P1"})
	wantCode(t, err, "NOT_FOUND")
	e.commerce.reads["get_product"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return factAt(`{}`, time.Now().Add(-6*time.Minute)), nil
	}
	_, err = e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "product", ProductID: "P1"})
	wantCode(t, err, "DEGRADED")
	if e2, _ := errs.As(err); e2.Status != 503 {
		t.Fatalf("降级状态码 %d", e2.Status)
	}
	_, err = e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "search"})
	wantCode(t, err, "INVALID_ARGUMENT")
	_, err = e.svc.BuyerInsight(ctx, merchant(1, 2), "user-session", PageContext{Page: "cart"})
	wantCode(t, err, "PERMISSION_DENIED")
}

// fakeQuote 是测试里的平台试算：P1 平台券满 100 减 10；C1 店铺券满 200 减 30；店铺小计不满 99 收 6 元运费。
func fakeQuote(prices map[string]int64) func(Authority, json.RawMessage) (ToolResult, error) {
	return func(_ Authority, args json.RawMessage) (ToolResult, error) {
		var in struct {
			Items []struct {
				SkuID    string `json:"sku_id"`
				Quantity int64  `json:"quantity"`
			} `json:"items"`
			Templates []string `json:"template_ids"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return ToolResult{}, err
		}
		var items int64
		for _, item := range in.Items {
			items += prices[item.SkuID] * item.Quantity
		}
		b := PriceBreakdown{ItemsCents: items}
		for _, id := range in.Templates {
			if id == "P1" && items >= 10000 {
				b.PlatformDiscountCents = 1000
			}
			if id == "C1" && items >= 20000 {
				b.ShopDiscountCents = 3000
			}
		}
		if items < 9900 {
			b.ShippingCents = 600
		}
		b.PayableCents = items - b.ShopDiscountCents - b.PlatformDiscountCents + b.ShippingCents
		return fact(`{"price":` + mustJSON(b) + `}`), nil
	}
}

func TestBuyerCartInsight(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	e.commerce.reads["view_cart"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return fact(`{"items":[
			{"sku_id":"A","spu_id":"PA","shop_id":"S1","price_cents":8000,"quantity":2,"selected":true},
			{"sku_id":"B","spu_id":"PB","shop_id":"S1","price_cents":500,"quantity":1,"selected":false}]}`), nil
	}
	e.commerce.reads["quote_price"] = fakeQuote(map[string]int64{"A": 8000, "F": 4500})
	e.commerce.reads["list_coupons"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return fact(`{"owned":[],"claimable":[
			{"template_id":"P1","title":"满100减10","issuer":"platform","threshold_cents":10000},
			{"template_id":"C1","title":"满200减30","issuer":"shop","shop_id":"S1","shop_name":"山野店","threshold_cents":20000},
			{"template_id":"X9","title":"别家券","issuer":"shop","shop_id":"S9","shop_name":"别家","threshold_cents":100}]}`), nil
	}
	e.commerce.reads["find_add_on_items"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return fact(`{"items":[{"sku_id":"F","spu_id":"PF","title":"杯刷","spec_label":"白色","image":"brush","price_cents":4500}]}`), nil
	}
	v, err := e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "cart"})
	if err != nil || v == nil {
		t.Fatalf("购物车提示 %+v %v", v, err)
	}
	if v.Headline != "再加 ¥45，一共能多省 ¥40" || v.Detail != "领券直接省 ¥10，凑单再省 ¥30，凑单品实际只多花 ¥15。" || v.Tone != "positive" || v.Sources[1] != "已选 1 种商品" {
		t.Fatalf("提示 %+v", v)
	}
	var plan struct {
		Before, After PriceBreakdown
		Steps         []savingsStep
	}
	if err := json.Unmarshal(v.Card, &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Before.ItemsCents != 16000 || plan.After.ItemsCents != 20500 || plan.After.PayableCents != 16500 || len(plan.Steps) != 3 {
		t.Fatalf("方案 %s", v.Card)
	}
	// C1 单独领取时还用不上（多省 0），但它是凑单的目标券，保留在步骤里。
	if plan.Steps[0].TemplateID != "P1" || plan.Steps[0].GainCents != 1000 || plan.Steps[1].TemplateID != "C1" || plan.Steps[1].GainCents != 0 || plan.Steps[1].Detail != "山野店" || plan.Steps[2].SkuID != "F" || plan.Steps[2].GainCents != 3000 || plan.Steps[2].Detail != "白色 · 凑满「满200减30」" {
		t.Fatalf("步骤 %+v", plan.Steps)
	}
	if got := e.readArgs("find_add_on_items"); len(got) != 1 || got[0] != `{"exclude_spu_ids":["PA","PB"],"min_price_cents":4000,"shop_id":"S1"}` {
		t.Fatalf("凑单参数 %v", got)
	}
	if got := e.readArgs("list_coupons"); got[0] != `{"shop_ids":["S1"]}` {
		t.Fatalf("券查询 %v", got)
	}

	// 对话里的 plan_cart_savings 与页面提示同一实现，卡片数字一致。
	e.model.script(reply(call(0, "s", "plan_cart_savings", `{}`), end("tool_calls")), reply(say("按卡片操作即可。"), end("stop")))
	r := e.start(t, p, "怎么买最省", PageContext{Page: "home"})
	e.execute(t, r)
	msgs, err := e.svc.Messages(ctx, p, r.ConversationID)
	if err != nil || len(msgs[1].Cards) != 1 {
		t.Fatalf("对话卡片 %+v %v", msgs, err)
	}
	var stored SavingsCard
	if err := json.Unmarshal(msgs[1].Cards[0], &stored); err != nil || stored.After != plan.After || stored.Before != plan.Before {
		t.Fatalf("对话卡片与页面提示不一致 %s %v", msgs[1].Cards[0], err)
	}

	// 没有勾选的商品：不提示、不试算。
	e.commerce.reads["view_cart"] = func(Authority, json.RawMessage) (ToolResult, error) { return fact(`{"items":[]}`), nil }
	quotes := len(e.readArgs("quote_price"))
	if v, err := e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "cart"}); err != nil || v != nil || len(e.readArgs("quote_price")) != quotes {
		t.Fatalf("空购物车 %+v %v", v, err)
	}
}

func TestBuyerOrderInsight(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	paid := time.Now().UTC().Add(-30*time.Hour - 10*time.Minute)
	status := "paid"
	e.commerce.reads["get_order"] = func(_ Authority, args json.RawMessage) (ToolResult, error) {
		if !strings.Contains(string(args), "O100") {
			return ToolResult{}, errs.NotFound
		}
		return fact(`{"order_no":"O100","status":"` + status + `","shop_name":"山野店","paid_at":` + mustJSON(paid) + `,"items":[{"order_item_id":"I1","title":"杯刷"},{"order_item_id":"I2","title":"收纳箱"}]}`), nil
	}
	v, err := e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "order", OrderNo: "O100"})
	if err != nil || v.Headline != "付款 30 小时了，商家还没发货" || v.Tone != "attention" || v.Card != nil {
		t.Fatalf("待发货 %+v %v", v, err)
	}
	_, err = e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "order", OrderNo: "O999"})
	wantCode(t, err, "NOT_FOUND")

	status = "shipped"
	e.commerce.reads["get_tracking"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return withCard(fact(`{}`), card("tracking", time.Now().UTC(), `,"order_no":"O100","carrier":"顺丰速运","status":"运输中","quiet_hours":50,"events":[{"description":"到达杭州转运中心"}]`)), nil
	}
	v, err = e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "order", OrderNo: "O100"})
	if err != nil || v.Headline != "物流 2 天没有更新了" || v.Ask.Label != "帮我盯着物流" || v.Sources[0] != "顺丰速运 物流轨迹" || !strings.Contains(string(v.Card), "quiet_hours") {
		t.Fatalf("物流停滞 %+v %v", v, err)
	}

	status = "completed"
	deadline := time.Date(2099, 3, 5, 15, 0, 0, 0, time.UTC)
	e.commerce.reads["check_aftersale_eligibility"] = func(_ Authority, args json.RawMessage) (ToolResult, error) {
		if strings.Contains(string(args), "I1") {
			return withCard(fact(`{}`), card("aftersale_quote", time.Now().UTC(), `,"item":{"title":"杯刷"},"max_refund_cents":0,"types":[],"deadline":"2099-03-05T15:00:00Z"`)), nil
		}
		return withCard(fact(`{}`), card("aftersale_quote", time.Now().UTC(), `,"order_no":"O100","item":{"title":"收纳箱"},"paid_cents":5900,"refunded_cents":0,"max_refund_cents":5900,"types":["refund_only","return_refund"],"deadline":`+mustJSON(deadline))), nil
	}
	v, err = e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "order", OrderNo: "O100"})
	if err != nil || v.Headline != "「收纳箱」还能退 ¥59" || v.Detail != "售后期到 3月5日，有问题可以随时申请。" || !strings.Contains(string(v.Card), "max_refund_cents") {
		t.Fatalf("可退金额 %+v %v", v, err)
	}

	status = "closed"
	if v, err := e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "order", OrderNo: "O100"}); err != nil || v != nil {
		t.Fatalf("其他状态不提示 %+v %v", v, err)
	}
	e.commerce.reads["get_order"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return ToolResult{}, errs.New(500, "INTERNAL", "订单服务异常")
	}
	_, err = e.svc.BuyerInsight(ctx, p, "user-session", PageContext{Page: "order", OrderNo: "O100"})
	wantCode(t, err, "DEGRADED")
}

func TestMerchantInsights(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	m := merchant(10, 100)
	now := time.Now().UTC()
	e.commerce.reads["list_shipping_deadlines"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return withCard(fact(`{"overdue":1}`), card("ship_deadline", now, `,"total":3,"items":[{"order_no":"O1","deadline":`+mustJSON(now.Add(-150*time.Minute))+`}]`)), nil
	}
	e.commerce.reads["list_aftersale_deadlines"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return withCard(fact(`{}`), card("aftersale_deadline", now, `,"total":2,"items":[{"as_no":"A1","title":"收纳箱 · 10L","type":"refund_only","stage":"requested","amount_cents":5900,"deadline":`+mustJSON(now.Add(330*time.Minute))+`,"on_expire":"到期自动同意并退款"}]`)), nil
	}
	e.commerce.reads["list_low_stock"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return withCard(fact(`{"sold_out":1}`), card("restock", now, `,"total":3,"items":[{"title":"收纳箱","spec_label":"20L","daily_sales":2.5}]`)), nil
	}
	e.commerce.reads["list_slow_movers"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return withCard(fact(`{"stock_value_cents":1234567}`), card("slow_movers", now, `,"total":4,"items":[{"title":"登山杖","cover_days":null}]`)), nil
	}
	page, err := e.svc.MerchantInsights(ctx, m, "staff-session", "dashboard")
	items := page.Items
	if err != nil || len(items) != 4 {
		t.Fatalf("工作台 %+v %v", items, err)
	}
	want := []string{"1 笔订单已经超过发货时限", "2 个售后 12 小时内要处理", "1 个规格已售罄，另有 2 个需要补货", "4 个商品周转慢，库存货值约 ¥12,346"}
	for i, w := range want {
		if items[i].Headline != w {
			t.Fatalf("第 %d 条 %q 期望 %q", i, items[i].Headline, w)
		}
	}
	if items[0].Detail != "超时最久的一笔已超过 2 小时。超时发货会影响店铺评分。" || items[1].Detail != "最急的是「收纳箱 · 10L」：仅退款申请 ¥59.00，还剩 5 小时，到期自动同意并退款。" || items[2].Detail != "优先看「收纳箱」20L，近 30 天日均确认 2.5 件。建议量结合预警线与近期销量估算。" || items[3].Detail != "其中货值最高的是「登山杖」，近 30 天没有卖出。货值按当前售价计算。" {
		t.Fatalf("细节 %+v", items)
	}
	if items[0].Link.To != "/orders?status=paid&overdue=1" || items[3].Tone != "neutral" || items[0].Tone != "attention" {
		t.Fatalf("链接与语气 %+v", items)
	}
	b, err := json.Marshal(map[string]any{"items": items})
	if err != nil || !strings.Contains(string(b), `"ask":{"label":"先发哪几单"`) {
		t.Fatalf("JSON %s %v", b, err)
	}

	// 无库存查看权限：补货类不返回，也不调用该工具；页面只取本类。
	before := len(e.readArgs("list_low_stock"))
	page, err = e.svc.MerchantInsights(ctx, without(m, "inventory.read"), "staff-session", "dashboard")
	items = page.Items
	if err != nil || len(items) != 3 || len(e.readArgs("list_low_stock")) != before {
		t.Fatalf("无库存权限 %d %v", len(items), err)
	}
	page, err = e.svc.MerchantInsights(ctx, m, "staff-session", "orders")
	items = page.Items
	if err != nil || len(items) != 1 || items[0].Sources[1] != "付款后 48 小时内发货" {
		t.Fatalf("订单页 %+v %v", items, err)
	}
	// 平台规则没有命中项（不返回卡片）时不提示。
	e.commerce.reads["list_slow_movers"] = func(Authority, json.RawMessage) (ToolResult, error) { return fact(`{"stock_value_cents":0}`), nil }
	page, err = e.svc.MerchantInsights(ctx, m, "staff-session", "products")
	items = page.Items
	if err != nil || len(items) != 0 {
		t.Fatalf("无命中 %+v %v", items, err)
	}
	// 卡片类型不属于该工具：视为平台异常，降级。
	e.commerce.reads["list_low_stock"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return withCard(fact(`{"sold_out":0}`), card("slow_movers", now, `,"total":1,"items":[{"title":"x"}]`)), nil
	}
	_, err = e.svc.MerchantInsights(ctx, m, "staff-session", "inventory")
	wantCode(t, err, "DEGRADED")
	page, err = e.svc.MerchantInsights(ctx, m, "staff-session", "dashboard")
	if err != nil || len(page.Items) != 2 || !slices.Equal(page.Unavailable, []string{"restock"}) {
		t.Fatalf("库存查询失败时应保留发货和售后：%+v / %v", page, err)
	}
	_, err = e.svc.MerchantInsights(ctx, m, "staff-session", "settings")
	wantCode(t, err, "INVALID_ARGUMENT")
	_, err = e.svc.MerchantInsights(ctx, buyer(1), "s", "dashboard")
	wantCode(t, err, "PERMISSION_DENIED")
	_, err = e.svc.MerchantInsights(ctx, without(m, "assistant.use"), "s", "dashboard")
	wantCode(t, err, "PERMISSION_DENIED")
}
