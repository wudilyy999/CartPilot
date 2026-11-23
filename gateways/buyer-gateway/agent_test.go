package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/network/standard"
	kitex "github.com/cloudwego/kitex/server"
	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/agent/agentservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	agent "github.com/Zesadv7/voyacart-agent/services/agent"
)

func TestAgentBuyerHTTPKitexAndEventResume(t *testing.T) {
	h := newCartHarness(t)
	ctx := context.Background()
	db := testkit.MySQL(t, "../../services/agent/migrations")
	rdb, prefix := h.state.rdb.(redis.UniversalClient), h.state.prefix
	ids, err := idgen.New(7)
	if err != nil {
		t.Fatal(err)
	}
	paid := time.Now().Add(-4 * time.Hour).UnixMilli()
	h.state.orders = &mockOrders{detail: &order.OrderDetail{PaidAtMs: &paid, Summary: &order.OrderSummary{
		OrderNo: "O1", ShopName: "测试店铺", Status: "paid", Lines: []*order.OrderLine{{Id: 7, Title: "测试商品"}},
	}}}
	h.state.agentHTTP.key = "test-agent-key"
	internalURL := startBuyerHTTP(t, func(hz *server.Hertz) { registerInternalRoutes(hz, h.state) })
	client := &http.Client{Timeout: 3 * time.Second}
	commerce := &agent.HTTPCommerce{BaseURL: internalURL, ServiceSecret: "test-agent-key", Client: client}
	delegator := &agent.HTTPDelegator{BaseURL: internalURL, ServiceSecret: "test-agent-key", Client: client}
	svc := agent.New(db, rdb, prefix, ids, commerce, delegator, nil)
	addr := startKitex(t, func(ln net.Listener) kitex.Server {
		return agentservice.NewServer(&agent.RPC{Service: svc}, rpc.ServerOptions(ln)...)
	})
	h.state.agent = agentservice.MustNewClient("agent", downstream(addr)...)
	upstream := httptest.NewServer(svc.StreamHandler("test-agent-key"))
	t.Cleanup(upstream.Close)
	origin, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	h.state.agentHTTP = agentHTTPConfig{origin: origin, key: "test-agent-key", client: upstream.Client()}

	create := h.do("POST", "/agent/conversations", "new-conversation", map[string]string{"title": "测试会话"})
	var conv struct{ ID string }
	if create.Code != 201 || json.Unmarshal(create.Body.Bytes(), &conv) != nil || conv.ID == "" {
		t.Fatalf("创建会话：%d %s", create.Code, create.Body)
	}
	p := buyerPrincipal(42)
	for range 50 {
		if _, err := svc.CreateConversation(ctx, p, "分页测试"); err != nil {
			t.Fatal(err)
		}
	}
	page := h.do("GET", "/agent/conversations", "", nil)
	var list struct {
		Cursor string `json:"next_cursor"`
		More   bool   `json:"has_more"`
		Items  []struct{ ID string }
	}
	if page.Code != 200 || json.Unmarshal(page.Body.Bytes(), &list) != nil || !list.More || len(list.Items) != 50 {
		t.Fatalf("会话第一页：%d %s", page.Code, page.Body)
	}
	last := h.do("GET", "/agent/conversations?cursor="+list.Cursor, "", nil)
	if last.Code != 200 || json.Unmarshal(last.Body.Bytes(), &list) != nil || list.More || len(list.Items) != 1 || list.Items[0].ID != conv.ID {
		t.Fatalf("会话续页：%d %s", last.Code, last.Body)
	}

	path := "/agent/conversations/" + conv.ID + "/runs"
	payload := map[string]any{"text": "测试内容", "context": map[string]string{"page": "cart"}}
	start := h.do("POST", path, "run-1", payload)
	var run struct {
		ID string `json:"run_id"`
	}
	if start.Code != 202 || json.Unmarshal(start.Body.Bytes(), &run) != nil || run.ID == "" {
		t.Fatalf("启动运行：%d %s", start.Code, start.Body)
	}
	runID, err := agentID(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := svc.GetRun(ctx, p, runID)
	if err != nil || stored.Principal.BuyerSessionID == "" {
		t.Fatalf("运行未绑定登录会话：%v", err)
	}
	grant, err := delegator.Issue(ctx, stored.Principal, run.ID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	delegated := stored.Principal
	delegated.Act = "agent"
	authority := agent.Authority{Principal: delegated, RunID: run.ID, Token: grant}
	if got, err := commerce.Read(ctx, authority, "get_order", json.RawMessage(`{"order_no":"O1"}`)); err != nil || !strings.Contains(string(got.Data), `"order_no":"O1"`) {
		t.Fatalf("委托查询订单：%s %v", got.Data, err)
	}
	authority.RunID += "9"
	if _, err := commerce.Read(ctx, authority, "get_order", json.RawMessage(`{"order_no":"O1"}`)); !errs.Is(err, errs.AgentScopeDenied) {
		t.Fatalf("其它运行复用委托：%v", err)
	}
	insightPath := "/agent/insights?page=order&order_no=O1"
	if insight := h.do("GET", insightPath, "", nil); insight.Code != 200 || !strings.Contains(insight.Body.String(), "商家正在备货") {
		t.Fatalf("页面提示：%d %s", insight.Code, insight.Body)
	}
	if replay := h.do("POST", path, "run-1", payload); replay.Code != 202 || replay.Body.String() != start.Body.String() {
		t.Fatalf("运行幂等：%d %s", replay.Code, replay.Body)
	}
	if second := h.do("POST", path, "run-2", payload); second.Code != 409 || !strings.Contains(second.Body.String(), "RUN_IN_PROGRESS") {
		t.Fatalf("会话并发：%d %s", second.Code, second.Body)
	}
	owner := h.header
	h.as(43)
	if refusal := h.do("GET", insightPath, "", nil); refusal.Code != 404 {
		t.Fatalf("跨买家页面提示：%d %s", refusal.Code, refusal.Body)
	}
	eventsPath := "/agent/runs/" + run.ID + "/events"
	if refusal := h.do("GET", eventsPath, "", nil, ut.Header{Key: "X-Principal", Value: `{"id":"42","role":"buyer","act":"user","scopes":["assistant.use"]}`}); refusal.Code != 404 {
		t.Fatalf("跨买家订阅：%d %s", refusal.Code, refusal.Body)
	}
	if refusal := h.do("GET", "/agent/conversations/"+conv.ID, "", nil); refusal.Code != 404 {
		t.Fatalf("跨买家会话：%d %s", refusal.Code, refusal.Body)
	}
	h.header = owner
	if cancel := h.do("POST", "/agent/runs/"+run.ID+"/cancel", "cancel-1", nil); cancel.Code != 202 {
		t.Fatalf("取消运行：%d %s", cancel.Code, cancel.Body)
	}
	if err := svc.Publish(ctx); err != nil {
		t.Fatal(err)
	}
	events := h.do("GET", eventsPath, "", nil)
	if events.Code != 200 || !strings.Contains(events.Body.String(), "id: 1-0\nevent: run.finished") {
		t.Fatalf("运行事件：%d %s", events.Code, events.Body)
	}
	if resume := h.do("GET", eventsPath, "", nil, ut.Header{Key: "Last-Event-ID", Value: "1-0"}); resume.Code != 200 || resume.Body.Len() != 0 {
		t.Fatalf("已读事件不重放：%d %s", resume.Code, resume.Body)
	}
	if invalid := h.do("GET", eventsPath, "", nil, ut.Header{Key: "Last-Event-ID", Value: "100-0"}); invalid.Code != 400 {
		t.Fatalf("越界游标：%d %s", invalid.Code, invalid.Body)
	}

	// 验证已建立的订阅，而不只是入口鉴权。旧会话下线后，即使同一买家重新登录，旧连接也不能收到终帧。
	listen := h.do("POST", path, "live-stream", payload)
	var live struct {
		ID string `json:"run_id"`
	}
	if listen.Code != 202 || json.Unmarshal(listen.Body.Bytes(), &live) != nil {
		t.Fatalf("启动订阅运行：%d %s", listen.Code, listen.Body)
	}
	publicURL := startBuyerHTTP(t, func(hz *server.Hertz) { registerRoutes(hz, h.state) })
	req, err := http.NewRequest(http.MethodGet, publicURL+routePrefix+"/agent/runs/"+live.ID+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", owner.Value)
	res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	reader := bufio.NewReader(res.Body)
	if line, err := reader.ReadString('\n'); err != nil || res.StatusCode != 200 || line != ": heartbeat\n" {
		t.Fatalf("旧会话尚未开始订阅：%d %q %v", res.StatusCode, line, err)
	}
	if revoked, err := h.state.sessions.Revoke(ctx, p.ID, stored.Principal.BuyerSessionID); err != nil || !revoked {
		t.Fatalf("下线测试会话：%v", err)
	}
	h.as(p.ID)
	if hit := h.do("POST", "/agent/runs/"+live.ID+"/cancel", "live-cancel", nil); hit.Code != 202 {
		t.Fatalf("同一买家从新会话停止运行：%d %s", hit.Code, hit.Body)
	}
	if tail, err := io.ReadAll(reader); err != nil || strings.Contains(string(tail), "run.finished") {
		t.Fatalf("旧连接收到下线后的事件：%q %v", tail, err)
	}
	if fresh := h.do("GET", "/agent/runs/"+live.ID+"/events", "", nil); fresh.Code != 200 || !strings.Contains(fresh.Body.String(), "run.finished") {
		t.Fatalf("新会话未从 SQL 读到已提交的终态：%d %s", fresh.Code, fresh.Body)
	}
	authority.RunID = run.ID
	if _, err := commerce.Read(ctx, authority, "get_order", json.RawMessage(`{"order_no":"O1"}`)); !errs.Is(err, errs.Unauthenticated) {
		t.Fatalf("已撤销会话继续使用委托：%v", err)
	}
}

func startBuyerHTTP(t *testing.T, register func(*server.Hertz)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hz := server.New(server.WithListener(ln), server.WithTransport(standard.NewTransporter))
	register(hz)
	run := make(chan error, 1)
	go func() { run <- hz.Run() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := hz.Shutdown(ctx); err != nil {
			t.Error(err)
		}
		if err := <-run; err != nil {
			t.Error(err)
		}
	})
	return "http://" + ln.Addr().String()
}

func TestAgentStreamConfigRejectsUnsafeOrigin(t *testing.T) {
	for _, origin := range []string{"//internal", "file:///tmp", "https://user:pass@internal", "https://internal/path", "https://internal/?q=1"} {
		env := config.FromMap(map[string]string{
			"VC_AGENT_SERVICE_ADDR": "agent:9015", "VC_AGENT_SSE_URL": origin, "VC_AGENT_INTERNAL_KEY_FILE": "/test-key",
		}, map[string][]byte{"/test-key": []byte("test")})
		if _, err := agentHTTPFromEnv(env); err == nil {
			t.Fatalf("接受不合法源地址：%s", origin)
		}
	}
}
