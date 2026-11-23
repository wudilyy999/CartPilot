package llmgateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

// 本文件用 httptest 扮演 OpenAI 兼容的提供方；配额、限流、熔断用真实 Redis，调用账本用真实 MySQL。

func streamFixture(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"正式回答\"}}]}\n\n")
	fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3,\"total_tokens\":15,\"prompt_tokens_details\":{\"cached_tokens\":4}}}\n\n")
	fmt.Fprint(w, "data: [DONE]\n\n")
}
func request(id string) Request {
	return Request{CallID: id, RunID: "101", Subject: "buyer:1:0", Scene: "buyer_chat", Messages: []Message{{Role: "user", Content: "请查询正式商品"}}, MaxTokens: 16}
}

// upstream 是一个模拟模型；fail 非 0 时返回该 HTTP 状态，否则返回完整流。
type upstream struct {
	calls  atomic.Int64
	fail   atomic.Int64
	server *httptest.Server
}

func newUpstream(t *testing.T, handle func(u *upstream, w http.ResponseWriter, r *http.Request)) *upstream {
	u := &upstream{}
	if handle == nil {
		handle = func(u *upstream, w http.ResponseWriter, r *http.Request) {
			if s := u.fail.Load(); s != 0 {
				http.Error(w, "upstream failure", int(s))
				return
			}
			streamFixture(w)
		}
	}
	u.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.calls.Add(1)
		handle(u, w, r)
	}))
	t.Cleanup(u.server.Close)
	return u
}
func (u *upstream) endpoint(label string) Endpoint {
	return Endpoint{Label: label, Provider: "fixture-" + label, BaseURL: u.server.URL, APIKey: "key-" + label, Model: "id-" + label, RPM: 600, InputMicrosPerMillion: 1000000, OutputMicrosPerMillion: 2000000, CachedMicrosPerMillion: 100000}
}

func newGateway(t *testing.T, primary Endpoint, fallback *Endpoint) *Gateway {
	t.Helper()
	db := testkit.MySQL(t, "migrations")
	rdb, prefix := testkit.Redis(t)
	route := Route{Primary: primary.Label, FirstTokenTimeout: 5 * time.Second, MaxOutput: 4096, DailyTokens: 100000}
	endpoints := map[string]Endpoint{primary.Label: primary}
	if fallback != nil {
		route.Fallback = fallback.Label
		endpoints[fallback.Label] = *fallback
	}
	only := route
	only.Fallback = ""
	return &Gateway{DB: db, Redis: rdb, Provider: &Provider{Client: &http.Client{}}, Config: Config{
		Prefix: prefix, Endpoints: endpoints, MinuteTokens: 1000000,
		Routes:  map[string]Route{"buyer_chat": route, "merchant_chat": only},
		Breaker: Breaker{Failures: 5, Window: time.Minute, OpenFor: time.Minute},
	}}
}

type ledger struct {
	Status, Scene, Provider, Model string
	Attempts                       int
	Reserved                       int64
	Total, Cost                    *int64
}

func (g *Gateway) ledger(t *testing.T, id string) ledger {
	t.Helper()
	var l ledger
	if err := g.DB.QueryRow(`SELECT status,scene,provider,model,attempts,reserved_tokens,total_tokens,cost_micros FROM llm_call WHERE call_id=?`, id).Scan(&l.Status, &l.Scene, &l.Provider, &l.Model, &l.Attempts, &l.Reserved, &l.Total, &l.Cost); err != nil {
		t.Fatal(err)
	}
	return l
}

// charged 返回某场景下该主体今天计入配额的 token。
func (g *Gateway) charged(t *testing.T, scene string) int64 {
	t.Helper()
	n, err := g.Redis.Get(context.Background(), g.Config.Prefix+"{llm}:day:"+time.Now().UTC().Format("20060102")+":"+scene+":"+request("x").Subject).Int64()
	if err != nil {
		t.Fatal(err)
	}
	return n
}
func discard(Chunk) error { return nil }

