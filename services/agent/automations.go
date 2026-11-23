package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// 托管任务（07 §9、B-AG-08..10、M-AG-06）：任务是规则，不让模型反复轮询。
// 买家任务经 propose_automation 预览、用户在自己的会话里确认后创建；商家任务也可在助手页直接新建。
// 平台事件只在本地扇出为“待核对”记录（triggers.go），由 trigger 角色以任务主人的委托身份查询正式工具后判断。

type AutomationTarget struct {
	Label string `json:"label"`
	Image string `json:"image,omitempty"`
}
type AutomationEvent struct {
	Time   time.Time `json:"time"`
	Result string    `json:"result"`
}

// Automation 与前端 contracts 的 Automation 一致。
type Automation struct {
	ID              int64             `json:"id,string"`
	Kind            string            `json:"kind"`
	Title           string            `json:"title"`
	RuleLabel       string            `json:"rule_label"`
	Target          *AutomationTarget `json:"target,omitempty"`
	Status          string            `json:"status"`
	TriggerCount    int64             `json:"trigger_count"`
	LastTriggeredAt *time.Time        `json:"last_triggered_at,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	History         []AutomationEvent `json:"history"`
}

type automationRule struct {
	SpuID     string `json:"spu_id,omitempty"`
	SkuID     string `json:"sku_id,omitempty"`
	ShopID    string `json:"shop_id,omitempty"`
	GoalCents int64  `json:"goal_cents,omitempty"`
	OrderNo   string `json:"order_no,omitempty"`
	Threshold int64  `json:"threshold,omitempty"`
}
type automationPayload struct {
	Kind   string            `json:"kind"`
	Rule   automationRule    `json:"rule"`
	Target *AutomationTarget `json:"target,omitempty"`
}

// automationKind：Scope 是核对规则时要用到的读权限；MaxTriggers 为 0 表示不限次数；Min/Max 是商家阈值范围。
type automationKind struct {
	Role, Title, Scope string
	MaxTriggers        int64
	Min, Max           int64
}

var automationKinds = map[string]automationKind{
	"price_drop":        {Role: "buyer", Title: "降价提醒", Scope: "cart.read", MaxTriggers: 3},
	"restock":           {Role: "buyer", Title: "到货提醒", Scope: "product.read", MaxTriggers: 1},
	"logistics_follow":  {Role: "buyer", Title: "物流跟进", Scope: "order.read", MaxTriggers: 5},
	"stock_low":         {Role: "merchant", Title: "库存预警", Scope: "inventory.read", Min: 1, Max: 9999},
	"bad_review":        {Role: "merchant", Title: "差评提醒", Scope: "product.read", Min: 1, Max: 3},
	"aftersale_timeout": {Role: "merchant", Title: "售后即将超时提醒", Scope: "aftersale.read", Min: 1, Max: 47},
}

const automationsPerOwner = 50

func ruleLabel(kind string, r automationRule) string {
	switch kind {
	case "price_drop":
		return "到手价 ≤ " + yuan2(r.GoalCents)
	case "restock":
		return "有货时通知"
	case "logistics_follow":
		return "物流异常或 48 小时无更新时告诉我原因"
	case "stock_low":
		return fmt.Sprintf("任一规格可售 < %d 件", r.Threshold)
	case "bad_review":
		return fmt.Sprintf("评分 ≤ %d 星时提醒并起草回复", r.Threshold)
	case "aftersale_timeout":
		return fmt.Sprintf("距处理截止不足 %d 小时时提醒", r.Threshold)
	}
	panic("agent: 未知托管类型 " + kind)
}

// watchKeys 是事件扇出用的索引键（automation_watch）：降价看商品与店铺/平台发券，到货看规格，物流看订单，商家任务看店铺。
func watchKeys(kind string, r automationRule, p Principal) [][2]string {
	switch kind {
	case "price_drop":
		return [][2]string{{"spu", r.SpuID}, {"shop", r.ShopID}, {"platform", "all"}}
	case "restock":
		return [][2]string{{"sku", r.SkuID}}
	case "logistics_follow":
		return [][2]string{{"order", r.OrderNo}}
	}
	return [][2]string{{"shop", stringID(p.ShopID)}}
}

// yuan2 是提醒文案里的金额：¥600.00。
func yuan2(cents int64) string { return fmt.Sprintf("¥%d.%02d", cents/100, cents%100) }

func automationWriter(p Principal) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if p.Act != "user" {
		return errs.AgentScopeDenied
	}
	if !p.Has("automation.write") {
		return errs.PermissionDenied
	}
	return nil
}

// insertAutomation 在调用方事务内创建任务与索引键；每个主体最多 50 个任务。
func (s *Service) insertAutomation(ctx context.Context, tx *sql.Tx, p Principal, key string, v automationPayload, conversation, proposal *int64) (int64, error) {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_automation WHERE owner_key=?`, p.Key()).Scan(&n); err != nil {
		return 0, err
	}
	if n >= automationsPerOwner {
		return 0, errs.Business("AUTOMATION_LIMIT", fmt.Sprintf("最多保留 %d 个提醒，先删掉不用的再新建", automationsPerOwner))
	}
	pb, err := json.Marshal(p)
	if err != nil {
		return 0, err
	}
	rb, err := json.Marshal(v.Rule)
	if err != nil {
		return 0, err
	}
	id, err := s.IDs.Next()
	if err != nil {
		return 0, err
	}
	k := automationKinds[v.Kind]
	var max, label, image any
	if k.MaxTriggers > 0 {
		max = k.MaxTriggers
	}
	if v.Target != nil {
		label = v.Target.Label
		if v.Target.Image != "" {
			image = v.Target.Image
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_automation(id,owner_key,principal,kind,title,rule_label,rule_json,target_label,target_image,max_triggers,conversation_id,source_proposal_id,request_key) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, p.Key(), pb, v.Kind, k.Title, ruleLabel(v.Kind, v.Rule), rb, label, image, max, conversation, proposal, key)
	if err != nil {
		return 0, err
	}
	for _, w := range watchKeys(v.Kind, v.Rule, p) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO automation_watch(key_type,key_id,automation_id) VALUES (?,?,?)`, w[0], w[1], id); err != nil {
			return 0, err
		}
	}
	if v.Kind == "logistics_follow" {
		return id, scheduleLogistics(ctx, tx, id, v.Rule.OrderNo)
	}
	return id, nil
}

// scheduleLogistics 安排下一次物流定时检查（24 小时后）：没有新事件时，靠它发现“48 小时无更新”。
// 事件号取到期时刻，保证同一任务的定时检查互不重复。
func scheduleLogistics(ctx context.Context, tx *sql.Tx, id int64, orderNo string) error {
	at := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Millisecond)
	facts, err := json.Marshal(map[string]string{"order_no": orderNo})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT IGNORE INTO automation_check(automation_id,event_id,event_type,facts,next_at) VALUES (?,?,'logistics.scheduled',?,?)`, id, "scheduled:"+strconv.FormatInt(at.UnixMilli(), 10), facts, at)
	return err
}

