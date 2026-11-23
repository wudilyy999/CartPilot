package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	llm "github.com/Zesadv7/voyacart-agent/services/llm-gateway"
)

// 准入：同一会话唯一活动运行、幂等键、用户并发上限、全局队列上限、委托身份不能发起对话、跨用户 404。
func TestStartAdmission(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	c, err := e.svc.CreateConversation(ctx, p, "挑杯子")
	if err != nil {
		t.Fatal(err)
	}
	first, err := e.svc.Start(ctx, p, c.ID, "key-1", "帮我挑一个保温杯", PageContext{Page: "home"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.svc.Start(ctx, p, c.ID, "key-1", "帮我挑一个保温杯", PageContext{Page: "home"})
	if err != nil || again.ID != first.ID || again.MessageID != first.MessageID {
		t.Fatalf("同一幂等键必须返回原运行: %+v %v", again, err)
	}
	_, err = e.svc.Start(ctx, p, c.ID, "key-1", "换个问题", PageContext{Page: "home"})
	wantCode(t, err, "IDEMPOTENCY_KEY_REUSED")
	_, err = e.svc.Start(ctx, p, c.ID, "key-2", "再问一句", PageContext{Page: "home"})
	wantCode(t, err, "RUN_IN_PROGRESS")
	_, err = e.svc.Start(ctx, buyer(2002), c.ID, "key-3", "越权", PageContext{})
	wantCode(t, err, "NOT_FOUND")
	agentAct := p
	agentAct.Act = "agent"
	_, err = e.svc.Start(ctx, agentAct, c.ID, "key-4", "委托身份不能开新运行", PageContext{})
	wantCode(t, err, "AGENT_SCOPE_DENIED")
	_, err = e.svc.Start(ctx, p, c.ID, "", "缺幂等键", PageContext{})
	wantCode(t, err, "INVALID_ARGUMENT")

	// 并发争抢同一会话：只有一个请求进入活动槽。
	c2, err := e.svc.CreateConversation(ctx, p, "并发")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := e.svc.Start(ctx, p, c2.ID, "race-"+strconv.Itoa(i), "并发发送", PageContext{})
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	ok, busy := 0, 0
	for err := range results {
		switch {
		case err == nil:
			ok++
		case errs.Is(err, errs.New(409, "RUN_IN_PROGRESS", "")):
			busy++
		default:
			t.Fatalf("意外错误: %v", err)
		}
	}
	if ok != 1 || busy != 7 {
		t.Fatalf("同一会话只能有一个活动运行: ok=%d busy=%d", ok, busy)
	}
	var active int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM agent_run WHERE conversation_id=? AND active_slot=1`, c2.ID).Scan(&active); err != nil || active != 1 {
		t.Fatalf("活动槽 %d %v", active, err)
	}

	// 用户已有两个活动运行，第三个会话被并发上限拒绝。
	c3, err := e.svc.CreateConversation(ctx, p, "第三个")
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Start(ctx, p, c3.ID, "key-5", "第三个运行", PageContext{})
	wantCode(t, err, "AGENT_CONCURRENCY")

	// 全局排队数达到上限时返回 503，不排无限队列。
	e.svc.QueueLimit = 2
	other := buyer(3003)
	c4, err := e.svc.CreateConversation(ctx, other, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Start(ctx, other, c4.ID, "key-6", "排不上", PageContext{})
	wantCode(t, err, "AGENT_BUSY")

	// 运行结束后释放活动槽，同一会话可以继续发送。
	if err := e.svc.Cancel(ctx, p, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Start(ctx, p, c.ID, "key-7", "取消后继续", PageContext{}); err != nil {
		t.Fatalf("取消后应释放活动槽: %v", err)
	}
	if _, err := e.svc.Claim(ctx, first.ID, "late-worker"); !errs.Is(err, LeaseLost) {
		t.Fatalf("已取消的排队运行不得被领取: %v", err)
	}
	if got := e.lastEvent(t, first.ID); got["type"] != "run.finished" || got["status"] != "cancelled" {
		t.Fatalf("排队取消事件 %+v", got)
	}
}

// 完整一轮：页面上下文由服务端重新查询、工具调用、电商卡片、消息落库、事件流续传与 SSE 转发。
func TestRunToolsCardsAndEventResume(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	e.commerce.reads["get_product"] = func(a Authority, args json.RawMessage) (ToolResult, error) {
		v := fact(`{"spu_id":"P1","title":"保温杯","price_cents":12900}`)
		v.Products = json.RawMessage(`[{"id":"P1","title":"保温杯"}]`)
		return v, nil
	}
	e.commerce.reads["compare_products"] = func(a Authority, args json.RawMessage) (ToolResult, error) {
		v := fact(`{"rows":2}`)
		v.Card = card("compare", time.Now().UTC(), `,"products":[],"rows":[],"pick":0,"pick_reason":"评分最高"`)
		return v, nil
	}
	e.model.script(
		reply(say("我查一下同类。"), call(0, "c1", "compare_products", `{"spu_ids":["P1","P2"]}`), end("tool_calls")),
		reply(say("P1 评分更高。"), end("stop")),
	)
	r := e.start(t, p, "这个杯子值不值", PageContext{Page: "product", ProductID: "P1"})
	e.execute(t, r)
	if status, code := e.status(t, r.ID); status != "succeeded" || code != "" {
		t.Fatalf("状态 %s %s", status, code)
	}
	want := "run.started,tool.started,products.presented,tool.finished,message.delta,tool.started,card.presented,tool.finished,message.delta,run.finished"
	if got := joined(e.eventTypes(t, r.ID)); got != want {
		t.Fatalf("事件顺序\n得到 %s\n期望 %s", got, want)
	}
	if e.commerce.readLog[0] != `get_product {"spu_id":"P1"}` {
		t.Fatalf("页面事实必须由服务端重新查询: %v", e.commerce.readLog)
	}
	for _, a := range e.commerce.authorities {
		if a.Principal.Act != "agent" || a.Principal.ID != p.ID || a.Token != "delegated:"+stringID(r.ID) || a.RunID != stringID(r.ID) {
			t.Fatalf("工具必须带委托身份: %+v", a)
		}
	}
	first := e.model.request(0)
	if first.CallID != stringID(r.ID)+":0" || first.Subject != p.Key() || first.Scene != "buyer_chat" || !strings.Contains(first.Messages[len(first.Messages)-1].Content, "服务端重新核对的当前页面数据") {
		t.Fatalf("首轮模型请求 %+v", first)
	}
	second := e.model.request(1)
	last := second.Messages[len(second.Messages)-1]
	if last.Role != "tool" || last.ToolCallID != "c1" || !strings.Contains(last.Content, "平台试算") {
		t.Fatalf("工具结果须回填给模型: %+v", last)
	}
	finished := e.lastEvent(t, r.ID)
	usage := finished["usage"].(map[string]any)
	if finished["status"] != "succeeded" || usage["tokens"] != float64(240) || usage["model_rounds"] != float64(2) {
		t.Fatalf("结束事件 %+v", finished)
	}
	msgs, err := e.svc.Messages(ctx, p, r.ConversationID)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("消息 %+v %v", msgs, err)
	}
	m := msgs[1]
	if m.Content != "我查一下同类。P1 评分更高。" || len(m.Tools) != 2 || len(m.Cards) != 1 || len(m.Products) == 0 || m.RunStatus != "succeeded" {
		t.Fatalf("助手消息必须带回工具、卡片与状态: %+v", m)
	}

	// 事件从 MySQL 投递到 Redis Stream；重复投递按序号去重。
	if err := e.svc.Publish(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE agent_run_event SET delivered=0 WHERE run_id=?`, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Publish(ctx); err != nil {
		t.Fatal(err)
	}
	key := e.prefix + "run:" + stringID(r.ID)
	if n, err := e.rdb.XLen(ctx, key).Result(); err != nil || n != 10 {
		t.Fatalf("重复投递不得重复写入: %d %v", n, err)
	}
	if ttl, err := e.rdb.TTL(ctx, key).Result(); err != nil || ttl <= 0 || ttl > 24*time.Hour {
		t.Fatalf("结束后保留 24 小时: %v %v", ttl, err)
	}
	all, done, err := e.svc.Events(ctx, p, r.ID, "", 0)
	if err != nil || !done || len(all) != 10 || all[0].ID != "1-0" {
		t.Fatalf("全部事件 %d done=%v err=%v", len(all), done, err)
	}
	rest, done, err := e.svc.Events(ctx, p, r.ID, all[3].ID, 0)
	if err != nil || !done || len(rest) != 6 || rest[0].ID != "5-0" || rest[0].Type != "message.delta" {
		t.Fatalf("续传 %+v done=%v err=%v", rest, done, err)
	}
	var data map[string]any
	if err := json.Unmarshal(rest[0].Data, &data); err != nil || data["type"] != "message.delta" || data["message_id"] != stringID(r.MessageID) {
		t.Fatalf("事件数据须带 type 与 message_id: %s", rest[0].Data)
	}
	none, done, err := e.svc.Events(ctx, p, r.ID, "10-0", 0)
	if err != nil || !done || len(none) != 0 {
		t.Fatalf("读到末尾 %v %v", done, err)
	}
	_, _, err = e.svc.Events(ctx, p, r.ID, "abc", 0)
	wantCode(t, err, "INVALID_ARGUMENT")
	_, _, err = e.svc.Events(ctx, p, r.ID, "11-0", 0)
	wantCode(t, err, "INVALID_ARGUMENT")
	_, _, err = e.svc.Events(ctx, buyer(2002), r.ID, "", 0)
	wantCode(t, err, "NOT_FOUND")

	// 受信网关转发 SSE：Last-Event-ID 续传，读完终态后关闭。
	// Redis 丢失终帧时仍从已提交的 SQL 读取原序号与内容。
	if err := e.rdb.XDel(ctx, key, "10-0").Err(); err != nil {
		t.Fatal(err)
	}
	p.BuyerSessionID, _, err = auth.NewSessions(e.rdb, e.prefix, auth.Buyer).Create(ctx, p.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(e.svc.StreamHandler("internal-secret"))
	defer server.Close()
	req, err := http.NewRequest("GET", server.URL+"/internal/runs/"+stringID(r.ID)+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer internal-secret")
	req.Header.Set("X-Principal", mustJSON(p))
	req.Header.Set("Last-Event-ID", "8-0")
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" || !strings.HasPrefix(string(body), "id: 9-0\nevent: message.delta\n") || !strings.Contains(string(body), "id: 10-0\nevent: run.finished\n") {
		t.Fatalf("SSE %d %q", resp.StatusCode, body)
	}
	req.Header.Set("Authorization", "Bearer wrong")
	resp, err = server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("内部密钥错误应拒绝: %d", resp.StatusCode)
	}
	if _, err := e.db.Exec(`DELETE FROM agent_run_event WHERE run_id=? AND seq=10`, r.ID); err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer internal-secret")
	resp, err = server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 410 {
		t.Fatalf("终帧在 SQL 和 Redis 均丢失，应返回 410: %d", resp.StatusCode)
	}
}

// worker 通过 Redis 消费组领取运行并执行完毕。
func TestWorkerConsumesQueue(t *testing.T) {
	e := newEnv(t)
	e.model.script(reply(say("你好"), end("stop")))
	r := e.start(t, buyer(1001), "你好", PageContext{Page: "home"})
	if err := e.svc.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.svc.Work(ctx, "worker-a") }()
	waitFor(t, "worker 执行完运行", func() bool { s, _ := e.status(t, r.ID); return s == "succeeded" })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("worker 退出 %v", err)
	}
	if n, err := e.rdb.XLen(context.Background(), e.prefix+"agent:runs").Result(); err != nil || n != 0 {
		t.Fatalf("处理完的队列项应确认并删除: %d %v", n, err)
	}

	// 进程停机：取消 worker 时在途模型调用随之取消，运行以 interrupted 收尾，队列消息仍被确认，不会再次领取。
	started := make(chan struct{})
	stopped := make(chan error, 1)
	e.model.script(block(started, stopped))
	r2 := e.start(t, buyer(1001), "第二个问题", PageContext{Page: "home"})
	if err := e.svc.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	go func() { done <- e.svc.Work(ctx, "worker-b") }()
	<-started
	cancel()
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Fatalf("停机应取消在途模型调用: %v", err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("worker 退出 %v", err)
	}
	if status, _ := e.status(t, r2.ID); status != "interrupted" {
		t.Fatalf("停机中断的运行应为 interrupted: %s", status)
	}
	pending, err := e.rdb.XPending(context.Background(), e.prefix+"agent:runs", "workers").Result()
	if err != nil || pending.Count != 0 {
		t.Fatalf("停机后不得留下未确认的队列项: %+v %v", pending, err)
	}
}