func wantCode(t *testing.T, err error, code string) *errs.Error {
	t.Helper()
	e, ok := errs.As(err)
	if !ok || e.Code != code {
		t.Fatalf("期望错误码 %s，实际 %v", code, err)
	}
	return e
}

func TestMissingKeyIsUnavailableWithoutProviderOrDatabase(t *testing.T) {
	g := &Gateway{Config: Config{
		Endpoints: map[string]Endpoint{"real-model": {Label: "real-model", BaseURL: "https://unused.invalid/v1", Model: "real-model", RPM: 60}},
		Routes:    map[string]Route{"buyer_chat": {Primary: "real-model", FirstTokenTimeout: time.Second, MaxOutput: 4096, DailyTokens: 1000}},
	}}
	_, err := g.Stream(context.Background(), request("missing"), func(Chunk) error { t.Fatal("不得返回伪模型分片"); return nil })
	if !errs.Is(err, Unavailable) || g.Available() {
		t.Fatalf("missing key: %v", err)
	}
	other := request("scene")
	other.Scene = "unknown"
	_, err = g.Stream(context.Background(), other, discard)
	wantCode(t, err, "INVALID_ARGUMENT")
}

func TestProviderHTTPProtocolAndUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-provider-key" {
			t.Errorf("错误上游请求 %s", r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["model"] != "configured-model" || body["stream"] != true || body["max_tokens"] != float64(16) {
			t.Errorf("请求不匹配: %#v", body)
		}
		streamFixture(w)
	}))
	defer server.Close()
	p := Provider{Client: server.Client()}
	count := 0
	u, err := p.Stream(context.Background(), Endpoint{BaseURL: server.URL + "/v1", APIKey: "test-provider-key", Model: "configured-model"}, request("protocol"), func(c Chunk) error { count++; return nil })
	if err != nil || count != 3 || u.Total != 15 || u.Details.Cached != 4 {
		t.Fatalf("usage=%+v count=%d err=%v", u, count, err)
	}
}

func TestProviderCancelsInFlightHTTP(t *testing.T) {
	disconnected := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"开始\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(disconnected)
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := Provider{Client: server.Client()}
	_, err := p.Stream(ctx, Endpoint{BaseURL: server.URL, APIKey: "fixture", Model: "configured"}, request("cancel"), func(Chunk) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel err=%v", err)
	}
	select {
	case <-disconnected:
	case <-time.After(2 * time.Second):
		t.Fatal("取消未传递到 HTTP 提供方")
	}
}

func TestProviderRejectsTruncatedMissingUsageAndStreamErrors(t *testing.T) {
	cases := map[string]string{
		"truncated":     `data: {"choices":[{"index":0,"delta":{"content":"partial"}}]}` + "\n\n",
		"missing_usage": `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n",
		"stream_error":  `data: {"error":{"message":"provider failure"}}` + "\n\n",
		"invalid_usage": `data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":1}}` + "\n\ndata: [DONE]\n\n",
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, payload)
			}))
			defer server.Close()
			p := Provider{Client: server.Client()}
			if _, err := p.Stream(context.Background(), Endpoint{BaseURL: server.URL, APIKey: "fixture", Model: "m"}, request(name), discard); err == nil {
				t.Fatal("不完整流不得成功")
			}
		})
	}
}

func TestSSEMultilineAndCRLF(t *testing.T) {
	var data string
	err := ReadSSE(strings.NewReader(":keepalive\r\ndata: one\r\ndata: two\r\n\r\n"), func(s string) error { data = s; return nil })
	if err != nil || data != "one\ntwo" {
		t.Fatalf("data=%q err=%v", data, err)
	}
}