// CreateAutomation 是 M-AG-06 的 POST：商家直接新建库存预警、差评提醒、售后即将超时提醒。
// 同一幂等键重放返回原任务，内容不同返回 IDEMPOTENCY_KEY_REUSED。
func (s *Service) CreateAutomation(ctx context.Context, p Principal, key, kind string, threshold int64) (Automation, error) {
	if err := automationWriter(p); err != nil {
		return Automation{}, err
	}
	if p.Role != "merchant" {
		return Automation{}, errs.PermissionDenied
	}
	if key == "" || len(key) > 100 {
		return Automation{}, errs.MissingIdempotency
	}
	k, ok := automationKinds[kind]
	if !ok || k.Role != "merchant" {
		return Automation{}, errs.InvalidField("kind", "请选择提醒类型")
	}
	if threshold < k.Min || threshold > k.Max {
		return Automation{}, errs.InvalidField("threshold", fmt.Sprintf("须在 %d–%d 之间", k.Min, k.Max))
	}
	if !p.Has(k.Scope) {
		return Automation{}, errs.PermissionDenied
	}
	v := automationPayload{Kind: kind, Rule: automationRule{Threshold: threshold}}
	var id int64
	err := store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		var oldKind string
		var oldRule []byte
		err := tx.QueryRowContext(ctx, `SELECT id,kind,rule_json FROM agent_automation WHERE owner_key=? AND request_key=?`, p.Key(), key).Scan(&id, &oldKind, &oldRule)
		if err == nil {
			var r automationRule
			if err := json.Unmarshal(oldRule, &r); err != nil {
				return err
			}
			if oldKind != kind || r != v.Rule {
				return errs.IdempotencyReused
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		id, err = s.insertAutomation(ctx, tx, p, key, v, nil, nil)
		return err
	})
	if err != nil {
		return Automation{}, err
	}
	return s.Automation(ctx, p, id)
}

const automationColumns = `id,kind,title,rule_label,target_label,target_image,status,trigger_count,last_triggered_at,created_at`

