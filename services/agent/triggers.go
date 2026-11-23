package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// 触发器（cg_agent_trigger）：平台事件 → automation_watch 找候选任务 → 写 automation_check（可延迟到期）→
// trigger 角色到期后以任务主人的委托身份查询正式工具、由代码判断规则 → 写 automation_trigger 并发站内信。
// 同一事件对同一任务只处理一次（(automation_id,event_id) 唯一）；同一对象 24 小时冷却；每个主体每天最多 20 条提醒。

// Notice 是一条站内信，由 notify 服务按 (user_type,user_id,idempotency_key) 幂等写入。
type Notice struct {
	UserType       string `json:"user_type"`
	UserID         int64  `json:"user_id,string"`
	Type           string `json:"type"`
	Title          string `json:"title"`
	Body           string `json:"body"`
	Link           string `json:"link"`
	IdempotencyKey string `json:"idempotency_key"`
}
type Notifier interface {
	Notify(context.Context, Notice) error
}

// TriggerGroup 按主题分别拉取订单、物流及低频信号，各组沿用原有标签。
type TriggerGroup struct {
	Name    string
	Topics  map[string]string
	Pollers int
}

var TriggerGroups = []TriggerGroup{
	{"cg_agent_trigger", map[string]string{"vc_order": "completed || closed"}, 16},
	{"cg_agent_logistics", map[string]string{"vc_logistics": "updated || delivered || exception"}, 8},
	{"cg_agent_signals", map[string]string{
		"vc_product":   "price_changed",
		"vc_coupon":    "template_activated",
		"vc_stock":     "low || restocked",
		"vc_review":    "created",
		"vc_aftersale": "opened",
	}, 40},
}

// LegacyTriggerTopics 固定拆组前 cg_agent_trigger 的订阅，供回滚和历史死信重放。
// 新组增删标签时，旧记录仍按原订阅审核。
func LegacyTriggerTopics() map[string]string {
	return map[string]string{
		"vc_product":   "price_changed",
		"vc_coupon":    "template_activated",
		"vc_stock":     "low || restocked",
		"vc_logistics": "updated || delivered || exception",
		"vc_order":     "completed || closed",
		"vc_review":    "created",
		"vc_aftersale": "opened",
	}
}

// eventFacts 是触发器关心的事件字段（各事件只带其中一部分，字段约定见改动记录“网关内部入口契约”）。
type eventFacts struct {
	SpuID            string    `json:"spu_id"`
	SkuID            string    `json:"sku_id"`
	ShopID           string    `json:"shop_id"`
	TemplateID       string    `json:"template_id"`
	Issuer           string    `json:"issuer"`
	OrderNo          string    `json:"order_no"`
	EventTimeMs      int64     `json:"event_time_ms"`
	ReviewID         string    `json:"review_id"`
	Rating           int64     `json:"rating"`
	AsNo             string    `json:"as_no"`
	MerchantDeadline time.Time `json:"merchant_deadline"`
}

const (
	cooldown        = 24 * time.Hour
	dailyNotices    = 20
	checkAttempts   = 5
	logisticsQuiet  = 48 * time.Hour
	delegationTTL   = 2 * time.Minute
	checkLease      = 60 * time.Second
	checksPerTick   = 20
	noticesPerBatch = 50
)