// 租约与 fence：旧 worker 失去租约后的写入一律拒绝；扫描任务把失联运行标为 interrupted，不重放模型。
func TestLeaseFenceAndRecover(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	r := e.start(t, p, "看看物流", PageContext{Page: "home"})
	live := e.claim(t, r)
	if live.Fence != 1 || live.Status != "running" {
		t.Fatalf("领取 %+v", live)
	}
	if _, err := e.svc.Claim(ctx, r.ID, "worker-b"); !errs.Is(err, LeaseLost) {
		t.Fatalf("重复领取必须失败: %v", err)
	}
	if err := e.svc.Emit(ctx, live, "message.delta", map[string]any{"delta": "已写入"}); err != nil {
		t.Fatal(err)
	}
	if got := e.eventTypes(t, r.ID); joined(got) != "run.started,message.delta" {
		t.Fatalf("事件 %v", got)
	}
	var started map[string]any
	var b []byte
	if err := e.db.QueryRow(`SELECT payload FROM agent_run_event WHERE run_id=? AND seq=1`, r.ID).Scan(&b); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &started); err != nil || started["type"] != "run.started" || started["run_id"] != stringID(r.ID) {
		t.Fatalf("run.started 必须带 type: %s", b)
	}
	if _, err := e.db.Exec(`UPDATE agent_run SET lease_until=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=?`, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Emit(ctx, live, "message.delta", map[string]any{"delta": "过期写入"}); !errs.Is(err, LeaseLost) {
		t.Fatalf("过期租约写事件 %v", err)
	}
	if err := e.svc.Heartbeat(ctx, live); !errs.Is(err, LeaseLost) {
		t.Fatalf("过期租约续约 %v", err)
	}
	if err := e.svc.Finish(ctx, live, "succeeded", "", runUsage{}); !errs.Is(err, LeaseLost) {
		t.Fatalf("过期租约写终态 %v", err)
	}
	if err := e.svc.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if status, _ := e.status(t, r.ID); status != "interrupted" {
		t.Fatalf("失联运行应为 interrupted: %s", status)
	}
	if got := e.lastEvent(t, r.ID); got["type"] != "run.finished" || got["status"] != "interrupted" {
		t.Fatalf("中断事件 %+v", got)
	}
	msgs, err := e.svc.Messages(ctx, p, r.ConversationID)
	if err != nil || msgs[1].Content != "已写入" || msgs[1].RunStatus != "interrupted" {
		t.Fatalf("过期写入不得落库: %+v %v", msgs, err)
	}
	var fence int64
	if err := e.db.QueryRow(`SELECT fence FROM agent_run WHERE id=?`, r.ID).Scan(&fence); err != nil || fence != 2 {
		t.Fatalf("恢复后 fence 前进 %d %v", fence, err)
	}
	if _, err := e.svc.Claim(ctx, r.ID, "worker-c"); !errs.Is(err, LeaseLost) {
		t.Fatalf("中断运行不得被重新领取: %v", err)
	}

	// 在途运行失去租约：模型调用上下文被取消，旧 worker 不写终态，由扫描收尾。
	started2 := make(chan struct{})
	stopped := make(chan error, 1)
	e.model.script(block(started2, stopped))
	r2 := e.start(t, p, "第二个问题", PageContext{Page: "home"})
	live2 := e.claim(t, r2)
	result := make(chan error, 1)
	go func() { result <- e.svc.ExecuteRun(ctx, live2) }()
	<-started2
	if _, err := e.db.Exec(`UPDATE agent_run SET lease_until=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=?`, r2.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-stopped:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("模型调用应被取消: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("失去租约后模型调用未被取消")
	}
	if err := <-result; err != nil {
		t.Fatalf("旧 worker 失去租约应安静退出: %v", err)
	}
	if status, _ := e.status(t, r2.ID); status != "running" {
		t.Fatalf("旧 worker 不得写终态: %s", status)
	}
	if err := e.svc.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if status, _ := e.status(t, r2.ID); status != "interrupted" {
		t.Fatalf("扫描后 %s", status)
	}
}

// 用户取消在途运行：取消传到模型请求上下文，运行以 cancelled 结束。
func TestCancelInFlightModel(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	started := make(chan struct{})
	stopped := make(chan error, 1)
	e.model.script(block(started, stopped))
	r := e.start(t, p, "慢慢想", PageContext{Page: "home"})
	live := e.claim(t, r)
	result := make(chan error, 1)
	go func() { result <- e.svc.ExecuteRun(ctx, live) }()
	<-started
	if err := e.svc.Cancel(ctx, buyer(2002), r.ID); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他人不能取消: %v", err)
	}
	if err := e.svc.Cancel(ctx, p, r.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-stopped:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("模型上下文 %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消未传到在途模型调用")
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if status, _ := e.status(t, r.ID); status != "cancelled" {
		t.Fatalf("状态 %s", status)
	}
	if got := e.lastEvent(t, r.ID); got["status"] != "cancelled" {
		t.Fatalf("结束事件 %+v", got)
	}
	if err := e.svc.Cancel(ctx, p, r.ID); err != nil {
		t.Fatalf("重复取消应幂等: %v", err)
	}
}

// 工具权限与参数：缺少委托范围、跨角色工具、Schema 不符都不调用平台；连续三次错误结束运行。
func TestToolScopeAndSchema(t *testing.T) {
	e := newEnv(t)
	p := without(buyer(1001), "cart.read")
	e.model.script(reply(
		call(0, "a", "view_cart", `{}`),
		call(1, "b", "list_low_stock", `{}`),
		call(2, "c", "get_product", `{"spu_id":"P1","price_cents":1}`),
		end("tool_calls"),
	))
	r := e.start(t, p, "看看购物车", PageContext{Page: "home"})
	e.execute(t, r)
	if status, code := e.status(t, r.ID); status != "failed" || code != "TOOL_ERRORS_EXHAUSTED" {
		t.Fatalf("状态 %s %s", status, code)
	}
	if got := joined(e.toolCodes(t, r.ID)); got != "view_cart:failed:AGENT_SCOPE_DENIED,list_low_stock:failed:AGENT_SCOPE_DENIED,get_product:failed:INVALID_ARGUMENT" {
		t.Fatalf("工具结果 %s", got)
	}
	if e.commerce.count("read") != 0 {
		t.Fatalf("越权或非法参数不得调用平台: %v", e.commerce.readLog)
	}
	names := map[string]bool{}
	for _, tool := range e.model.request(0).Tools {
		names[tool.Function.Name] = true
	}
	if names["view_cart"] || names["list_low_stock"] || names["propose_price_changes"] || !names["get_product"] || !names["propose_cart_changes"] {
		t.Fatalf("提供给模型的工具须按角色与范围过滤: %v", names)
	}
	for name := range names {
		if strings.Contains(name, "pay") || strings.Contains(name, "refund") || strings.Contains(name, "ship") || name == "create_order" {
			t.Fatalf("不得出现直接交易工具: %s", name)
		}
	}
}

// 循环保护与事实校验：同参数连续三次被阻止；过期事实、错配卡片不进入对话。
func TestToolLoopGuardAndFacts(t *testing.T) {
	e := newEnv(t)
	e.commerce.reads["get_product"] = func(Authority, json.RawMessage) (ToolResult, error) { return fact(`{"spu_id":"P1"}`), nil }
	e.commerce.reads["compare_products"] = func(Authority, json.RawMessage) (ToolResult, error) {
		v := fact(`{}`)
		v.Card = card("compare", time.Now().UTC().Add(-10*time.Minute), "")
		return v, nil
	}
	e.commerce.reads["get_tracking"] = func(Authority, json.RawMessage) (ToolResult, error) {
		v := fact(`{}`)
		v.Card = card("savings", time.Now().UTC(), "")
		return v, nil
	}
	e.commerce.reads["get_reviews"] = func(Authority, json.RawMessage) (ToolResult, error) {
		v := fact(`{}`)
		v.VerifiedAt = time.Time{}
		return v, nil
	}
	same := `{"spu_id":"P1"}`
	e.model.script(
		reply(call(0, "a", "get_product", same), call(1, "b", "get_product", same), call(2, "c", "get_product", same), end("tool_calls")),
		reply(call(0, "d", "compare_products", `{"spu_ids":["P1","P2"]}`), call(1, "e", "get_product", `{"spu_id":"P2"}`), call(2, "f", "get_tracking", `{"order_no":"O1"}`), call(3, "g", "get_product", `{"spu_id":"P3"}`), call(4, "h", "get_reviews", `{"spu_id":"P1"}`), end("tool_calls")),
		reply(say("证据不足，无法给出价格。"), end("stop")),
	)
	r := e.start(t, buyer(1001), "比较一下", PageContext{Page: "home"})
	e.execute(t, r)
	if status, code := e.status(t, r.ID); status != "succeeded" || code != "" {
		t.Fatalf("状态 %s %s", status, code)
	}
	want := "get_product:succeeded:,get_product:succeeded:,get_product:failed:TOOL_LOOP_BLOCKED,compare_products:failed:TOOL_FACTS_INVALID,get_product:succeeded:,get_tracking:failed:TOOL_CARD_INVALID,get_product:succeeded:,get_reviews:failed:TOOL_FACTS_INVALID"
	if got := joined(e.toolCodes(t, r.ID)); got != want {
		t.Fatalf("工具结果\n得到 %s\n期望 %s", got, want)
	}
	for _, kind := range e.eventTypes(t, r.ID) {
		if kind == "card.presented" {
			t.Fatal("不合格卡片不得推送")
		}
	}
}

// 模型异常：工具调用未正常结束、提供方 usage 非法都让运行失败，不当作成功回答。
func TestModelProtocolFailures(t *testing.T) {
	e := newEnv(t)
	e.model.script(reply(call(0, "a", "get_product", `{"spu_id":"P1"}`), end("stop")))
	r := e.start(t, buyer(1001), "问题一", PageContext{Page: "home"})
	e.execute(t, r)
	if status, code := e.status(t, r.ID); status != "failed" || code != "MODEL_FINISH_INVALID" {
		t.Fatalf("状态 %s %s", status, code)
	}
	e.model.script(func(_ context.Context, _ llm.Request, emit func(llm.Chunk) error) (*llm.Usage, error) {
		if err := emit(chunk(end("stop"))); err != nil {
			return nil, err
		}
		return &llm.Usage{Input: 1, Output: 1, Total: 5}, nil
	})
	r2 := e.start(t, buyer(1001), "问题二", PageContext{Page: "home"})
	e.execute(t, r2)
	if status, code := e.status(t, r2.ID); status != "failed" || code != "AGENT_RUN_FAILED" {
		t.Fatalf("状态 %s %s", status, code)
	}
	e.model.script(reply(say("超长"), end("length")))
	r3 := e.start(t, buyer(1001), "问题三", PageContext{Page: "home"})
	e.execute(t, r3)
	if status, _ := e.status(t, r3.ID); status != "budget_exhausted" {
		t.Fatalf("输出截断按预算耗尽处理: %s", status)
	}
}

// 跨用户与跨店铺：会话、运行、事件、消息一律按 404 处理。
func TestCrossOwnerIsolation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	m := merchant(10, 100)
	r := e.start(t, m, "看看补货", PageContext{Page: "dashboard"})
	for _, other := range []Principal{merchant(10, 200), merchant(11, 100), buyer(10)} {
		if _, err := e.svc.Conversation(ctx, other, r.ConversationID); !errs.Is(err, errs.NotFound) {
			t.Fatalf("%s 会话 %v", other.Key(), err)
		}
		if _, err := e.svc.Messages(ctx, other, r.ConversationID); !errs.Is(err, errs.NotFound) {
			t.Fatalf("%s 消息 %v", other.Key(), err)
		}
		if _, err := e.svc.GetRun(ctx, other, r.ID); !errs.Is(err, errs.NotFound) {
			t.Fatalf("%s 运行 %v", other.Key(), err)
		}
		if _, _, err := e.svc.Events(ctx, other, r.ID, "", 0); !errs.Is(err, errs.NotFound) {
			t.Fatalf("%s 事件 %v", other.Key(), err)
		}
		if list, err := e.svc.Conversations(ctx, other, 0); err != nil || len(list) != 0 {
			t.Fatalf("%s 列表 %v %v", other.Key(), list, err)
		}
	}
	noAssistant := without(m, "assistant.use")
	if _, err := e.svc.Conversations(ctx, noAssistant, 0); !errs.Is(err, errs.PermissionDenied) {
		t.Fatalf("没有助手权限 %v", err)
	}
	broken := m
	broken.ShopID = 0
	if _, err := e.svc.Conversations(ctx, broken, 0); !errs.Is(err, errs.Unauthenticated) {
		t.Fatalf("商家主体缺店铺 %v", err)
	}
}