func scanAutomation(row interface{ Scan(...any) error }) (Automation, error) {
	var a Automation
	var label, image sql.NullString
	var last sql.NullTime
	err := row.Scan(&a.ID, &a.Kind, &a.Title, &a.RuleLabel, &label, &image, &a.Status, &a.TriggerCount, &last, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return a, errs.NotFound
	}
	if label.Valid {
		a.Target = &AutomationTarget{Label: label.String, Image: image.String}
	}
	if last.Valid {
		a.LastTriggeredAt = &last.Time
	}
	a.History = []AutomationEvent{}
	return a, err
}

// attachHistory 附上每个任务最近 20 条触发记录（已提醒与已结束），按时间倒序。
func (s *Service) attachHistory(ctx context.Context, items []Automation) error {
	if len(items) == 0 {
		return nil
	}
	ids := []any{}
	index := map[int64]int{}
	for i, a := range items {
		ids = append(ids, a.ID)
		index[a.ID] = i
	}
	in := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	rows, err := s.DB.QueryContext(ctx, `SELECT automation_id,created_at,result FROM automation_trigger WHERE automation_id IN (`+in+`) AND outcome IN ('fired','done') ORDER BY created_at DESC,event_id`, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var e AutomationEvent
		if err := rows.Scan(&id, &e.Time, &e.Result); err != nil {
			return err
		}
		a := &items[index[id]]
		if len(a.History) < 20 {
			a.History = append(a.History, e)
		}
	}
	return rows.Err()
}

// Automations 是 B-AG-08 / M-AG-06 列表：只返回本人的任务。
func (s *Service) Automations(ctx context.Context, p Principal) ([]Automation, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+automationColumns+` FROM agent_automation WHERE owner_key=? ORDER BY id DESC LIMIT 100`, p.Key())
	if err != nil {
		return nil, err
	}
	out := []Automation{}
	for rows.Next() {
		a, err := scanAutomation(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	return out, s.attachHistory(ctx, out)
}

func (s *Service) Automation(ctx context.Context, p Principal, id int64) (Automation, error) {
	if err := p.Validate(); err != nil {
		return Automation{}, err
	}
	a, err := scanAutomation(s.DB.QueryRowContext(ctx, `SELECT `+automationColumns+` FROM agent_automation WHERE id=? AND owner_key=?`, id, p.Key()))
	if err != nil {
		return a, err
	}
	items := []Automation{a}
	err = s.attachHistory(ctx, items)
	return items[0], err
}

// UpdateAutomation 是 B-AG-09：暂停或恢复。已完成的任务不能再改（409）。暂停后到达的事件不再扇出，已排队的核对记为“未核对”。
func (s *Service) UpdateAutomation(ctx context.Context, p Principal, id int64, status string) (Automation, error) {
	if err := automationWriter(p); err != nil {
		return Automation{}, err
	}
	if status != "active" && status != "paused" {
		return Automation{}, errs.InvalidField("status", "只能是 active 或 paused")
	}
	err := store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		var current string
		err := tx.QueryRowContext(ctx, `SELECT status FROM agent_automation WHERE id=? AND owner_key=? FOR UPDATE`, id, p.Key()).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		if current == "completed" {
			return errs.Conflict(current)
		}
		if p.Role == "buyer" && status == "active" {
			if p.BuyerSessionID == "" {
				return errs.Unauthenticated
			}
			// 只更新授权会话，保留任务原有的主体与权限范围。
			_, err = tx.ExecContext(ctx, `UPDATE agent_automation SET status='active',principal=JSON_SET(principal,'$.buyer_session_id',?),updated_at=UTC_TIMESTAMP(3) WHERE id=?`, p.BuyerSessionID, id)
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE agent_automation SET status=?,updated_at=UTC_TIMESTAMP(3) WHERE id=?`, status, id)
		return err
	})
	if err != nil {
		return Automation{}, err
	}
	return s.Automation(ctx, p, id)
}

// DeleteAutomation 是 B-AG-10：删除任务、索引键、待核对记录与触发记录（不能恢复）。
func (s *Service) DeleteAutomation(ctx context.Context, p Principal, id int64) error {
	if err := automationWriter(p); err != nil {
		return err
	}
	return store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		var found int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM agent_automation WHERE id=? AND owner_key=? FOR UPDATE`, id, p.Key()).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		for _, q := range []string{`DELETE FROM automation_watch WHERE automation_id=?`, `DELETE FROM automation_check WHERE automation_id=?`, `DELETE FROM automation_trigger WHERE automation_id=?`, `DELETE FROM agent_automation WHERE id=?`} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
		return nil
	})
}