// HandleEvent 只做本地扇出，不调用平台工具；格式错误的事件按永久失败转入死信。
func (s *Service) HandleEvent(ctx context.Context, e mq.Envelope) error {
	var f eventFacts
	if err := json.Unmarshal(e.Data, &f); err != nil {
		return fmt.Errorf("%w: 事件数据: %v", mq.ErrPermanent, err)
	}
	var keyType, keyID, kind string
	valid := true
	switch e.EventType {
	case "product.price_changed":
		keyType, keyID, kind = "spu", f.SpuID, "price_drop"
	case "coupon.template_activated":
		keyType, keyID, kind = "shop", f.ShopID, "price_drop"
		if f.Issuer == "platform" {
			keyType, keyID = "platform", "all"
		}
		valid = f.TemplateID != "" && (f.Issuer == "platform" || f.Issuer == "shop")
	case "stock.restocked":
		keyType, keyID, kind = "sku", f.SkuID, "restock"
	case "stock.low":
		keyType, keyID, kind = "shop", f.ShopID, "stock_low"
		valid = f.SkuID != ""
	case "order.closed":
		// CloseTrade 关闭待付款交易。物流跟进只接受已发货的店铺单。
		if f.OrderNo == "" {
			var closed struct {
				TradeNo string `json:"trade_no"`
			}
			if err := json.Unmarshal(e.Data, &closed); err != nil {
				return fmt.Errorf("%w: order.closed 交易号: %v", mq.ErrPermanent, err)
			}
			if strings.TrimSpace(closed.TradeNo) == "" || len(closed.TradeNo) > 32 {
				return fmt.Errorf("%w: order.closed 交易号无效", mq.ErrPermanent)
			}
			return nil
		}
		fallthrough
	case "logistics.updated", "logistics.exception", "logistics.delivered", "order.completed":
		keyType, keyID, kind = "order", f.OrderNo, "logistics_follow"
		valid = e.EventType != "logistics.updated" || f.EventTimeMs > 0
	case "review.created":
		keyType, keyID, kind = "shop", f.ShopID, "bad_review"
		valid = f.ReviewID != "" && f.SpuID != "" && f.Rating >= 1 && f.Rating <= 5
	case "aftersale.opened":
		keyType, keyID, kind = "shop", f.ShopID, "aftersale_timeout"
		valid = f.AsNo != "" && !f.MerchantDeadline.IsZero()
	default:
		return fmt.Errorf("%w: 触发器未订阅事件 %s", mq.ErrPermanent, e.EventType)
	}
	if !valid || keyID == "" || len(keyID) > 64 {
		return fmt.Errorf("%w: %s 缺少必要字段", mq.ErrPermanent, e.EventType)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT a.id,a.rule_json FROM automation_watch w JOIN agent_automation a ON a.id=w.automation_id WHERE w.key_type=? AND w.key_id=? AND a.kind=? AND a.status='active'`, keyType, keyID, kind)
	if err != nil {
		return err
	}
	// due 为空表示立即核对，用数据库时钟（UTC_TIMESTAMP）写入，与领取时的比较同一时钟，避免进程与数据库时钟差导致漏领。
	type target struct {
		id  int64
		due *time.Time
	}
	var targets []target
	for rows.Next() {
		var id int64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		var rule automationRule
		if err := json.Unmarshal(raw, &rule); err != nil {
			rows.Close()
			return err
		}
		var due *time.Time
		switch {
		case e.EventType == "logistics.updated":
			at := time.UnixMilli(f.EventTimeMs).UTC().Add(logisticsQuiet)
			due = &at
		case kind == "aftersale_timeout":
			at := f.MerchantDeadline.UTC().Add(-time.Duration(rule.Threshold) * time.Hour)
			due = &at
		}
		targets = append(targets, target{id, due})
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, t := range targets {
		res, err := s.DB.ExecContext(ctx, `INSERT IGNORE INTO automation_check(automation_id,event_id,event_type,facts,next_at) SELECT ?,?,?,?,COALESCE(?,UTC_TIMESTAMP(3)) FROM DUAL WHERE NOT EXISTS (SELECT 1 FROM automation_trigger WHERE automation_id=? AND event_id=?)`,
			t.id, e.EventID, e.EventType, []byte(e.Data), t.due, t.id, e.EventID)
		if err != nil {
			return err
		}
		if t.due == nil {
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n > 0 {
				s.wakeChecks()
			}
		}
	}
	return nil
}

// ChecksReady 合并同进程唤醒。定时扫描仍会领取重启前、其他实例及到期的工作。
func (s *Service) ChecksReady() <-chan struct{} { return s.checkWake }

func (s *Service) wakeChecks() {
	select {
	case s.checkWake <- struct{}{}:
	default:
	}
}

type pendingCheck struct {
	automation int64
	event      string
	eventType  string
	facts      eventFacts
	attempts   int
}
type automationRow struct {
	id           int64
	principal    Principal
	kind, status string
	label        string
	rule         automationRule
	conversation sql.NullInt64
}

// verdict 是一次核对的结论：fired 已提醒、done 任务自然结束、skipped 未达条件或未核对、failed 平台持续不可用。
type verdict struct {
	outcome, subject, result string
	notice                   *Notice
	runText                  string
	runPage                  PageContext
	pause                    bool
}

// RunChecks 领取到期的核对（租约 60 秒，进程中断后到期重来），逐条核对后补发未送达的站内信。
func (s *Service) RunChecks(ctx context.Context) error {
	var due []pendingCheck
	err := store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT automation_id,event_id,event_type,facts,attempts FROM automation_check WHERE next_at<=UTC_TIMESTAMP(3) ORDER BY next_at LIMIT ? FOR UPDATE SKIP LOCKED`, checksPerTick)
		if err != nil {
			return err
		}
		for rows.Next() {
			var c pendingCheck
			var raw []byte
			if err := rows.Scan(&c.automation, &c.event, &c.eventType, &raw, &c.attempts); err != nil {
				rows.Close()
				return err
			}
			if err := json.Unmarshal(raw, &c.facts); err != nil {
				rows.Close()
				return err
			}
			c.attempts++
			due = append(due, c)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, c := range due {
			if _, err := tx.ExecContext(ctx, `UPDATE automation_check SET next_at=UTC_TIMESTAMP(3)+INTERVAL ? SECOND,attempts=? WHERE automation_id=? AND event_id=?`, int(checkLease/time.Second), c.attempts, c.automation, c.event); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, c := range due {
		if err := s.runCheck(ctx, c); err != nil {
			return err
		}
	}
	if err := s.DeliverNotices(ctx); err != nil {
		return err
	}
	if len(due) == checksPerTick {
		s.wakeChecks()
	}
	return nil
}

func (s *Service) runCheck(ctx context.Context, c pendingCheck) error {
	a := automationRow{id: c.automation}
	var pb, rb []byte
	var label sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT principal,kind,status,rule_json,target_label,conversation_id FROM agent_automation WHERE id=?`, c.automation).Scan(&pb, &a.kind, &a.status, &rb, &label, &a.conversation)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = s.DB.ExecContext(ctx, `DELETE FROM automation_check WHERE automation_id=? AND event_id=?`, c.automation, c.event)
		return err
	}
	if err != nil {
		return err
	}
	if err := errors.Join(json.Unmarshal(pb, &a.principal), json.Unmarshal(rb, &a.rule)); err != nil {
		return err
	}
	a.label = label.String
	if a.status != "active" {
		return s.record(ctx, c, a, verdict{outcome: "skipped", subject: subjectOf(a, c.facts), result: "提醒未在运行，未核对"})
	}
	v, err := s.evaluate(ctx, a, c)
	if err != nil {
		e, ok := errs.As(err)
		switch {
		case ok && (e.Status == 401 || e.Status == 403):
			v = verdict{outcome: "skipped", subject: subjectOf(a, c.facts), result: "账号权限已变化，提醒已暂停", pause: true}
		case ok && e.Status < 500:
			v = verdict{outcome: "skipped", subject: subjectOf(a, c.facts), result: "平台核对未通过：" + e.Message}
		case c.attempts < checkAttempts:
			// 平台暂时不可用：保留核对记录，按 2^n 分钟退避重试，错误写入 last_error 供排查。
			slog.WarnContext(ctx, "托管任务核对失败，稍后重试", "automation_id", c.automation, "event_id", c.event, "attempt", c.attempts, "err", err)
			_, err := s.DB.ExecContext(ctx, `UPDATE automation_check SET next_at=UTC_TIMESTAMP(3)+INTERVAL ? MINUTE,last_error=? WHERE automation_id=? AND event_id=?`, 1<<c.attempts, truncate(err.Error(), 300), c.automation, c.event)
			return err
		default:
			slog.ErrorContext(ctx, "托管任务核对多次失败，本次事件放弃", "automation_id", c.automation, "event_id", c.event, "err", err)
			v = verdict{outcome: "failed", subject: subjectOf(a, c.facts), result: "平台暂时不可用，本次未核对"}
		}
	}
	return s.record(ctx, c, a, v)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// subjectOf 是冷却与去重的对象：同一规格、同一订单、同一评价或同一售后单。
func subjectOf(a automationRow, f eventFacts) string {
	switch a.kind {
	case "price_drop", "restock":
		return "sku:" + a.rule.SkuID
	case "logistics_follow":
		return "order:" + a.rule.OrderNo
	case "stock_low":
		return "sku:" + f.SkuID
	case "bad_review":
		return "review:" + f.ReviewID
	}
	return "aftersale:" + f.AsNo
}

// evaluate 由代码判断规则；所有数字来自本次以任务主人委托身份查询的平台工具。
func (s *Service) evaluate(ctx context.Context, a automationRow, c pendingCheck) (verdict, error) {
	v := verdict{outcome: "skipped", subject: subjectOf(a, c.facts)}
	done := verdict{outcome: "done", result: "订单已签收或已结束，物流跟进结束", subject: v.subject}
	switch c.eventType {
	case "logistics.delivered", "order.completed", "order.closed":
		return done, nil
	}
	run := "automation:" + stringID(a.id)
	token, err := s.Delegator.Issue(ctx, a.principal, run, delegationTTL)
	if err != nil {
		return v, err
	}
	delegated := a.principal
	delegated.Act = "agent"
	auth := Authority{Principal: delegated, RunID: run, Token: token}
	notice := &Notice{UserType: a.principal.Role, UserID: a.principal.ID, Type: "assistant", IdempotencyKey: "agent-automation:" + stringID(a.id) + ":" + c.event}
	r := a.rule
	switch a.kind {
	case "price_drop":
		templates := []string{}
		if c.eventType == "coupon.template_activated" {
			templates = append(templates, c.facts.TemplateID)
		}
		var q struct {
			Price *PriceBreakdown `json:"price"`
		}
		if _, err := s.read(ctx, auth, "quote_price", map[string]any{"items": []quoteItem{{r.SkuID, 1}}, "template_ids": templates}, &q); err != nil {
			return v, err
		}
		if q.Price == nil || q.Price.PayableCents <= 0 {
			return v, malformed("quote_price")
		}
		pay := q.Price.PayableCents
		if pay > r.GoalCents {
			v.result = "到手价 " + yuan2(pay) + "，还没到目标价"
			return v, nil
		}
		notice.Title = "降价提醒：" + a.label
		notice.Body = "「" + a.label + "」到手价 " + yuan2(pay) + "，已不高于你设的 " + yuan2(r.GoalCents) + "。"
		if len(templates) > 0 {
			notice.Body += "需要先领取刚上线的优惠券，结算时自动使用。"
		}
		notice.Link = "/p/" + r.SpuID
		v.outcome, v.result, v.notice = "fired", "到手价降至 "+yuan2(pay)+"，已通知", notice
	case "restock":
		p, spec, _, err := s.productSku(ctx, auth, r.SpuID, r.SkuID)
		if err != nil {
			return v, err
		}
		if p.Status != "on_sale" || spec.Available <= 0 {
			v.result = "仍然无货"
			return v, nil
		}
		notice.Title = "到货提醒：" + p.Title
		notice.Body = "「" + p.Title + "」" + spec.SpecLabel + " 到货了，库存有限。"
		notice.Link = "/p/" + r.SpuID
		v.outcome, v.result, v.notice = "fired", "已到货，已通知", notice
	case "logistics_follow":
		// 订单和物流独立消费，终态事件可能还未到达；生成通知和后台运行前先查当前事实。
		args := map[string]string{"order_no": r.OrderNo}
		var o orderFacts
		if _, err := s.read(ctx, auth, "get_order", args, &o); err != nil {
			return v, err
		}
		if o.OrderNo != r.OrderNo || o.Status == "" {
			return v, malformed("get_order")
		}
		if o.Status == "completed" || o.Status == "closed" {
			return done, nil
		}
		got, err := s.read(ctx, auth, "get_tracking", args, nil)
		if err != nil {
			return v, err
		}
		var card struct {
			OrderNo    string `json:"order_no"`
			Status     string `json:"status"`
			QuietHours *int64 `json:"quiet_hours"`
			Events     []struct {
				Status string `json:"status"`
			} `json:"events"`
		}
		if err := json.Unmarshal(got.Card, &card); err != nil || card.OrderNo != r.OrderNo || card.QuietHours == nil || card.Status == "" || len(card.Events) == 0 {
			return v, errors.Join(malformed("get_tracking"), err)
		}
		// 轨迹按发生时间倒排，迟报的签收可能排在异常或普通更新之后。
		for _, event := range card.Events {
			if event.Status == "已签收" {
				return done, nil
			}
		}
		reason := "物流异常"
		if c.eventType != "logistics.exception" {
			if time.Duration(*card.QuietHours)*time.Hour < logisticsQuiet {
				v.result = "物流有更新，无需提醒"
				return v, nil
			}
			reason = fmt.Sprintf("停在「%s」已 %d 小时没有更新", card.Status, *card.QuietHours)
		}
		notice.Title = "物流跟进：" + a.label
		notice.Body = "订单 " + r.OrderNo + " " + reason + "，助手正在查原因，点开看结果。"
		notice.Link = "/assistant/" + stringID(a.conversation.Int64)
		v.runText = "（物流跟进提醒自动发起）订单 " + r.OrderNo + " " + reason + "。请查明原因，告诉我现在该怎么办；需要售后时先给我看预览。"
		v.runPage = PageContext{Page: "order", OrderNo: r.OrderNo}
		v.outcome, v.result, v.notice = "fired", reason+"，已通知并让助手查原因", notice
	case "stock_low":
		var inv struct {
			Title     string `json:"title"`
			SpecLabel string `json:"spec_label"`
			Available *int64 `json:"available"`
		}
		if _, err := s.read(ctx, auth, "get_inventory", map[string]string{"sku_id": c.facts.SkuID}, &inv); err != nil {
			return v, err
		}
		if inv.Title == "" || inv.Available == nil {
			return v, malformed("get_inventory")
		}
		if *inv.Available >= r.Threshold {
			v.result = fmt.Sprintf("可售 %d 件，未低于 %d 件", *inv.Available, r.Threshold)
			return v, nil
		}
		name := strings.TrimSpace(inv.Title + " · " + inv.SpecLabel)
		notice.Type, notice.Title = "platform", "库存预警："+name
		notice.Body = fmt.Sprintf("「%s」可售只剩 %d 件，低于你设的 %d 件，建议尽快补货。", name, *inv.Available, r.Threshold)
		notice.Link = "/inventory?low_only=1"
		v.outcome, v.result, v.notice = "fired", fmt.Sprintf("%s 剩 %d 件，已提醒", name, *inv.Available), notice
	case "bad_review":
		if c.facts.Rating > r.Threshold {
			v.result = fmt.Sprintf("%d 星评价，未达提醒条件", c.facts.Rating)
			return v, nil
		}
		var product struct {
			Title string `json:"title"`
		}
		if _, err := s.read(ctx, auth, "get_shop_product", map[string]string{"spu_id": c.facts.SpuID}, &product); err != nil {
			return v, err
		}
		if product.Title == "" {
			return v, malformed("get_shop_product")
		}
		notice.Type, notice.Title = "platform", fmt.Sprintf("差评提醒：%d 星", c.facts.Rating)
		notice.Body = fmt.Sprintf("「%s」收到一条 %d 星评价，建议尽快查看并回复。", product.Title, c.facts.Rating)
		notice.Link = "/reviews"
		v.outcome, v.result, v.notice = "fired", fmt.Sprintf("「%s」%d 星评价，已提醒", product.Title, c.facts.Rating), notice
	case "aftersale_timeout":
		var as struct {
			Title            string    `json:"title"`
			WaitingMerchant  *bool     `json:"waiting_merchant"`
			MerchantDeadline time.Time `json:"merchant_deadline"`
		}
		if _, err := s.read(ctx, auth, "get_aftersale", map[string]string{"as_no": c.facts.AsNo}, &as); err != nil {
			return v, err
		}
		if as.Title == "" || as.WaitingMerchant == nil {
			return v, malformed("get_aftersale")
		}
		left := time.Until(as.MerchantDeadline)
		if !*as.WaitingMerchant || left <= 0 {
			v.result = "售后已处理或已过处理时限，无需提醒"
			return v, nil
		}
		hours := fmt.Sprintf("%d 小时", floorHours(left))
		if left < time.Hour {
			hours = "不到 1 小时"
		}
		notice.Type, notice.Title = "aftersale", "售后即将超时：「"+as.Title+"」"
		notice.Body = "售后单 " + c.facts.AsNo + " 距处理截止还剩 " + hours + "，超时后平台会按规则自动处理。"
		notice.Link = "/aftersale/" + c.facts.AsNo
		v.outcome, v.result, v.notice = "fired", "「"+as.Title+"」距处理截止还剩 "+hours+"，已提醒", notice
	}
	return v, nil
}

// record 在一个事务内落定核对结论：冷却、每日上限、触发计数、完成或暂停、后台运行与待发站内信，最后删除核对记录。
func (s *Service) record(ctx context.Context, c pendingCheck, a automationRow, v verdict) error {
	err := store.Tx(ctx, s.DB, func(tx *sql.Tx) error {
		var status string
		var sid string
		var count int64
		var max sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT status,trigger_count,max_triggers,COALESCE(JSON_UNQUOTE(JSON_EXTRACT(principal,'$.buyer_session_id')),'') FROM agent_automation WHERE id=? FOR UPDATE`, a.id).Scan(&status, &count, &max, &sid)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.ExecContext(ctx, `DELETE FROM automation_check WHERE automation_id=? AND event_id=?`, a.id, c.event)
			return err
		}
		if err != nil {
			return err
		}
		if a.principal.Role == "buyer" && a.principal.BuyerSessionID != sid {
			// 恢复期间正在用旧会话核对的结果作废，按新会话重新领取同一条事件。
			_, err := tx.ExecContext(ctx, `UPDATE automation_check SET next_at=UTC_TIMESTAMP(3),attempts=attempts-1 WHERE automation_id=? AND event_id=? AND attempts=?`, a.id, c.event, c.attempts)
			return err
		}
		owner := a.principal.Key()
		if v.outcome == "fired" {
			var recent, today int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM automation_trigger WHERE automation_id=? AND outcome='fired' AND created_at>UTC_TIMESTAMP(3)-INTERVAL ? SECOND AND subject=?`, a.id, int(cooldown/time.Second), v.subject).Scan(&recent); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM automation_trigger WHERE owner_key=? AND outcome='fired' AND created_at>UTC_TIMESTAMP(3)-INTERVAL 1 DAY`, owner).Scan(&today); err != nil {
				return err
			}
			switch {
			case status != "active":
				v = verdict{outcome: "skipped", subject: v.subject, result: "提醒已暂停或已结束，未发送"}
			case recent > 0:
				v = verdict{outcome: "skipped", subject: v.subject, result: "24 小时内已提醒过"}
			case today >= dailyNotices:
				v = verdict{outcome: "skipped", subject: v.subject, result: "今天的提醒次数已达上限"}
			}
		}
		if v.runText != "" {
			fp, err := fingerprint(json.RawMessage(mustMarshal(v.runText)))
			if err != nil {
				return err
			}
			_, err = s.enqueueRun(ctx, tx, a.principal, a.conversation.Int64, "automation:"+stringID(a.id)+":"+c.event, fp, v.runText, v.runPage, "automation")
			if e, ok := errs.As(err); ok && (e.Code == "RUN_IN_PROGRESS" || e.Code == "AGENT_BUSY") {
				// 对话正忙或队列已满：照常提醒，请用户打开对话再问。
				v.notice.Body = "订单 " + a.rule.OrderNo + " 需要关注物流，打开对话让助手帮你查原因。"
				v.result += "（对话正忙，未自动查询）"
			} else if err != nil {
				return err
			}
		}
		next := status
		switch {
		case v.pause:
			next = "paused"
		case v.outcome == "done":
			next = "completed"
		case v.outcome == "fired" && max.Valid && count+1 >= max.Int64:
			next = "completed"
		}
		if v.outcome == "fired" {
			_, err = tx.ExecContext(ctx, `UPDATE agent_automation SET trigger_count=trigger_count+1,last_triggered_at=UTC_TIMESTAMP(3),status=?,updated_at=UTC_TIMESTAMP(3) WHERE id=?`, next, a.id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE agent_automation SET status=?,updated_at=UTC_TIMESTAMP(3) WHERE id=?`, next, a.id)
		}
		if err != nil {
			return err
		}
		if c.eventType == "logistics.scheduled" && next != "completed" {
			if err := scheduleLogistics(ctx, tx, a.id, a.rule.OrderNo); err != nil {
				return err
			}
		}
		var notice any
		if v.outcome == "fired" {
			v.notice.Title, v.notice.Body = truncate(v.notice.Title, 200), truncate(v.notice.Body, 2000)
			b, err := json.Marshal(v.notice)
			if err != nil {
				return err
			}
			notice = b
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO automation_trigger(automation_id,event_id,owner_key,subject,outcome,result,notice,notified) VALUES (?,?,?,?,?,?,?,?)`, a.id, c.event, owner, v.subject, v.outcome, truncate(v.result, 300), notice, notice == nil); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM automation_check WHERE automation_id=? AND event_id=?`, a.id, c.event)
		return err
	})
	if store.IsDuplicate(err) {
		// 只有触发记录确实已由并发核对落定时才视为完成；其他唯一键冲突原样返回。
		var n int
		if qerr := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM automation_trigger WHERE automation_id=? AND event_id=?`, a.id, c.event).Scan(&n); qerr != nil {
			return errors.Join(err, qerr)
		}
		if n == 0 {
			return err
		}
		_, err = s.DB.ExecContext(ctx, `DELETE FROM automation_check WHERE automation_id=? AND event_id=?`, a.id, c.event)
	}
	return err
}

func mustMarshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// DeliverNotices 投递尚未送达的站内信；notify 按幂等键去重，失败时保留到下一轮。
func (s *Service) DeliverNotices(ctx context.Context) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT automation_id,event_id,notice FROM automation_trigger WHERE notified=0 ORDER BY created_at LIMIT ?`, noticesPerBatch)
	if err != nil {
		return err
	}
	type pending struct {
		automation int64
		event      string
		notice     Notice
	}
	var all []pending
	for rows.Next() {
		var p pending
		var raw []byte
		if err := rows.Scan(&p.automation, &p.event, &raw); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(raw, &p.notice); err != nil {
			rows.Close()
			return err
		}
		all = append(all, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, p := range all {
		if err := s.Notifier.Notify(ctx, p.notice); err != nil {
			return err
		}
		if _, err := s.DB.ExecContext(ctx, `UPDATE automation_trigger SET notified=1 WHERE automation_id=? AND event_id=?`, p.automation, p.event); err != nil {
			return err
		}
	}
	if len(all) == noticesPerBatch {
		s.wakeChecks()
	}
	return nil
}
