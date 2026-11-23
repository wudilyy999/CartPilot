package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

// proposeAutomation 让模型在对话里调用 propose_automation，执行运行后返回生成的预览。
func (e *env) proposeAutomation(t *testing.T, p Principal, args string) (Run, Proposal) {
	t.Helper()
	e.model.script(reply(call(0, "a", "propose_automation", args), end("tool_calls")), reply(say("已准备好，待你确认。"), end("stop")))
	r := e.start(t, p, "帮我盯着", PageContext{Page: "home"})
	e.execute(t, r)
	list, err := e.svc.Proposals(context.Background(), p, "")
	if err != nil || len(list) == 0 || list[0].RunID != r.ID {
		t.Fatalf("预览 %+v %v %v", list, err, e.toolCodes(t, r.ID))
	}
	return r, list[0]
}

func envelope(id, kind string, data string) mq.Envelope {
	return mq.Envelope{EventID: id, EventType: kind, OccurredAt: time.Now().UTC(), Producer: "test", SchemaVersion: 1, Data: json.RawMessage(data)}
}

// due 把某任务的待核对记录改为立即到期（模拟时间流逝）。
func (e *env) due(t *testing.T, automation int64) {
	t.Helper()
	if _, err := e.db.Exec(`UPDATE automation_check SET next_at=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE automation_id=?`, automation); err != nil {
		t.Fatal(err)
	}
}
func (e *env) checks(t *testing.T, automation int64) int {
	t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM automation_check WHERE automation_id=?`, automation).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
func (e *env) outcomes(t *testing.T, automation int64) []string {
	t.Helper()
	rows, err := e.db.Query(`SELECT outcome,result FROM automation_trigger WHERE automation_id=? ORDER BY created_at,event_id`, automation)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var o, r string
		if err := rows.Scan(&o, &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, o+":"+r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

const cupProduct = `{"spu_id":"P1","shop_id":"S1","title":"真空保温杯","image":"cup","status":"on_sale","category":"保温杯","min_price_cents":9900,"skus":[{"sku_id":"K1","spec_label":"黑色 500ml","available":0},{"sku_id":"K2","spec_label":"白色","available":5}]}`

func TestBuyerPriceDropAutomation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	p.BuyerSessionID = "session-before-relogin"
	pay := int64(69900)
	e.commerce.reads["get_product"] = func(Authority, json.RawMessage) (ToolResult, error) { return fact(cupProduct), nil }
	e.commerce.reads["quote_price"] = func(a Authority, args json.RawMessage) (ToolResult, error) {
		price := pay
		if strings.Contains(string(args), "T-NEW") {
			price -= 5000
		}
		return fact(`{"price":{"items_cents":` + strconv.FormatInt(price, 10) + `,"shop_discount_cents":0,"platform_discount_cents":0,"shipping_cents":0,"payable_cents":` + strconv.FormatInt(price, 10) + `}}`), nil
	}

	// 目标价不低于当前到手价：不生成预览，工具返回业务错误给模型解释。
	e.model.script(reply(call(0, "a", "propose_automation", `{"kind":"price_drop","spu_id":"P1","sku_id":"K2","goal_cents":70000,"rationale":"等降价"}`), end("tool_calls")), reply(say("现在就是好价。"), end("stop")))
	r := e.start(t, p, "到 700 提醒我", PageContext{Page: "product", ProductID: "P1"})
	e.execute(t, r)
	if got := joined(e.toolCodes(t, r.ID)); !strings.HasSuffix(got, "propose_automation:failed:AUTOMATION_GOAL_REACHED") {
		t.Fatalf("目标价已到 %s", got)
	}

	_, prop := e.proposeAutomation(t, p, `{"kind":"price_drop","spu_id":"P1","sku_id":"K2","goal_cents":60000,"rationale":"你想等到 600 以下再买"}`)
	if prop.Kind != "automation" || prop.Title != "创建降价提醒" || prop.Status != "pending" || !strings.Contains(string(prop.Lines), "到手价 ≤ ¥600.00 时通知我") || !strings.Contains(string(prop.Lines), "当前到手价 ¥699.00") {
		t.Fatalf("预览 %+v %s", prop, prop.Lines)
	}
	if list, err := e.svc.Automations(ctx, p); err != nil || len(list) != 0 {
		t.Fatalf("确认前不应创建 %+v %v", list, err)
	}
	// 不用了：不创建任务。
	_, rejected := e.proposeAutomation(t, p, `{"kind":"restock","spu_id":"P1","sku_id":"K1","rationale":"等到货"}`)
	if v, err := e.svc.Decide(ctx, p, "user-session", rejected.ID, rejected.Version, "reject"); err != nil || v.Status != "rejected" {
		t.Fatalf("不用了 %+v %v", v, err)
	}
	p.BuyerSessionID = "session-after-relogin"
	v, err := e.svc.Decide(ctx, p, "user-session", prop.ID, prop.Version, "approve")
	if err != nil || v.Status != "executed" || string(v.Result) != `{"link": "/me/automations", "message": "降价提醒已开启"}` {
		t.Fatalf("确认 %+v %s %v", v, v.Result, err)
	}
	// 重复确认读回原结果，不重复创建；托管预览不经过领域执行接口。
	if again, err := e.svc.Decide(ctx, p, "user-session", prop.ID, prop.Version, "approve"); err != nil || again.Status != "executed" {
		t.Fatalf("重复确认 %+v %v", again, err)
	}
	if e.commerce.count("exec") != 0 {
		t.Fatal("托管任务不应调用领域执行")
	}
	list, err := e.svc.Automations(ctx, p)
	if err != nil || len(list) != 1 || list[0].Kind != "price_drop" || list[0].RuleLabel != "到手价 ≤ ¥600.00" || list[0].Target.Label != "真空保温杯" || list[0].Status != "active" || list[0].TriggerCount != 0 {
		t.Fatalf("列表 %+v %v", list, err)
	}
	id := list[0].ID
	var session string
	if err := e.svc.DB.QueryRowContext(ctx, `SELECT JSON_UNQUOTE(JSON_EXTRACT(principal,'$.buyer_session_id')) FROM agent_automation WHERE id=?`, id).Scan(&session); err != nil || session != p.BuyerSessionID {
		t.Fatalf("托管任务须绑定买家确认提案时的会话: %v", err)
	}
	b, err := json.Marshal(list[0])
	if err != nil || !strings.Contains(string(b), `"history":[]`) || !strings.Contains(string(b), `"id":"`) {
		t.Fatalf("JSON 与前端 Automation 不一致 %s %v", b, err)
	}

	// 改价事件：到手价 ¥699 未到目标，只记录未达条件，不提醒。
	if err := e.svc.HandleEvent(ctx, envelope("E1", "product.price_changed", `{"spu_id":"P1","sku_id":"K2"}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.svc.ChecksReady():
	default:
		t.Fatal("到期核对已入库但未唤醒触发器")
	}
	if err := e.svc.HandleEvent(ctx, envelope("E1", "product.price_changed", `{"spu_id":"P1","sku_id":"K2"}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.svc.ChecksReady():
		t.Fatal("重复事件不应空唤醒")
	default:
	}

	if err := e.svc.RunChecks(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.outcomes(t, id); joined(got) != "skipped:到手价 ¥699.00，还没到目标价" || len(e.notifier.sent()) != 0 {
		t.Fatalf("未达条件 %v %v", got, e.notifier.sent())
	}
	// 核对以任务主人的委托身份进行，不使用用户会话。
	e.commerce.mu.Lock()
	last := e.commerce.authorities[len(e.commerce.authorities)-1]
	e.commerce.mu.Unlock()
	if last.Principal.Act != "agent" || last.Token != "delegated:automation:"+stringID(id) {
		t.Fatalf("核对身份 %+v", last)
	}

	// 降价到 ¥599：提醒一次；同一事件重投不再扇出。
	pay = 59900
	for range 2 {
		if err := e.svc.HandleEvent(ctx, envelope("E2", "product.price_changed", `{"spu_id":"P1","sku_id":"K2"}`)); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.RunChecks(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sent := e.notifier.sent()
	if len(sent) != 1 || sent[0].UserType != "buyer" || sent[0].UserID != 1001 || sent[0].Type != "assistant" || sent[0].Link != "/p/P1" || sent[0].IdempotencyKey != "agent-automation:"+stringID(id)+":E2" || !strings.Contains(sent[0].Body, "到手价 ¥599.00") {
		t.Fatalf("站内信 %+v", sent)
	}
	got, err := e.svc.Automation(ctx, p, id)
	if err != nil || got.TriggerCount != 1 || got.LastTriggeredAt == nil || len(got.History) != 1 || got.History[0].Result != "到手价降至 ¥599.00，已通知" {
		t.Fatalf("触发记录 %+v %v", got, err)
	}

	// 24 小时冷却：再降价也不重复提醒。平台新券：按平台键匹配，并假设领取该券试算。
	pay = 58000
	if err := e.svc.HandleEvent(ctx, envelope("E3", "coupon.template_activated", `{"template_id":"T-NEW","issuer":"platform"}`)); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RunChecks(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.outcomes(t, id); got[2] != "skipped:24 小时内已提醒过" || len(e.notifier.sent()) != 1 {
		t.Fatalf("冷却 %v", got)
	}
	if args := e.readArgs("quote_price"); !strings.Contains(args[len(args)-1], `"template_ids":["T-NEW"]`) {
		t.Fatalf("新券试算参数 %v", args)
	}
	// 把冷却期挪到 25 小时前，验证最多提醒 3 次后自动完成，完成后不能再修改。
	for i, ev := range []string{"E4", "E5"} {
		if _, err := e.db.Exec(`UPDATE automation_trigger SET created_at=created_at-INTERVAL 25 HOUR WHERE automation_id=?`, id); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.HandleEvent(ctx, envelope(ev, "product.price_changed", `{"spu_id":"P1"}`)); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.RunChecks(ctx); err != nil {
			t.Fatal(err)
		}
		if len(e.notifier.sent()) != i+2 {
			t.Fatalf("第 %d 次提醒 %v", i+2, e.outcomes(t, id))
		}
	}
	got, err = e.svc.Automation(ctx, p, id)
	if err != nil || got.Status != "completed" || got.TriggerCount != 3 {
		t.Fatalf("达到最大次数 %+v %v", got, err)
	}
	if err := e.svc.HandleEvent(ctx, envelope("E6", "product.price_changed", `{"spu_id":"P1"}`)); err != nil || e.checks(t, id) != 0 {
		t.Fatalf("完成后不再扇出 %v", err)
	}
	_, err = e.svc.UpdateAutomation(ctx, p, id, "active")
	wantCode(t, err, "CONFLICT")
}

func TestAutomationControls(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	e.commerce.reads["get_product"] = func(Authority, json.RawMessage) (ToolResult, error) { return fact(cupProduct), nil }
	// 有货的规格不需要到货提醒。
	e.model.script(reply(call(0, "a", "propose_automation", `{"kind":"restock","spu_id":"P1","sku_id":"K2","rationale":"x"}`), end("tool_calls")), reply(say("有货。"), end("stop")))
	r := e.start(t, p, "到货提醒", PageContext{Page: "home"})
	e.execute(t, r)
	if got := joined(e.toolCodes(t, r.ID)); !strings.HasSuffix(got, "propose_automation:failed:AUTOMATION_NOT_NEEDED") {
		t.Fatalf("有货 %s", got)
	}
	// 没有托管权限的用户看不到也调不了 propose_automation。
	if tools, err := toolsFor(without(p, "automation.write")); err != nil || strings.Contains(mustJSON(tools), "propose_automation") {
		t.Fatalf("无权限工具 %v", err)
	}

	_, prop := e.proposeAutomation(t, p, `{"kind":"restock","spu_id":"P1","sku_id":"K1","rationale":"等黑色到货"}`)
	if _, err := e.svc.Decide(ctx, p, "user-session", prop.ID, prop.Version, "approve"); err != nil {
		t.Fatal(err)
	}
	list, err := e.svc.Automations(ctx, p)
	if err != nil || len(list) != 1 || list[0].RuleLabel != "有货时通知" {
		t.Fatalf("到货提醒 %+v %v", list, err)
	}
	id := list[0].ID

	// 跨用户：看不到、改不了、删不掉。
	other := buyer(1002)
	if v, err := e.svc.Automations(ctx, other); err != nil || len(v) != 0 {
		t.Fatalf("他人列表 %+v %v", v, err)
	}
	_, err = e.svc.UpdateAutomation(ctx, other, id, "paused")
	wantCode(t, err, "NOT_FOUND")
	wantCode(t, e.svc.DeleteAutomation(ctx, other, id), "NOT_FOUND")
	// 委托身份（助手自己）不能改托管任务；参数在边界校验。
	agentSide := p
	agentSide.Act = "agent"
	_, err = e.svc.UpdateAutomation(ctx, agentSide, id, "paused")
	wantCode(t, err, "AGENT_SCOPE_DENIED")
	_, err = e.svc.UpdateAutomation(ctx, p, id, "completed")
	wantCode(t, err, "INVALID_ARGUMENT")

	// 暂停后事件不扇出；已排队的核对记为未核对。
	if err := e.svc.HandleEvent(ctx, envelope("R1", "stock.restocked", `{"sku_id":"K1","spu_id":"P1"}`)); err != nil || e.checks(t, id) != 1 {
		t.Fatalf("扇出 %v", err)
	}
	if v, err := e.svc.UpdateAutomation(ctx, p, id, "paused"); err != nil || v.Status != "paused" {
		t.Fatalf("暂停 %+v %v", v, err)
	}
	if err := e.svc.RunChecks(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.HandleEvent(ctx, envelope("R2", "stock.restocked", `{"sku_id":"K1"}`)); err != nil {
		t.Fatal(err)
	}
	if got := e.outcomes(t, id); joined(got) != "skipped:提醒未在运行，未核对" || e.checks(t, id) != 0 || len(e.notifier.sent()) != 0 {
		t.Fatalf("暂停后 %v", got)
	}

	// 恢复后到货：平台暂时不可用先退避重试，恢复后提醒一次并自动完成。
	withoutSession := p
	withoutSession.BuyerSessionID = ""
	_, err = e.svc.UpdateAutomation(ctx, withoutSession, id, "active")
	wantCode(t, err, "UNAUTHENTICATED")
	renewed := p
	renewed.BuyerSessionID = "new-session"
	// 恢复会话的调用权限与任务原本的委托范围不必相同。
	renewed.Scopes = []string{"assistant.use", "automation.write"}
	if _, err := e.svc.UpdateAutomation(ctx, renewed, id, "active"); err != nil {
		t.Fatal(err)
	}
	var principalJSON []byte
	if err := e.db.QueryRow(`SELECT principal FROM agent_automation WHERE id=?`, id).Scan(&principalJSON); err != nil {
		t.Fatal(err)
	}
	var saved Principal
	if err := json.Unmarshal(principalJSON, &saved); err != nil || saved.BuyerSessionID != renewed.BuyerSessionID || !saved.Has("product.read") {
		t.Fatalf("恢复必须更换会话并保留任务原授权：%+v %v", saved, err)
	}
	if err := e.svc.HandleEvent(ctx, envelope("R3", "stock.restocked", `{"sku_id":"K1"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE automation_check SET attempts=1 WHERE automation_id=? AND event_id='R3'`, id); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.record(ctx, pendingCheck{automation: id, event: "R3", attempts: 1}, automationRow{id: id, principal: p}, verdict{outcome: "skipped", pause: true}); err != nil {
		t.Fatal(err)
	}
	if task, err := e.svc.Automation(ctx, p, id); err != nil || task.Status != "active" || e.checks(t, id) != 1 {
		t.Fatalf("旧会话核对不应暂停已恢复的任务或吞掉事件：%+v %v", task, err)
	}
	e.commerce.reads["get_product"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return ToolResult{}, errs.New(503, "UNAVAILABLE", "商品服务不可用")
	}
	if err := e.svc.RunChecks(ctx); err != nil {
		t.Fatal(err)
	}
	var attempts int
	var lastErr string
	if err := e.db.QueryRow(`SELECT attempts,last_error FROM automation_check WHERE automation_id=?`, id).Scan(&attempts, &lastErr); err != nil || attempts != 1 || !strings.Contains(lastErr, "UNAVAILABLE") {
		t.Fatalf("退避重试 %d %q %v", attempts, lastErr, err)
	}
	e.commerce.reads["get_product"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return fact(strings.Replace(cupProduct, `"available":0`, `"available":8`, 1)), nil
	}
	e.due(t, id)
	if err := e.svc.RunChecks(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.Automation(ctx, p, id)
	if err != nil || got.Status != "completed" || len(e.notifier.sent()) != 1 || e.notifier.sent()[0].Title != "到货提醒：真空保温杯" {
		t.Fatalf("到货 %+v %v %v", got, e.notifier.sent(), err)
	}

	// 删除：任务、索引与记录一并删除。
	if err := e.svc.DeleteAutomation(ctx, p, id); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := e.db.QueryRow(`SELECT (SELECT COUNT(*) FROM automation_watch WHERE automation_id=?)+(SELECT COUNT(*) FROM automation_trigger WHERE automation_id=?)`, id, id).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("删除残留 %d %v", rows, err)
	}
	_, err = e.svc.Automation(ctx, p, id)
	wantCode(t, err, "NOT_FOUND")

	// 格式错误或未订阅的事件：永久失败，进入死信。
	for _, bad := range []mq.Envelope{envelope("X1", "stock.restocked", `{}`), envelope("X2", "order.paid", `{"order_no":"O1"}`), envelope("X3", "review.created", `{"shop_id":"9","rating":9}`)} {
		if err := e.svc.HandleEvent(ctx, bad); !errors.Is(err, mq.ErrPermanent) {
			t.Fatalf("%s 应为永久失败: %v", bad.EventType, err)
		}
	}
}

func TestLegacyTriggerTopicsIndependentOfLiveGroups(t *testing.T) {
	live := TriggerGroups
	t.Cleanup(func() { TriggerGroups = live })
	TriggerGroups = []TriggerGroup{{Name: "cg_agent_logistics", Topics: map[string]string{"vc_logistics": "new_tag"}}}
	old := LegacyTriggerTopics()
	if len(old) != 7 || old["vc_logistics"] != "updated || delivered || exception" || old["vc_order"] != "completed || closed" {
		t.Fatalf("实时订阅变更影响了原组的历史许可: %v", old)
	}
}

func TestPendingTradeClosedIsNotAShipmentEvent(t *testing.T) {
	s := &Service{}
	if err := s.HandleEvent(t.Context(), envelope("close", "order.closed", `{"trade_no":"T100"}`)); err != nil {
		t.Fatalf("未付款交易关闭不应进入物流跟进或死信: %v", err)
	}
	for _, payload := range []string{`{}`, `{"trade_no":""}`, `{"trade_no":123}`, `{"trade_no":"  "}`, `{"trade_no":"` + strings.Repeat("T", 33) + `"}`} {
		if err := s.HandleEvent(t.Context(), envelope("bad", "order.closed", payload)); !errors.Is(err, mq.ErrPermanent) {
			t.Errorf("缺少有效标识应报告永久错误: %s %v", payload, err)
		}
	}
}

func TestLogisticsFollowAutomation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	e.commerce.reads["get_order"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return fact(`{"order_no":"O100","status":"shipped","shop_name":"山野店","items":[{"order_item_id":"I1","title":"登机箱","image":"suitcase"}]}`), nil
	}
	quiet := int64(10)
	e.commerce.reads["get_tracking"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return withCard(fact(`{}`), card("tracking", time.Now().UTC(), `,"order_no":"O100","carrier":"顺丰速运","waybill_no":"SF1","status":"运输中","quiet_hours":`+strconv.FormatInt(quiet, 10)+`,"events":[{"description":"到达转运中心"}]`)), nil
	}
	r, prop := e.proposeAutomation(t, p, `{"kind":"logistics_follow","order_no":"O100","rationale":"物流两天没动"}`)
	if !strings.Contains(string(prop.Lines), "顺丰速运 SF1") {
		t.Fatalf("物流预览 %s", prop.Lines)
	}
	if v, err := e.svc.Decide(ctx, p, "user-session", prop.ID, prop.Version, "approve"); err != nil || !strings.Contains(string(v.Result), "物流跟进已开启") {
		t.Fatalf("确认 %+v %v", v, err)
	}
	list, err := e.svc.Automations(ctx, p)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	id := list[0].ID
	// 创建时安排 24 小时后的定时检查。
	var scheduled time.Time
	if err := e.db.QueryRow(`SELECT next_at FROM automation_check WHERE automation_id=? AND event_type='logistics.scheduled'`, id).Scan(&scheduled); err != nil || time.Until(scheduled) < 23*time.Hour {
		t.Fatalf("定时检查 %v %v", scheduled, err)
	}
	// 普通轨迹更新：48 小时后才到期核对。
	if err := e.svc.HandleEvent(ctx, envelope("L1", "logistics.updated", `{"order_no":"O100","event_time_ms":`+strconv.FormatInt(time.Now().UnixMilli(), 10)+`}`)); err != nil {
		t.Fatal(err)
	}
	var updateDue time.Time
	if err := e.db.QueryRow(`SELECT next_at FROM automation_check WHERE automation_id=? AND event_id='L1'`, id).Scan(&updateDue); err != nil || time.Until(updateDue) < 47*time.Hour {
		t.Fatalf("轨迹更新到期 %v %v", updateDue, err)
	}
	// 定时检查到期：轨迹 10 小时前更新过，不提醒，并安排下一次。
	if _, err := e.db.Exec(`UPDATE automation_check SET next_at=UTC_TIMESTAMP(3) WHERE automation_id=? AND event_type='logistics.scheduled'`, id); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RunChecks(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.outcomes(t, id); joined(got) != "skipped:物流有更新，无需提醒" || e.checks(t, id) != 2 {
		t.Fatalf("定时检查 %v %d", got, e.checks(t, id))
	}

	// 旧版本保存了完整事件。未使用的数值型交易号不影响同批两个到期任务。
	for _, legacy := range []struct{ event, facts string }{
		{"legacy", `{"order_no":"O100","trade_no":123}`},
		{"sibling", `{"order_no":"O100"}`},
	} {
		if _, err := e.db.Exec(`INSERT INTO automation_check(automation_id,event_id,event_type,facts,next_at) VALUES (?,?,'logistics.updated',?,UTC_TIMESTAMP(3))`, id, legacy.event, legacy.facts); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.RunChecks(ctx); err != nil {
		t.Fatal(err)
	}
	var processed int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM automation_trigger WHERE automation_id=? AND event_id IN ('legacy','sibling') AND outcome='skipped'`, id).Scan(&processed); err != nil || processed != 2 {
		t.Fatalf("同批历史记录应全部完成: %d %v", processed, err)
	}

	// 物流异常：提醒并在原对话里排一次后台运行，让助手查原因；运行标记为托管任务触发。
	if err := e.svc.HandleEvent(ctx, envelope("L2", "logistics.exception", `{"order_no":"O100"}`)); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RunChecks(ctx); err != nil {
		t.Fatal(err)
	}
	sent := e.notifier.sent()
	if len(sent) != 1 || sent[0].Link != "/assistant/"+stringID(r.ConversationID) {
		t.Fatalf("物流提醒 %+v", sent)
	}
	var runID int64
	var trigger, page string
	if err := e.db.QueryRow(`SELECT id,run_trigger,JSON_UNQUOTE(JSON_EXTRACT(page_context,'$.order_no')) FROM agent_run WHERE conversation_id=? AND status='queued'`, r.ConversationID).Scan(&runID, &trigger, &page); err != nil || trigger != "automation" || page != "O100" {
		t.Fatalf("后台运行 %s %s %v", trigger, page, err)
	}
	if active, err := e.svc.ActiveRun(ctx, p, r.ConversationID); err != nil || active != runID {
		t.Fatalf("会话活动运行 %d %v", active, err)
	}

	// 签收：任务自然完成。
	if err := e.svc.HandleEvent(ctx, envelope("L3", "logistics.delivered", `{"order_no":"O100"}`)); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RunChecks(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.Automation(ctx, p, id)
	if err != nil || got.Status != "completed" || got.History[0].Result != "订单已签收或已结束，物流跟进结束" {
		t.Fatalf("签收 %+v %v", got, err)
	}
}

// 终态事件还在另一个消费组排队时，旧异常已经到达核对器。
func TestLogisticsFollowLateException(t *testing.T) {
	for _, terminal := range []string{"completed", "closed", "delivered"} {
		t.Run(terminal, func(t *testing.T) {
			e := newEnv(t)
			ctx, p := t.Context(), buyer(1001)
			status := "shipped"
			events := `[{"status":"运输中"}]`
			e.commerce.reads["get_order"] = func(Authority, json.RawMessage) (ToolResult, error) {
				return fact(`{"order_no":"O100","status":"` + status + `","items":[{"order_item_id":"I1","title":"登机箱"}]}`), nil
			}
			e.commerce.reads["get_tracking"] = func(Authority, json.RawMessage) (ToolResult, error) {
				return withCard(fact(`{}`), card("tracking", time.Now().UTC(), `,"order_no":"O100","carrier":"顺丰","status":"运输中","quiet_hours":0,"events":`+events)), nil
			}
			r, prop := e.proposeAutomation(t, p, `{"kind":"logistics_follow","order_no":"O100","rationale":"跟进运单"}`)
			if _, err := e.svc.Decide(ctx, p, "user-session", prop.ID, prop.Version, "approve"); err != nil {
				t.Fatal(err)
			}
			if terminal == "delivered" {
				// 迟报的签收时间早于最新轨迹，此时订单仍可处于 shipped。
				events = `[{"status":"运输中"},{"status":"已签收"}]`
			} else {
				status = terminal
			}
			if err := e.svc.HandleEvent(ctx, envelope("old-exception", "logistics.exception", `{"order_no":"O100"}`)); err != nil {
				t.Fatal(err)
			}
			if err := e.svc.RunChecks(ctx); err != nil {
				t.Fatal(err)
			}
			var runs int
			if err := e.db.QueryRow("SELECT COUNT(*) FROM agent_run WHERE conversation_id=? AND run_trigger='automation'", r.ConversationID).Scan(&runs); err != nil {
				t.Fatal(err)
			}
			list, err := e.svc.Automations(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			if len(list) != 1 || list[0].Status != "completed" || list[0].TriggerCount != 0 || runs != 0 || len(e.notifier.sent()) != 0 {
				t.Fatalf("终态 %s，任务=%+v 后台运行=%d 通知=%d", terminal, list, runs, len(e.notifier.sent()))
			}
		})
	}
}

func TestMerchantAutomations(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	m := merchant(10, 100)
	v, err := e.svc.CreateAutomation(ctx, m, "k1", "stock_low", 10)
	if err != nil || v.Title != "库存预警" || v.RuleLabel != "任一规格可售 < 10 件" || v.Status != "active" {
		t.Fatalf("新建 %+v %v", v, err)
	}
	again, err := e.svc.CreateAutomation(ctx, m, "k1", "stock_low", 10)
	if err != nil || again.ID != v.ID {
		t.Fatalf("幂等重放 %+v %v", again, err)
	}
	_, err = e.svc.CreateAutomation(ctx, m, "k1", "stock_low", 20)
	wantCode(t, err, "IDEMPOTENCY_KEY_REUSED")
	_, err = e.svc.CreateAutomation(ctx, m, "k2", "bad_review", 4)
	wantCode(t, err, "INVALID_ARGUMENT")
	_, err = e.svc.CreateAutomation(ctx, m, "k2", "price_drop", 1)
	wantCode(t, err, "INVALID_ARGUMENT")
	_, err = e.svc.CreateAutomation(ctx, buyer(1), "k2", "stock_low", 1)
	wantCode(t, err, "PERMISSION_DENIED")
	_, err = e.svc.CreateAutomation(ctx, without(m, "inventory.read"), "k3", "stock_low", 1)
	wantCode(t, err, "PERMISSION_DENIED")
	review, err := e.svc.CreateAutomation(ctx, m, "k4", "bad_review", 2)
	if err != nil {
		t.Fatal(err)
	}
	timeout, err := e.svc.CreateAutomation(ctx, m, "k5", "aftersale_timeout", 12)
	if err != nil {
		t.Fatal(err)
	}

	available := int64(7)
	e.commerce.reads["get_inventory"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return fact(`{"sku_id":"K9","title":"收纳箱","spec_label":"20L","available":` + strconv.FormatInt(available, 10) + `}`), nil
	}
	e.commerce.reads["get_shop_product"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return fact(`{"spu_id":"P9","title":"收纳箱"}`), nil
	}
	deadline := time.Now().UTC().Add(5 * time.Hour)
	e.commerce.reads["get_aftersale"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return fact(`{"as_no":"A1","title":"收纳箱 · 10L","waiting_merchant":true,"merchant_deadline":` + mustJSON(deadline) + `}`), nil
	}
	events := []mq.Envelope{
		envelope("S1", "stock.low", `{"sku_id":"K9","shop_id":"100","available":7}`),
		envelope("S2", "review.created", `{"review_id":"RV1","spu_id":"P9","shop_id":"100","rating":4}`),
		envelope("S3", "review.created", `{"review_id":"RV2","spu_id":"P9","shop_id":"100","rating":1}`),
		envelope("S4", "aftersale.opened", `{"as_no":"A1","shop_id":"100","merchant_deadline":`+mustJSON(deadline)+`}`),
		envelope("S5", "stock.low", `{"sku_id":"K9","shop_id":"200"}`), // 别家店铺
	}
	for _, ev := range events {
		if err := e.svc.HandleEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.RunChecks(ctx); err != nil {
		t.Fatal(err)
	}
	sent := e.notifier.sent()
	if len(sent) != 3 {
		t.Fatalf("商家提醒 %+v", sent)
	}
	byTitle := map[string]Notice{}
	for _, n := range sent {
		if n.UserType != "merchant" || n.UserID != 10 {
			t.Fatalf("收件人 %+v", n)
		}
		byTitle[n.Title] = n
	}
	if n := byTitle["库存预警：收纳箱 · 20L"]; n.Type != "platform" || n.Body != "「收纳箱 · 20L」可售只剩 7 件，低于你设的 10 件，建议尽快补货。" {
		t.Fatalf("库存预警 %+v", byTitle)
	}
	if n := byTitle["差评提醒：1 星"]; n.Link != "/reviews" {
		t.Fatalf("差评 %+v", byTitle)
	}
	if n := byTitle["售后即将超时：「收纳箱 · 10L」"]; n.Type != "aftersale" || !strings.Contains(n.Body, "还剩 4 小时") {
		t.Fatalf("售后超时 %+v", byTitle)
	}
	if got := e.outcomes(t, review.ID); joined(got) != "skipped:4 星评价，未达提醒条件,fired:「收纳箱」1 星评价，已提醒" && joined(got) != "fired:「收纳箱」1 星评价，已提醒,skipped:4 星评价，未达提醒条件" {
		t.Fatalf("差评核对 %v", got)
	}
	// 同一规格 24 小时内不再提醒；权限被收回时暂停任务。
	if err := e.svc.HandleEvent(ctx, envelope("S6", "stock.low", `{"sku_id":"K9","shop_id":"100"}`)); err != nil {
		t.Fatal(err)
	}
	e.commerce.reads["get_aftersale"] = func(Authority, json.RawMessage) (ToolResult, error) { return ToolResult{}, errs.PermissionDenied }
	if err := e.svc.HandleEvent(ctx, envelope("S7", "aftersale.opened", `{"as_no":"A2","shop_id":"100","merchant_deadline":`+mustJSON(time.Now().UTC().Add(time.Hour))+`}`)); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RunChecks(ctx); err != nil {
		t.Fatal(err)
	}
	if len(e.notifier.sent()) != 3 {
		t.Fatalf("冷却 %v", e.outcomes(t, v.ID))
	}
	paused, err := e.svc.Automation(ctx, m, timeout.ID)
	if err != nil || paused.Status != "paused" {
		t.Fatalf("权限收回 %+v %v", paused, err)
	}
	// 同店其他员工看不到这位员工的提醒。
	if list, err := e.svc.Automations(ctx, merchant(11, 100)); err != nil || len(list) != 0 {
		t.Fatalf("其他员工 %+v %v", list, err)
	}
}

func TestAutomationNoticeDelivery(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	m := merchant(10, 100)
	v, err := e.svc.CreateAutomation(ctx, m, "k1", "stock_low", 10)
	if err != nil {
		t.Fatal(err)
	}
	e.commerce.reads["get_inventory"] = func(Authority, json.RawMessage) (ToolResult, error) {
		return fact(`{"title":"收纳箱","spec_label":"20L","available":3}`), nil
	}
	e.notifier.fail = errs.New(503, "UNAVAILABLE", "通知服务不可用")
	if err := e.svc.HandleEvent(ctx, envelope("N1", "stock.low", `{"sku_id":"K9","shop_id":"100"}`)); err != nil {
		t.Fatal(err)
	}
	// 核对已落定，投递失败原样上报，待下一轮补发；不会重复核对。
	if err := e.svc.RunChecks(ctx); err == nil || !strings.Contains(err.Error(), "UNAVAILABLE") {
		t.Fatalf("投递失败应上报 %v", err)
	}
	if e.checks(t, v.ID) != 0 {
		t.Fatal("核对记录应已删除")
	}
	e.notifier.fail = nil
	if err := e.svc.DeliverNotices(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeliverNotices(ctx); err != nil {
		t.Fatal(err)
	}
	if sent := e.notifier.sent(); len(sent) != 1 || sent[0].IdempotencyKey != "agent-automation:"+stringID(v.ID)+":N1" {
		t.Fatalf("补发 %+v", sent)
	}
	// 每个主体最多 50 个提醒。
	for i := range automationsPerOwner - 1 {
		if _, err := e.svc.CreateAutomation(ctx, m, "bulk-"+strconv.Itoa(i), "stock_low", 5); err != nil {
			t.Fatal(err)
		}
	}
	_, err = e.svc.CreateAutomation(ctx, m, "bulk-x", "stock_low", 5)
	wantCode(t, err, "AUTOMATION_LIMIT")
}