type previewLine struct {
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
	Image  string `json:"image,omitempty"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// productSku 查询商品并确认规格属于该商品；用于降价与到货提醒的预览。
func (s *Service) productSku(ctx context.Context, a Authority, spu, sku string) (productFacts, skuFacts, ToolResult, error) {
	var p productFacts
	got, err := s.read(ctx, a, "get_product", map[string]string{"spu_id": spu}, &p)
	if err != nil {
		return p, skuFacts{}, got, err
	}
	if !p.valid() || p.ShopID == "" {
		return p, skuFacts{}, got, malformed("get_product")
	}
	for _, v := range p.Skus {
		if v.SkuID == sku {
			return p, v, got, nil
		}
	}
	return p, skuFacts{}, got, errs.InvalidField("sku_id", "不属于该商品")
}

// automationPreview 生成 propose_automation 的改动预览：目标与当前事实来自平台读工具，确认后由本服务创建任务。
func (s *Service) automationPreview(ctx context.Context, a Authority, args map[string]any) (Preview, error) {
	kind := args["kind"].(string)
	k := automationKinds[kind]
	if k.Role != a.Principal.Role || !a.Principal.Has(k.Scope) {
		return Preview{}, errs.AgentScopeDenied
	}
	text := func(name string) string { v, _ := args[name].(string); return v }
	number := func(name string) (int64, error) {
		n, ok := args[name].(json.Number)
		if !ok {
			return 0, errs.InvalidField(name, "必填")
		}
		return n.Int64()
	}
	v := automationPayload{Kind: kind}
	var lines []previewLine
	var title, effect, source string
	var snapshot any
	var at time.Time
	switch kind {
	case "price_drop", "restock":
		spu, sku := text("spu_id"), text("sku_id")
		if spu == "" || sku == "" {
			return Preview{}, errs.Invalid(k.Title + "需要 spu_id 与 sku_id")
		}
		p, spec, got, err := s.productSku(ctx, a, spu, sku)
		if err != nil {
			return Preview{}, err
		}
		at, source = got.VerifiedAt, "平台实时价格与库存"
		v.Target = &AutomationTarget{Label: p.Title, Image: p.Image}
		if kind == "restock" {
			if p.Status == "on_sale" && spec.Available > 0 {
				return Preview{}, errs.Business("AUTOMATION_NOT_NEEDED", "这个规格现在有货，可以直接买")
			}
			v.Rule = automationRule{SpuID: spu, SkuID: sku}
			title, effect = "创建到货提醒", "库存恢复时由平台通知你一次，提醒后自动结束"
			lines = []previewLine{{Label: p.Title, Detail: spec.SpecLabel + " · 有货时通知我", Image: p.Image}}
			snapshot = map[string]any{"available": spec.Available, "status": p.Status}
			break
		}
		goal, err := number("goal_cents")
		if err != nil {
			return Preview{}, err
		}
		var q struct {
			Price *PriceBreakdown `json:"price"`
		}
		got, err = s.read(ctx, a, "quote_price", map[string]any{"items": []quoteItem{{sku, 1}}}, &q)
		if err != nil {
			return Preview{}, err
		}
		if q.Price == nil || q.Price.PayableCents <= 0 {
			return Preview{}, malformed("quote_price")
		}
		at = older(at, got.VerifiedAt)
		if goal >= q.Price.PayableCents {
			return Preview{}, errs.Business("AUTOMATION_GOAL_REACHED", "当前到手价 "+yuan2(q.Price.PayableCents)+" 已不高于目标价，现在买就行")
		}
		v.Rule = automationRule{SpuID: spu, SkuID: sku, ShopID: p.ShopID, GoalCents: goal}
		title, effect = "创建降价提醒", "平台在改价或发券时自动核对到手价，24 小时内最多提醒一次，最多提醒 3 次"
		lines = []previewLine{{Label: p.Title, Detail: spec.SpecLabel + " · 到手价 ≤ " + yuan2(goal) + " 时通知我", Image: p.Image, Before: "当前到手价 " + yuan2(q.Price.PayableCents)}}
		snapshot = map[string]any{"payable_cents": q.Price.PayableCents}
	case "logistics_follow":
		no := text("order_no")
		if no == "" {
			return Preview{}, errs.Invalid("物流跟进需要 order_no")
		}
		var o orderFacts
		got, err := s.read(ctx, a, "get_order", map[string]string{"order_no": no}, &o)
		if err != nil {
			return Preview{}, err
		}
		if o.OrderNo != no || o.Status == "" || len(o.Items) == 0 {
			return Preview{}, malformed("get_order")
		}
		if o.Status != "shipped" {
			return Preview{}, errs.Business("AUTOMATION_NOT_NEEDED", "订单还没发货或已经结束，不需要物流跟进")
		}
		at = got.VerifiedAt
		got, err = s.read(ctx, a, "get_tracking", map[string]string{"order_no": no}, nil)
		if err != nil {
			return Preview{}, err
		}
		var card struct {
			Carrier   string `json:"carrier"`
			WaybillNo string `json:"waybill_no"`
			Status    string `json:"status"`
		}
		if len(got.Card) == 0 {
			return Preview{}, malformed("get_tracking")
		}
		if err := json.Unmarshal(got.Card, &card); err != nil {
			return Preview{}, errors.Join(malformed("get_tracking"), err)
		}
		if card.Carrier == "" || card.Status == "" {
			return Preview{}, malformed("get_tracking")
		}
		at, source = older(at, got.VerifiedAt), "订单状态与物流轨迹"
		item := o.Items[0]
		v.Rule = automationRule{OrderNo: no}
		v.Target = &AutomationTarget{Label: item.Title, Image: item.Image}
		title, effect = "开启物流跟进", "物流异常或 48 小时无更新时，平台让助手查原因并发站内信；签收后自动结束"
		lines = []previewLine{{Label: item.Title, Detail: strings.TrimSpace(card.Carrier + " " + card.WaybillNo), Image: item.Image, After: ruleLabel(kind, v.Rule)}}
		snapshot = map[string]any{"status": card.Status}
	default:
		threshold, err := number("threshold")
		if err != nil {
			return Preview{}, err
		}
		if threshold < k.Min || threshold > k.Max {
			return Preview{}, errs.InvalidField("threshold", fmt.Sprintf("须在 %d–%d 之间", k.Min, k.Max))
		}
		v.Rule = automationRule{Threshold: threshold}
		title, effect, source, at = "开启"+k.Title, "满足条件时在消息中提醒你；同一规格或同一单 24 小时内最多提醒一次", "店铺托管规则", time.Now().UTC()
		lines = []previewLine{{Label: k.Title, Detail: ruleLabel(kind, v.Rule)}}
		snapshot = map[string]any{"shop_id": stringID(a.Principal.ShopID)}
	}
	payload, err := json.Marshal(v)
	if err != nil {
		return Preview{}, err
	}
	snap, err := json.Marshal(snapshot)
	if err != nil {
		return Preview{}, err
	}
	lb, err := json.Marshal(lines)
	if err != nil {
		return Preview{}, err
	}
	return Preview{Payload: payload, Snapshot: snap, Title: title, Lines: lb, Effect: effect, Source: source, VerifiedAt: at}, nil
}

// executeAutomation 执行已确认的托管预览：在本服务事务内按预览 ID 幂等创建任务（uk_proposal），再收敛预览状态。
// 任务保留发起运行时的主体范围，买家授权会话取确认提案时的会话。
func (s *Service) executeAutomation(ctx context.Context, id int64) error {
	var v automationPayload
	var role string
	pending := false
	var refused *errs.Error
	err := store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		var raw, pb []byte
		var conversation int64
		var decisionSession string
		err := tx.QueryRowContext(ctx, `SELECT p.payload,p.conversation_id,r.principal,p.buyer_decision_session FROM agent_proposal p JOIN agent_run r ON r.id=p.run_id WHERE p.id=? AND p.kind='automation' AND p.status='executing' FOR UPDATE`, id).Scan(&raw, &conversation, &pb, &decisionSession)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // 已由并发的确认或后台核对收敛。
		}
		if err != nil {
			return err
		}
		pending = true
		var p Principal
		if err := json.Unmarshal(pb, &p); err != nil {
			return err
		}
		if p.Role == "buyer" && decisionSession != "" {
			p.BuyerSessionID = decisionSession
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		role = p.Role
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_automation WHERE source_proposal_id=?`, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		_, err = s.insertAutomation(ctx, tx, p, "proposal:"+stringID(id), v, &conversation, &id)
		if e, ok := errs.As(err); ok && e.Status < 500 {
			refused = e
			return nil
		}
		return err
	})
	if err != nil || !pending {
		return err
	}
	result := map[string]string{"message": automationKinds[v.Kind].Title + "已开启", "link": "/me/automations"}
	status := "executed"
	if role == "merchant" {
		result["link"] = "/assistant"
	}
	if refused != nil {
		status, result = "failed", map[string]string{"message": refused.Message}
	}
	b, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return s.settleProposal(ctx, id, Outcome{Status: status, Result: b})
}
