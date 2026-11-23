package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	llm "github.com/Zesadv7/voyacart-agent/services/llm-gateway"
)

// Schema 仅支持本注册表使用的 JSON Schema 子集；注册表不接收任意外部 Schema。
type Schema struct {
	Type                 string            `json:"type"`
	Properties           map[string]Schema `json:"properties,omitempty"`
	Required             []string          `json:"required,omitempty"`
	AdditionalProperties bool              `json:"additionalProperties"`
	Items                *Schema           `json:"items,omitempty"`
	Enum                 []string          `json:"enum,omitempty"`
	Minimum              int64             `json:"minimum,omitempty"`
	Maximum              int64             `json:"maximum,omitempty"`
	MaxLength            int               `json:"maxLength,omitempty"`
	MinItems             int               `json:"minItems,omitempty"`
	MaxItems             int               `json:"maxItems,omitempty"`
}

func (s Schema) check(v any, path string) error {
	fail := func() error { return errs.Invalid("工具参数不合法: " + path) }
	switch s.Type {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return fail()
		}
		for _, k := range s.Required {
			if _, ok := m[k]; !ok {
				return fail()
			}
		}
		for k, v := range m {
			p, ok := s.Properties[k]
			if !ok {
				return fail()
			}
			if err := p.check(v, path+"."+k); err != nil {
				return err
			}
		}
	case "string":
		x, ok := v.(string)
		if !ok || utf8.RuneCountInString(x) > s.MaxLength || x == "" {
			return fail()
		}
		if len(s.Enum) > 0 {
			found := false
			for _, e := range s.Enum {
				if x == e {
					found = true
				}
			}
			if !found {
				return fail()
			}
		}
	case "integer":
		x, ok := v.(json.Number)
		if !ok {
			return fail()
		}
		n, err := x.Int64()
		if err != nil || n < s.Minimum || n > s.Maximum {
			return fail()
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fail()
		}
	case "array":
		x, ok := v.([]any)
		if !ok || len(x) < s.MinItems || len(x) > s.MaxItems {
			return fail()
		}
		for i, v := range x {
			if err := s.Items.check(v, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("agent: 未支持的内部 Schema 类型 %s", s.Type)
	}
	return nil
}
func (s Schema) Validate(raw json.RawMessage) (map[string]any, error) {
	if len(raw) > 32*1024 {
		return nil, errs.Invalid("工具参数过大")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, errs.Invalid("工具参数不是 JSON")
	}
	var tail any
	if err := d.Decode(&tail); err != io.EOF {
		return nil, errs.Invalid("工具参数包含多个 JSON 值")
	}
	if err := s.check(v, "args"); err != nil {
		return nil, err
	}
	return v.(map[string]any), nil
}

type Definition struct {
	Name, Description, Role, Scope, Kind, CardKind string
	Schema                                         Schema
}

func object(properties map[string]Schema, required ...string) Schema {
	return Schema{Type: "object", Properties: properties, Required: required}
}
func array(item Schema, min, max int) Schema {
	return Schema{Type: "array", Items: &item, MinItems: min, MaxItems: max}
}
func stringField(max int) Schema     { return Schema{Type: "string", MaxLength: max} }
func intField(min, max int64) Schema { return Schema{Type: "integer", Minimum: min, Maximum: max} }

// 工具路径和权限是编译期白名单。不存在支付、下单、退款执行或代发货工具。
func Registry() []Definition {
	id := stringField(64)
	quantity := intField(1, 999)
	items := array(object(map[string]Schema{"sku_id": id, "quantity": quantity}, "sku_id", "quantity"), 1, 120)
	defs := []Definition{
		{"search_products", "按需求搜索平台商品", "buyer", "product.read", "", "", object(map[string]Schema{"q": stringField(100), "price_min_cents": intField(0, 100000000), "price_max_cents": intField(0, 100000000), "in_stock": {Type: "boolean"}, "page": intField(1, 100)}, "q")},
		{"get_product", "查询商品正式详情和可售状态", "buyer", "product.read", "", "", object(map[string]Schema{"spu_id": id}, "spu_id")},
		{"get_reviews", "查询商品评价摘要", "buyer", "product.read", "", "", object(map[string]Schema{"spu_id": id, "filter": {Type: "string", MaxLength: 20, Enum: []string{"all", "negative", "positive"}}}, "spu_id")},
		{"compare_products", "平台统一属性对比，数字与推荐项由平台计算", "buyer", "product.read", "", "compare", object(map[string]Schema{"spu_ids": array(id, 2, 4)}, "spu_ids")},
		{"list_similar_products", "同一二级分类的在售同类商品（价格、评分、评价数），用于同类比价", "buyer", "product.read", "", "", object(map[string]Schema{"spu_id": id}, "spu_id")},
		{"quote_price", "平台试算组合、已有券与假设领取的券模板和运费；不锁券、不占库存", "buyer", "cart.read", "", "", object(map[string]Schema{"items": items, "coupon_ids": array(id, 0, 20), "template_ids": array(id, 0, 20)}, "items")},
		{"plan_cart_savings", "按平台逐步试算给出已选购物车的领券与凑单方案，每步省多少均为试算差值", "buyer", "cart.read", "", "savings", object(nil)},
		{"find_add_on_items", "查询店铺内有货、价格不低于差额的凑单商品，按价格从低到高", "buyer", "product.read", "", "", object(map[string]Schema{"shop_id": id, "min_price_cents": intField(1, 100000000), "exclude_spu_ids": array(id, 0, 120)}, "shop_id", "min_price_cents")},
		{"view_cart", "查看当前用户购物车", "buyer", "cart.read", "", "", object(nil)},
		{"list_coupons", "查询当前用户已有和可领的优惠券", "buyer", "coupon.read", "", "", object(map[string]Schema{"spu_id": id, "shop_ids": array(id, 1, 20)})},
		{"list_orders", "查询用户本人订单摘要", "buyer", "order.read", "", "", object(map[string]Schema{"status": stringField(40), "cursor": id})},
		{"get_order", "查询本人订单的脱敏详情", "buyer", "order.read", "", "", object(map[string]Schema{"order_no": id}, "order_no")},
		{"get_tracking", "查询物流轨迹；不推测到货时间", "buyer", "order.read", "", "tracking", object(map[string]Schema{"order_no": id}, "order_no")},
		{"check_aftersale_eligibility", "由售后服务计算可退数量与金额上限", "buyer", "aftersale.read", "", "aftersale_quote", object(map[string]Schema{"order_item_id": id}, "order_item_id")},
		{"list_addresses", "查询收货地址摘要（只有地区与是否默认）；结算时由平台填充完整地址，不要向用户索要手机号或详细地址", "buyer", "address.read", "", "", object(nil)},
		{"recall_preferences", "查看用户明确告诉过你的长期偏好", "buyer", "assistant.use", "", "", object(nil)},
		{"remember_preference", "仅当用户在本轮消息里明确要求记住或明确陈述长期偏好（尺码、忌口、品牌好恶、预算习惯）时调用；quote 必须是用户原话片段。不要根据浏览或购买行为推测偏好", "buyer", "assistant.use", "", "", object(map[string]Schema{"content": stringField(100), "quote": stringField(200)}, "content", "quote")},
		{"forget_preference", "用户要求忘掉某条偏好时调用", "buyer", "assistant.use", "", "", object(map[string]Schema{"memory_id": id}, "memory_id")},
		{"propose_cart_changes", "只生成购物车变更预览，用户确认前不得执行", "buyer", "cart.write", "cart_changes", "", object(map[string]Schema{"changes": array(object(map[string]Schema{"sku_id": id, "quantity": intField(0, 999), "action": {Type: "string", MaxLength: 10, Enum: []string{"add", "set", "remove"}}}, "sku_id", "action", "quantity"), 1, 120), "rationale": stringField(1000)}, "changes", "rationale")},
		{"propose_checkout", "只生成结算预览；提交订单与支付由用户完成", "buyer", "checkout.write", "checkout", "", object(map[string]Schema{"items": items, "rationale": stringField(1000)}, "items", "rationale")},
		{"propose_coupon_claims", "只生成领券预览", "buyer", "coupon.write", "coupon_claims", "", object(map[string]Schema{"template_ids": array(id, 1, 20), "rationale": stringField(1000)}, "template_ids", "rationale")},
		{"propose_aftersale", "只生成售后申请预览，金额和资格由售后服务核对", "buyer", "aftersale.write", "aftersale", "", object(map[string]Schema{"order_item_id": id, "type": {Type: "string", MaxLength: 20, Enum: []string{"refund_only", "return_refund"}}, "quantity": quantity, "reason": stringField(500), "rationale": stringField(1000)}, "order_item_id", "type", "quantity", "reason", "rationale")},
		{"propose_automation", "只生成托管提醒预览：price_drop 需 spu_id、sku_id、goal_cents（目标到手价）；restock 需 spu_id、sku_id；logistics_follow 需 order_no。用户确认后由平台按规则核对并发站内信，不会自动下单", "buyer", "automation.write", "automation", "", object(map[string]Schema{"kind": {Type: "string", MaxLength: 20, Enum: []string{"price_drop", "restock", "logistics_follow"}}, "spu_id": id, "sku_id": id, "goal_cents": intField(1, 100000000), "order_no": id, "rationale": stringField(1000)}, "kind", "rationale")},
		{"list_shop_products", "查询当前店铺商品", "merchant", "product.read", "", "", object(map[string]Schema{"q": stringField(100), "status": stringField(30)})},
		{"get_shop_product", "查询当前店铺商品与版本", "merchant", "product.read", "", "", object(map[string]Schema{"spu_id": id}, "spu_id")},
		{"get_shop_metrics", "查询当前店铺正式经营指标，不编造原因", "merchant", "data.read", "", "", object(map[string]Schema{"period": {Type: "string", MaxLength: 10, Enum: []string{"today", "7d", "30d"}}}, "period")},
		{"list_shop_orders", "查询本店订单脱敏摘要", "merchant", "order.read", "", "", object(map[string]Schema{"status": stringField(40)})},
		{"get_aftersale", "查询本店售后详情摘要", "merchant", "aftersale.read", "", "", object(map[string]Schema{"as_no": id}, "as_no")},
		{"get_inventory", "查询本店正式库存", "merchant", "inventory.read", "", "", object(map[string]Schema{"sku_id": id})},
		{"list_low_stock", "正式规则：售罄优先，低于阈值或不足卖7天，建议补到30天", "merchant", "inventory.read", "", "restock", object(nil)},
		{"list_slow_movers", "正式规则：有库存且周转超过45天或30天无销量", "merchant", "product.read", "", "slow_movers", object(nil)},
		{"list_shipping_deadlines", "正式规则：付款48小时截止，12小时内到期，标出仅退款阻止发货", "merchant", "order.read", "", "ship_deadline", object(nil)},
		{"list_aftersale_deadlines", "查询12小时内售后处理时限及自动处理规则；助手不得代处理", "merchant", "aftersale.read", "", "aftersale_deadline", object(nil)},
		{"propose_price_changes", "仅生成本店批量改价预览，确认时核对价格规则与原快照", "merchant", "product.write", "price_changes", "", object(map[string]Schema{"items": array(object(map[string]Schema{"sku_id": id, "price_cents": intField(1, 100000000)}, "sku_id", "price_cents"), 1, 100), "rationale": stringField(1000)}, "items", "rationale")},
		{"propose_inventory_adjustments", "仅生成本店库存调整预览，确认时库存变化即失效", "merchant", "inventory.write", "inventory_adjustments", "", object(map[string]Schema{"items": array(object(map[string]Schema{"sku_id": id, "delta": intField(-1000000, 1000000)}, "sku_id", "delta"), 1, 100), "rationale": stringField(1000)}, "items", "rationale")},
		{"propose_automation", "只生成店铺提醒预览：stock_low 可售低于 threshold 件（1–9999）、bad_review 评分不高于 threshold 星（1–3）、aftersale_timeout 距处理截止不足 threshold 小时（1–47）", "merchant", "automation.write", "automation", "", object(map[string]Schema{"kind": {Type: "string", MaxLength: 20, Enum: []string{"stock_low", "bad_review", "aftersale_timeout"}}, "threshold": intField(1, 9999), "rationale": stringField(1000)}, "kind", "threshold", "rationale")},
	}
	return defs
}
func toolsFor(p Principal) ([]llm.Tool, error) {
	out := []llm.Tool{}
	for _, t := range Registry() {
		if t.Role != p.Role || !p.Has(t.Scope) {
			continue
		}
		b, err := json.Marshal(t.Schema)
		if err != nil {
			return nil, err
		}
		out = append(out, llm.Tool{Type: "function", Function: llm.Function{Name: t.Name, Description: t.Description, Parameters: b}})
	}
	return out, nil
}
func (s *Service) callTool(ctx context.Context, r Run, a Authority, call llm.ToolCall) (json.RawMessage, error) {
	t, ok := lookupTool(r.Principal.Role, call.Function.Name)
	if !ok || t.Role != r.Principal.Role || !r.Principal.Has(t.Scope) {
		return nil, errs.AgentScopeDenied
	}
	args, err := t.Schema.Validate(json.RawMessage(call.Function.Arguments))
	if err != nil {
		return nil, err
	}
	timeout := 3 * time.Second
	if t.Kind == "automation" {
		timeout = 10 * time.Second
	}
	toolCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if t.Kind != "" {
		rationale := args["rationale"].(string)
		delete(args, "rationale")
		var v Preview
		if t.Kind == "automation" {
			// 托管任务属于本服务：预览只查询平台读工具，确认后在本地事务里创建任务。
			v, err = s.automationPreview(toolCtx, a, args)
		} else {
			var raw []byte
			if raw, err = json.Marshal(args); err != nil {
				return nil, err
			}
			v, err = s.Commerce.Preview(toolCtx, a, t.Kind, raw)
		}
		if err != nil {
			return nil, err
		}
		p, err := s.SaveProposal(toolCtx, r, t, v, rationale)
		if err != nil {
			return nil, err
		}
		return json.Marshal(p)
	}
	var result ToolResult
	switch t.Name {
	case "recall_preferences", "remember_preference", "forget_preference":
		if result, err = s.memoryTool(toolCtx, r, t.Name, args); err != nil {
			return nil, err
		}
	case "plan_cart_savings":
		// 凑单方案由智能体按平台多次试算组合，与购物车页提示同一实现；多次试算共用 10 秒。
		planCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		plan, err := s.savingsPlan(planCtx, a)
		cancel()
		if err != nil {
			return nil, err
		}
		result = ToolResult{Data: json.RawMessage(`{"plan":null,"note":"当前已选商品没有更省的领券或凑单方案"}`), Source: "平台价格试算", VerifiedAt: time.Now().UTC()}
		if plan != nil {
			if result.Card, err = json.Marshal(plan); err != nil {
				return nil, err
			}
			result.Data = json.RawMessage(`{"plan":` + string(result.Card) + `}`)
			result.VerifiedAt = plan.VerifiedAt
		}
	default:
		result, err = s.Commerce.Read(toolCtx, a, t.Name, json.RawMessage(call.Function.Arguments))
		if err != nil {
			return nil, err
		}
		if t.Name == "list_addresses" {
			if result.Data, err = summarizeAddresses(result.Data); err != nil {
				return nil, err
			}
		}
	}
	if err := checkFacts(t, result); err != nil {
		return nil, err
	}
	if len(result.Card) > 0 {
		if err := s.Emit(ctx, r, "card.presented", map[string]any{"card": result.Card}); err != nil {
			return nil, err
		}
	}
	if len(result.Products) > 0 {
		if err := s.Emit(ctx, r, "products.presented", map[string]any{"products": result.Products}); err != nil {
			return nil, err
		}
	}
	return json.Marshal(result)
}

func stringID(id int64) string { return strconv.FormatInt(id, 10) }
