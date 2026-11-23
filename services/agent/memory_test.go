package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// insertMemory 直接写入一条记忆，模拟历史会话里已记下的偏好。
func (e *env) insertMemory(t *testing.T, p Principal, id int64, content string) {
	t.Helper()
	if _, err := e.db.Exec(`INSERT INTO agent_memory(id,owner_key,content,source_conversation_id,source_message_id) VALUES (?,?,?,1,1)`, id, p.Key(), content); err != nil {
		t.Fatal(err)
	}
}

func contents(list []Memory) string {
	out := []string{}
	for _, m := range list {
		out = append(out, m.Content)
	}
	return joined(out)
}

// 长期偏好：只记用户本轮原话里明确说过的；同内容去重；注入不超过 10 条；跨用户与委托身份不能删除；满 50 条拒绝。
func TestPreferenceMemory(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)

	e.model.script(
		reply(
			call(0, "a", "remember_preference", `{"content":"衣服穿 L 码","quote":"我穿 L 码"}`),
			call(1, "b", "remember_preference", `{"content":"喜欢红色","quote":"我喜欢红色"}`),
			call(2, "c", "remember_preference", `{"content":"衣服穿 L 码","quote":"记住我穿 L 码"}`),
			end("tool_calls"),
		),
		reply(say("记住了。"), end("stop")),
	)
	r1 := e.start(t, p, "记住我穿 L 码，别给我推荐亮色", PageContext{Page: "home"})
	e.execute(t, r1)
	if got := joined(e.toolCodes(t, r1.ID)); got != "remember_preference:succeeded:,remember_preference:failed:PREFERENCE_NOT_EXPLICIT,remember_preference:succeeded:" {
		t.Fatalf("记忆工具结果 %s", got)
	}
	list, err := e.svc.Memories(ctx, p)
	if err != nil || contents(list) != "衣服穿 L 码" {
		t.Fatalf("同内容只记一条，未明确说过的不记: %+v %v", list, err)
	}
	saved := list[0]
	var conv, msg int64
	if err := e.db.QueryRow(`SELECT source_conversation_id,source_message_id FROM agent_memory WHERE id=?`, saved.ID).Scan(&conv, &msg); err != nil || conv != r1.ConversationID || msg != r1.UserMessageID {
		t.Fatalf("记忆须带来源会话与消息: %d %d %v", conv, msg, err)
	}
	b, err := json.Marshal(map[string]any{"items": list})
	if err != nil || !strings.Contains(string(b), `"id":"`+stringID(saved.ID)+`"`) {
		t.Fatalf("记忆 ID 须按字符串输出，与前端 AssistantMemory 一致: %s %v", b, err)
	}

	// 另有 11 条旧记忆：注入上下文只取最近 10 条；forget 只能删本人的。
	for i := int64(1); i <= 11; i++ {
		e.insertMemory(t, p, i, fmt.Sprintf("偏好-%02d", i))
	}
	other := buyer(2002)
	e.insertMemory(t, other, 999, "别人的偏好")
	e.model.script(
		reply(
			call(0, "a", "recall_preferences", `{}`),
			call(1, "b", "forget_preference", `{"memory_id":"`+stringID(saved.ID)+`"}`),
			call(2, "c", "forget_preference", `{"memory_id":"999"}`),
			call(3, "d", "forget_preference", `{"memory_id":"abc"}`),
			end("tool_calls"),
		),
		reply(say("已忘掉尺码。"), end("stop")),
	)
	r2 := e.start(t, p, "忘掉我的尺码", PageContext{Page: "home"})
	e.execute(t, r2)
	first := e.model.request(2)
	injected := first.Messages[1]
	if first.Messages[0].Role != "system" || injected.Role != "user" || !strings.Contains(injected.Content, "长期偏好") {
		t.Fatalf("偏好须紧跟系统提示注入: %+v", first.Messages[:2])
	}
	for _, want := range []string{"衣服穿 L 码", "偏好-11", "偏好-03"} {
		if !strings.Contains(injected.Content, want) {
			t.Fatalf("缺少最近的偏好 %s: %s", want, injected.Content)
		}
	}
	if strings.Contains(injected.Content, "偏好-02") || strings.Contains(injected.Content, "偏好-01") || strings.Contains(injected.Content, "别人的偏好") {
		t.Fatalf("注入不超过 10 条且只含本人: %s", injected.Content)
	}
	if got := joined(e.toolCodes(t, r2.ID)); got != "recall_preferences:succeeded:,forget_preference:succeeded:,forget_preference:failed:NOT_FOUND,forget_preference:failed:INVALID_ARGUMENT" {
		t.Fatalf("工具结果 %s", got)
	}
	var recalled string
	if err := e.db.QueryRow(`SELECT result FROM agent_tool_call WHERE run_id=? AND seq=1`, r2.ID).Scan(&recalled); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recalled, "偏好-01") || !strings.Contains(recalled, "助手记忆") || strings.Contains(recalled, "别人的偏好") {
		t.Fatalf("recall 返回本人全部偏好并标明来源: %s", recalled)
	}
	list, err = e.svc.Memories(ctx, p)
	if err != nil || len(list) != 11 || strings.Contains(contents(list), "衣服穿 L 码") {
		t.Fatalf("忘掉后不再出现: %s %v", contents(list), err)
	}
	if list, err := e.svc.Memories(ctx, other); err != nil || contents(list) != "别人的偏好" {
		t.Fatalf("别人的记忆不受影响: %+v %v", list, err)
	}

	// 用户在“助手记忆”页删除：只能删本人的，委托身份不能删。
	wantCode(t, e.svc.DeleteMemory(ctx, other, 1), "NOT_FOUND")
	delegated := p
	delegated.Act = "agent"
	wantCode(t, e.svc.DeleteMemory(ctx, delegated, 1), "AGENT_SCOPE_DENIED")
	if err := e.svc.DeleteMemory(ctx, p, 1); err != nil {
		t.Fatal(err)
	}
	wantCode(t, e.svc.DeleteMemory(ctx, p, 1), "NOT_FOUND")
	wantCode(t, e.svc.DeleteMemory(ctx, without(p, "assistant.use"), 2), "PERMISSION_DENIED")

	// 满 50 条后拒绝新记忆，提示用户先删除。
	for i := int64(100); i < 140; i++ {
		e.insertMemory(t, p, i, fmt.Sprintf("旧偏好-%d", i))
	}
	e.model.script(reply(call(0, "a", "remember_preference", `{"content":"不吃香菜","quote":"我不吃香菜"}`), end("tool_calls")), reply(say("记忆已满。"), end("stop")))
	r3 := e.start(t, p, "我不吃香菜，记一下", PageContext{Page: "home"})
	e.execute(t, r3)
	if got := joined(e.toolCodes(t, r3.ID)); got != "remember_preference:failed:MEMORY_LIMIT" {
		t.Fatalf("满额 %s", got)
	}

	// 商家没有记忆工具，也不注入买家偏好。
	tools, err := toolsFor(merchant(3001, 88))
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if strings.Contains(tool.Function.Name, "preference") {
			t.Fatalf("商家不应有偏好工具: %s", tool.Function.Name)
		}
	}
}