// 账本与配额：成功调用按提供方 usage 结算；同一调用号不重放；配额按场景与主体计算；内部 HTTP 流与错误体往返。
func TestGatewayRealRedisQuotaAndMySQLLedger(t *testing.T) {
	ctx := context.Background()
	up := newUpstream(t, nil)
	g := newGateway(t, up.endpoint("primary"), nil)
	u, err := g.Stream(ctx, request("ledger"), discard)
	if err != nil || u.Total != 15 {
		t.Fatalf("usage=%+v err=%v", u, err)
	}
	l := g.ledger(t, "ledger")
	if l.Status != "succeeded" || l.Scene != "buyer_chat" || l.Provider != "fixture-primary" || l.Model != "primary" || l.Attempts != 1 || *l.Total != 15 || *l.Cost != 15 {
		t.Fatalf("账本 %+v", l)
	}
	if g.charged(t, "buyer_chat") != 15 {
		t.Fatalf("结算后只计提供方 usage: %d", g.charged(t, "buyer_chat"))
	}
	_, err = g.Stream(ctx, request("ledger"), discard)
	if err == nil || up.calls.Load() != 1 {
		t.Fatalf("重用调用号不得重放: calls=%d err=%v", up.calls.Load(), err)
	}

	route := g.Config.Routes["buyer_chat"]
	route.DailyTokens = 15
	g.Config.Routes["buyer_chat"] = route
	_, err = g.Stream(ctx, request("denied"), discard)
	wantCode(t, err, "LLM_QUOTA_EXCEEDED")
	if up.calls.Load() != 1 || g.ledger(t, "denied").Status != "quota_denied" {
		t.Fatalf("超配额不得调用提供方: %d", up.calls.Load())
	}
	merchant := request("merchant")
	merchant.Scene = "merchant_chat"
	if _, err := g.Stream(ctx, merchant, discard); err != nil {
		t.Fatalf("配额按场景分开计算: %v", err)
	}

	httpGateway := httptest.NewServer(g.Handler("internal-test"))
	defer httpGateway.Close()
	client := Client{BaseURL: httpGateway.URL, Secret: "internal-test", HTTP: httpGateway.Client()}
	_, err = client.Stream(ctx, request("http-denied"), discard)
	if e := wantCode(t, err, "LLM_QUOTA_EXCEEDED"); e.Status != 429 {
		t.Fatalf("内部流须带回错误体与状态: %+v", e)
	}
	route.DailyTokens = 100000
	g.Config.Routes["buyer_chat"] = route
	u, err = client.Stream(ctx, request("http"), discard)
	if err != nil || u.Total != 15 {
		t.Fatalf("真实内部流 usage=%+v err=%v", u, err)
	}
	client.Secret = "wrong"
	_, err = client.Stream(ctx, request("unauthorized"), discard)
	if !errs.Is(err, Unavailable) || up.calls.Load() != 3 {
		t.Fatalf("内部鉴权 err=%v calls=%d", err, up.calls.Load())
	}

	// A-AI-01 计量与 A-AI-02 路由读侧。
	meters, err := g.Metering(ctx, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Meter{}
	for _, m := range meters {
		got[m.Scene] = m
	}
	b := got["buyer_chat"]
	if len(meters) != 2 || b.Calls != 4 || b.Succeeded != 2 || b.Rejected != 2 || b.InputTokens != 24 || b.OutputTokens != 6 || b.CachedTokens != 8 || b.CostMicros != 30 || b.Model != "primary" || got["merchant_chat"].Succeeded != 1 {
		t.Fatalf("计量 %+v", meters)
	}
	_, err = g.Metering(ctx, time.Now(), time.Now().Add(-time.Hour))
	wantCode(t, err, "INVALID_ARGUMENT")
	req, err := http.NewRequest("GET", httpGateway.URL+"/routes", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer internal-test")
	resp, err := httpGateway.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取路由 HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Items) != 2 {
		t.Fatalf("路由数量 %d", len(payload.Items))
	}
	for i, scene := range []string{"buyer_chat", "merchant_chat"} {
		want := map[string]any{
			"scene": scene, "primary": "primary", "max_output": float64(4096),
			"timeout_ms": float64(5000), "daily_quota_tokens": float64(100000),
			"breaker": "closed", "available": true,
		}
		for key, value := range want {
			if got := payload.Items[i][key]; got != value {
				t.Errorf("场景 %s 字段 %s = %v，预期 %v", scene, key, got, value)
			}
		}
	}
}

// 有限重试：只在提供方未产生任何内容、以 429 拒绝时换备用模型；没有备用时对同一模型重试一次；最多两次。
func TestGatewayFallbackAndRetry(t *testing.T) {
	ctx := context.Background()
	primary, backup := newUpstream(t, nil), newUpstream(t, nil)
	primary.fail.Store(429)
	fb := backup.endpoint("backup")
	g := newGateway(t, primary.endpoint("primary"), &fb)
	if _, err := g.Stream(ctx, request("fallback"), discard); err != nil {
		t.Fatal(err)
	}
	l := g.ledger(t, "fallback")
	if primary.calls.Load() != 1 || backup.calls.Load() != 1 || l.Status != "succeeded" || l.Model != "backup" || l.Provider != "fixture-backup" || l.Attempts != 2 || g.charged(t, "buyer_chat") != 15 {
		t.Fatalf("切备用 %+v primary=%d backup=%d charged=%d", l, primary.calls.Load(), backup.calls.Load(), g.charged(t, "buyer_chat"))
	}

	// 商家场景只有一个模型：429 后对同一模型重试一次成功。
	once := newUpstream(t, func(u *upstream, w http.ResponseWriter, r *http.Request) {
		if u.calls.Load() == 1 {
			http.Error(w, "busy", 429)
			return
		}
		streamFixture(w)
	})
	g.Config.Endpoints["once"] = once.endpoint("once")
	g.Config.Routes["merchant_chat"] = Route{Primary: "once", FirstTokenTimeout: 5 * time.Second, MaxOutput: 4096, DailyTokens: 100000}
	m := request("retry")
	m.Scene = "merchant_chat"
	if _, err := g.Stream(ctx, m, discard); err != nil || once.calls.Load() != 2 || g.ledger(t, "retry").Attempts != 2 {
		t.Fatalf("同模型重试一次 calls=%d err=%v", once.calls.Load(), err)
	}

	// 两次都被拒绝：LLM_UNAVAILABLE，预占全部退回。
	once.fail.Store(500)
	g.Config.Routes["merchant_chat"] = Route{Primary: "primary", FirstTokenTimeout: 5 * time.Second, MaxOutput: 4096, DailyTokens: 100000}
	m.CallID = "exhausted"
	before := primary.calls.Load()
	_, err := g.Stream(ctx, m, discard)
	wantCode(t, err, "LLM_UNAVAILABLE")
	if primary.calls.Load() != before+2 || g.ledger(t, "exhausted").Status != "unavailable" || g.charged(t, "merchant_chat") != 15 {
		t.Fatalf("重试耗尽 calls=%d %+v charged=%d", primary.calls.Load()-before, g.ledger(t, "exhausted"), g.charged(t, "merchant_chat"))
	}

	// 400 表示请求本身不合法：不重试、不切备用、不计入熔断，预占退回。
	primary.fail.Store(400)
	before, backupBefore := primary.calls.Load(), backup.calls.Load()
	_, err = g.Stream(ctx, request("bad-request"), discard)
	if e := wantCode(t, err, "LLM_UNAVAILABLE"); e.Details["provider_status"] != 400 {
		t.Fatalf("400 %+v", e)
	}
	if primary.calls.Load() != before+1 || backup.calls.Load() != backupBefore || g.charged(t, "buyer_chat") != 15 {
		t.Fatalf("400 不重试 primary=%d backup=%d charged=%d", primary.calls.Load()-before, backup.calls.Load()-backupBefore, g.charged(t, "buyer_chat"))
	}
}

// 熔断：连续失败打开后不再调用该模型，直接走备用；全部打开时返回 LLM_UNAVAILABLE；半开成功关闭，半开失败立即重新打开。
func TestGatewayCircuitBreaker(t *testing.T) {
	ctx := context.Background()
	primary, backup := newUpstream(t, nil), newUpstream(t, nil)
	primary.fail.Store(429)
	fb := backup.endpoint("backup")
	g := newGateway(t, primary.endpoint("primary"), &fb)
	g.Config.Breaker = Breaker{Failures: 2, Window: time.Minute, OpenFor: 400 * time.Millisecond}
	state := func() string {
		s, err := g.breakerState(ctx, "primary")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for i := 0; i < 3; i++ {
		if _, err := g.Stream(ctx, request(fmt.Sprintf("open-%d", i)), discard); err != nil {
			t.Fatal(err)
		}
	}
	if primary.calls.Load() != 2 || backup.calls.Load() != 3 || state() != "open" || g.ledger(t, "open-2").Attempts != 1 {
		t.Fatalf("熔断打开后应跳过主模型 primary=%d backup=%d state=%s", primary.calls.Load(), backup.calls.Load(), state())
	}
	routes, err := g.Routes(ctx)
	if err != nil || routes[0].Scene != "buyer_chat" || routes[0].Breaker != "open" {
		t.Fatalf("路由须显示熔断状态 %+v %v", routes, err)
	}
	m := request("all-open")
	m.Scene = "merchant_chat"
	_, err = g.Stream(ctx, m, discard)
	wantCode(t, err, "LLM_UNAVAILABLE")
	if primary.calls.Load() != 2 || g.ledger(t, "all-open").Attempts != 0 {
		t.Fatalf("全部熔断时不得调用提供方 %d", primary.calls.Load())
	}

	time.Sleep(450 * time.Millisecond)
	if state() != "half_open" {
		t.Fatalf("到期后应半开: %s", state())
	}
	primary.fail.Store(0)
	if _, err := g.Stream(ctx, request("probe-ok"), discard); err != nil || g.ledger(t, "probe-ok").Model != "primary" || state() != "closed" {
		t.Fatalf("半开成功应关闭 %v %s", err, state())
	}

	primary.fail.Store(429)
	for i := 0; i < 2; i++ {
		if _, err := g.Stream(ctx, request(fmt.Sprintf("reopen-%d", i)), discard); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(450 * time.Millisecond)
	if _, err := g.Stream(ctx, request("probe-fail"), discard); err != nil {
		t.Fatal(err)
	}
	if state() != "open" {
		t.Fatalf("半开期间一次失败应立即重新打开: %s", state())
	}
}

// 限流与首包超时：主模型达到每分钟请求上限时走备用；首包超时不重试（消费未知），保留预占并计入熔断。
func TestGatewayRateLimitAndFirstTokenTimeout(t *testing.T) {
	ctx := context.Background()
	primary, backup := newUpstream(t, nil), newUpstream(t, nil)
	p := primary.endpoint("primary")
	p.RPM = 1
	fb := backup.endpoint("backup")
	g := newGateway(t, p, &fb)
	for i := 0; i < 2; i++ {
		if _, err := g.Stream(ctx, request(fmt.Sprintf("rpm-%d", i)), discard); err != nil {
			t.Fatal(err)
		}
	}
	if primary.calls.Load() != 1 || backup.calls.Load() != 1 || g.ledger(t, "rpm-1").Model != "backup" {
		t.Fatalf("限流后走备用 primary=%d backup=%d", primary.calls.Load(), backup.calls.Load())
	}

	slow := newUpstream(t, func(u *upstream, w http.ResponseWriter, r *http.Request) {
		// 读完请求体后服务端才会感知客户端断开。
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	g.Config.Endpoints["slow"] = slow.endpoint("slow")
	g.Config.Routes["buyer_chat"] = Route{Primary: "slow", Fallback: "backup", FirstTokenTimeout: 200 * time.Millisecond, MaxOutput: 4096, DailyTokens: 100000}
	before := g.charged(t, "buyer_chat")
	start := time.Now()
	_, err := g.Stream(ctx, request("timeout"), discard)
	if e := wantCode(t, err, "LLM_TIMEOUT"); e.Status != 504 || time.Since(start) > 3*time.Second {
		t.Fatalf("首包超时 %+v %v", e, time.Since(start))
	}
	l := g.ledger(t, "timeout")
	if slow.calls.Load() != 1 || backup.calls.Load() != 1 || l.Status != "outcome_unknown" || l.Total != nil || g.charged(t, "buyer_chat") != before+l.Reserved {
		t.Fatalf("超时不重试并保留预占 %+v backup=%d charged=%d", l, backup.calls.Load(), g.charged(t, "buyer_chat")-before)
	}
	n, err := g.Redis.Get(ctx, g.breakerKeys("slow")[0]).Int()
	if err != nil || n != 1 {
		t.Fatalf("超时计入熔断 %d %v", n, err)
	}
}

// 已经输出内容后中断：不重试、不切备用，消费未知时保留预占。
func TestGatewayUnknownConsumptionKeepsReservation(t *testing.T) {
	cut := newUpstream(t, func(u *upstream, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n")
	})
	backup := newUpstream(t, nil)
	fb := backup.endpoint("backup")
	g := newGateway(t, cut.endpoint("primary"), &fb)
	chunks := 0
	_, err := g.Stream(context.Background(), request("unknown"), func(Chunk) error { chunks++; return nil })
	if err == nil || chunks != 1 {
		t.Fatalf("截断应失败 %v %d", err, chunks)
	}
	l := g.ledger(t, "unknown")
	if backup.calls.Load() != 0 || l.Status != "outcome_unknown" || l.Total != nil || g.charged(t, "buyer_chat") != l.Reserved {
		t.Fatalf("未知账本 %+v backup=%d charge=%d", l, backup.calls.Load(), g.charged(t, "buyer_chat"))
	}
}

func TestGatewayAllowsOneConcurrentHalfOpenProbe(t *testing.T) {
	ctx := t.Context()
	entered, release := make(chan struct{}), make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	primary := newUpstream(t, func(u *upstream, w http.ResponseWriter, r *http.Request) {
		if u.calls.Load() == 1 {
			close(entered)
		}
		select {
		case <-r.Context().Done():
			return
		case <-release:
			streamFixture(w)
		}
	})
	backup := newUpstream(t, nil)
	fallback := backup.endpoint("backup")
	g := newGateway(t, primary.endpoint("primary"), &fallback)
	if err := g.Redis.Set(ctx, g.breakerKeys("primary")[2], "1", 0).Err(); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, err := g.Stream(ctx, request("probe-first"), discard); result <- err }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("半开探测未启动")
	}
	other := *g
	if _, err := other.Stream(ctx, request("probe-second"), discard); err != nil {
		t.Fatal(err)
	}
	if primary.calls.Load() != 1 || backup.calls.Load() != 1 {
		t.Fatalf("半开只允许一个探测，主模型 %d，备用 %d", primary.calls.Load(), backup.calls.Load())
	}
	close(release)
	released = true
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if state, err := g.breakerState(ctx, "primary"); err != nil || state != "closed" {
		t.Fatalf("探测成功后状态 %s %v", state, err)
	}
}

func TestGatewayProxyFailureRetainsUnknownUsageWithoutRetry(t *testing.T) {
	primary, backup := newUpstream(t, nil), newUpstream(t, nil)
	primary.fail.Store(502)
	fallback := backup.endpoint("backup")
	g := newGateway(t, primary.endpoint("primary"), &fallback)
	if _, err := g.Stream(t.Context(), request("proxy-unknown"), discard); err == nil {
		t.Fatal("代理未交付首包应返回失败")
	}
	l := g.ledger(t, "proxy-unknown")
	if primary.calls.Load() != 1 || backup.calls.Load() != 0 || l.Status != "outcome_unknown" || l.Total != nil ||
		g.charged(t, "buyer_chat") != l.Reserved {
		t.Fatalf("代理故障触发了重复调用或释放了未知用量 %+v", l)
	}
}