// 地址摘要：平台多给的收件人、手机号与详细地址不进工具记录，也不交给模型。
func TestAddressSummary(t *testing.T) {
	e := newEnv(t)
	calls := 0
	e.commerce.reads["list_addresses"] = func(Authority, json.RawMessage) (ToolResult, error) {
		calls++
		if calls == 2 {
			return fact(`{"items":[{"id":"A3","is_default":false}]}`), nil
		}
		return fact(`{"items":[{"id":"A1","region":"上海市浦东新区","is_default":true,"receiver":"张三","phone":"13800001234","detail":"世纪大道 100 号 1 室"},{"id":"A2","region":"浙江省杭州市西湖区","is_default":false,"receiver":"李四","phone":"13900005678","detail":"文三路 1 号"}]}`), nil
	}
	e.model.script(reply(call(0, "a", "list_addresses", `{}`), end("tool_calls")), reply(say("默认寄到上海。"), end("stop")))
	r := e.start(t, buyer(1001), "寄到哪", PageContext{Page: "home"})
	e.execute(t, r)
	var stored string
	if err := e.db.QueryRow(`SELECT result FROM agent_tool_call WHERE run_id=?`, r.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	toModel := e.model.request(1).Messages[len(e.model.request(1).Messages)-1].Content
	for _, s := range []string{stored, toModel} {
		if !strings.Contains(s, "默认地址：上海市浦东新区") || !strings.Contains(s, "A2") {
			t.Fatalf("缺少地址摘要: %s", s)
		}
		for _, secret := range []string{"张三", "李四", "13800001234", "1390000", "世纪大道", "文三路"} {
			if strings.Contains(s, secret) {
				t.Fatalf("地址敏感字段泄漏 %s: %s", secret, s)
			}
		}
	}

	e.model.script(reply(call(0, "a", "list_addresses", `{}`), end("tool_calls")), reply(say("地址暂时查不到。"), end("stop")))
	r2 := e.start(t, buyer(1001), "再查一次地址", PageContext{Page: "home"})
	e.execute(t, r2)
	if got := joined(e.toolCodes(t, r2.ID)); got != "list_addresses:failed:TOOL_RESULT_INVALID" {
		t.Fatalf("缺字段的地址结果须拒绝: %s", got)
	}
}

// B-AG-11：只能对本人会话里的助手回复反馈，重复提交以最后一次为准。
func TestFeedback(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	e.model.script(reply(say("这款保温杯评分 4.8。"), end("stop")))
	r := e.start(t, p, "这杯子怎么样", PageContext{Page: "home"})
	e.execute(t, r)
	msgs, err := e.svc.Messages(ctx, p, r.ConversationID)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("消息 %+v %v", msgs, err)
	}
	userMsg, answer := msgs[0].ID, msgs[1].ID

	if err := e.svc.Feedback(ctx, p, answer, "up", ""); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Feedback(ctx, p, answer, "down", "评分说错了"); err != nil {
		t.Fatal(err)
	}
	var n int
	var rating, reason string
	var run int64
	if err := e.db.QueryRow(`SELECT COUNT(*),MAX(rating),MAX(reason),MAX(run_id) FROM agent_feedback WHERE message_id=?`, answer).Scan(&n, &rating, &reason, &run); err != nil {
		t.Fatal(err)
	}
	if n != 1 || rating != "down" || reason != "评分说错了" || run != r.ID {
		t.Fatalf("反馈 %d %s %s %d", n, rating, reason, run)
	}

	wantCode(t, e.svc.Feedback(ctx, buyer(2002), answer, "up", ""), "NOT_FOUND")
	wantCode(t, e.svc.Feedback(ctx, merchant(1001, 88), answer, "up", ""), "NOT_FOUND")
	wantCode(t, e.svc.Feedback(ctx, p, userMsg, "up", ""), "NOT_FOUND")
	wantCode(t, e.svc.Feedback(ctx, p, answer, "meh", ""), "INVALID_ARGUMENT")
	wantCode(t, e.svc.Feedback(ctx, p, answer, "down", strings.Repeat("长", 201)), "INVALID_ARGUMENT")
	delegated := p
	delegated.Act = "agent"
	wantCode(t, e.svc.Feedback(ctx, delegated, answer, "up", ""), "AGENT_SCOPE_DENIED")
	if err := e.svc.Feedback(ctx, p, answer, "down", strings.Repeat("长", 200)); err != nil {
		t.Fatal(err)
	}
	var updated time.Time
	if err := e.db.QueryRow(`SELECT updated_at FROM agent_feedback WHERE message_id=?`, answer).Scan(&updated); err != nil || updated.IsZero() {
		t.Fatalf("更新时间 %v %v", updated, err)
	}
}
