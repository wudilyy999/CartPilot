package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	llm "github.com/Zesadv7/voyacart-agent/services/llm-gateway"
	"github.com/redis/go-redis/v9"
)

// 本文件提供集成测试共用的假平台端口与脚本化模型；数据库与 Redis 均为 testkit 启动的真实容器。

var buyerScopes = []string{"assistant.use", "product.read", "cart.read", "coupon.read", "order.read", "aftersale.read", "address.read", "cart.write", "checkout.write", "coupon.write", "aftersale.write", "automation.write"}
var merchantScopes = []string{"assistant.use", "product.read", "data.read", "order.read", "aftersale.read", "inventory.read", "product.write", "inventory.write", "automation.write"}

func buyer(id int64) Principal {
	return Principal{ID: id, Role: "buyer", Act: "user", Scopes: buyerScopes, BuyerSessionID: "test-buyer-session"}
}
func merchant(id, shop int64) Principal {
	return Principal{ID: id, Role: "merchant", ShopID: shop, Act: "user", Scopes: merchantScopes}
}
func without(p Principal, scope string) Principal {
	out := p
	out.Scopes = nil
	for _, s := range p.Scopes {
		if s != scope {
			out.Scopes = append(out.Scopes, s)
		}
	}
	return out
}

type fakeCommerce struct {
	mu          sync.Mutex
	reads       map[string]func(Authority, json.RawMessage) (ToolResult, error)
	readLog     []string
	authorities []Authority
	previewArgs []string
	preview     func(string, json.RawMessage) (Preview, error)
	execs       []Execution
	execAuth    []Authority
	execute     func(Execution) (Outcome, error)
	lookups     []string
	lookup      func(string, string, string) (Outcome, error)
}

func (f *fakeCommerce) Read(_ context.Context, a Authority, name string, args json.RawMessage) (ToolResult, error) {
	f.mu.Lock()
	f.readLog = append(f.readLog, name+" "+string(args))
	f.authorities = append(f.authorities, a)
	h := f.reads[name]
	f.mu.Unlock()
	if h == nil {
		return ToolResult{}, ToolUnavailable
	}
	return h(a, args)
}
func (f *fakeCommerce) Preview(_ context.Context, a Authority, kind string, args json.RawMessage) (Preview, error) {
	f.mu.Lock()
	f.previewArgs = append(f.previewArgs, kind+" "+string(args))
	f.authorities = append(f.authorities, a)
	f.mu.Unlock()
	return f.preview(kind, args)
}
func (f *fakeCommerce) Execute(_ context.Context, a Authority, in Execution) (Outcome, error) {
	f.mu.Lock()
	f.execs = append(f.execs, in)
	f.execAuth = append(f.execAuth, a)
	h := f.execute
	f.mu.Unlock()
	return h(in)
}
func (f *fakeCommerce) Lookup(_ context.Context, owner, kind, key string) (Outcome, error) {
	f.mu.Lock()
	f.lookups = append(f.lookups, owner+" "+key)
	h := f.lookup
	f.mu.Unlock()
	return h(owner, kind, key)
}
func (f *fakeCommerce) count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch kind {
	case "read":
		return len(f.readLog)
	case "exec":
		return len(f.execs)
	case "lookup":
		return len(f.lookups)
	}
	panic(kind)
}

type fakeNotifier struct {
	mu      sync.Mutex
	notices []Notice
	fail    error
}

func (n *fakeNotifier) Notify(_ context.Context, v Notice) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.fail != nil {
		return n.fail
	}
	n.notices = append(n.notices, v)
	return nil
}
func (n *fakeNotifier) sent() []Notice {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]Notice(nil), n.notices...)
}

type fakeDelegator struct{}

func (fakeDelegator) Issue(_ context.Context, _ Principal, run string, _ time.Duration) (string, error) {
	return "delegated:" + run, nil
}

type step func(context.Context, llm.Request, func(llm.Chunk) error) (*llm.Usage, error)
type scriptModel struct {
	mu       sync.Mutex
	steps    []step
	requests []llm.Request
}

func (m *scriptModel) Stream(ctx context.Context, req llm.Request, emit func(llm.Chunk) error) (*llm.Usage, error) {
	m.mu.Lock()
	m.requests = append(m.requests, req)
	if len(m.steps) == 0 {
		m.mu.Unlock()
		return nil, fmt.Errorf("测试脚本没有更多模型步骤")
	}
	s := m.steps[0]
	m.steps = m.steps[1:]
	m.mu.Unlock()
	return s(ctx, req, emit)
}
func (m *scriptModel) script(steps ...step) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.steps = append(m.steps, steps...)
}
func (m *scriptModel) request(i int) llm.Request {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.requests[i]
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func chunk(s string) llm.Chunk {
	var c llm.Chunk
	if err := json.Unmarshal([]byte(s), &c); err != nil {
		panic(err)
	}
	return c
}
func say(s string) string { return `{"choices":[{"index":0,"delta":{"content":` + mustJSON(s) + `}}]}` }
func call(index int, id, name, args string) string {
	return `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":` + strconv.Itoa(index) + `,"id":"` + id + `","type":"function","function":{"name":"` + name + `","arguments":` + mustJSON(args) + `}}]}}]}`
}
func end(reason string) string {
	return `{"choices":[{"index":0,"delta":{},"finish_reason":"` + reason + `"}]}`
}
func reply(chunks ...string) step {
	return func(_ context.Context, _ llm.Request, emit func(llm.Chunk) error) (*llm.Usage, error) {
		for _, c := range chunks {
			if err := emit(chunk(c)); err != nil {
				return nil, err
			}
		}
		return &llm.Usage{Input: 100, Output: 20, Total: 120}, nil
	}
}

// block 先输出一段文字，然后一直等到运行上下文被取消，用来观察取消与租约丢失是否传到在途模型调用。
func block(started chan<- struct{}, stopped chan<- error) step {
	return func(ctx context.Context, _ llm.Request, emit func(llm.Chunk) error) (*llm.Usage, error) {
		if err := emit(chunk(say("正在思考"))); err != nil {
			return nil, err
		}
		close(started)
		<-ctx.Done()
		stopped <- ctx.Err()
		return nil, ctx.Err()
	}
}

func fact(data string) ToolResult {
	return ToolResult{Data: json.RawMessage(data), Source: "测试平台", VerifiedAt: time.Now().UTC()}
}
func card(kind string, at time.Time, extra string) json.RawMessage {
	return json.RawMessage(`{"kind":"` + kind + `","title":"测试卡片","source":"平台试算","verified_at":` + mustJSON(at) + extra + `}`)
}

type env struct {
	svc      *Service
	db       *sql.DB
	rdb      *redis.Client
	prefix   string
	commerce *fakeCommerce
	model    *scriptModel
	notifier *fakeNotifier
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db := testkit.MySQL(t, "migrations")
	rdb, prefix := testkit.Redis(t)
	ids, err := idgen.New(7)
	if err != nil {
		t.Fatal(err)
	}
	c := &fakeCommerce{reads: map[string]func(Authority, json.RawMessage) (ToolResult, error){}}
	m := &scriptModel{}
	n := &fakeNotifier{}
	svc := New(db, rdb, prefix, ids, c, fakeDelegator{}, m)
	svc.Notifier = n
	return &env{svc: svc, db: db, rdb: rdb, prefix: prefix, commerce: c, model: m, notifier: n}
}

func (e *env) start(t *testing.T, p Principal, text string, page PageContext) Run {
	t.Helper()
	c, err := e.svc.CreateConversation(context.Background(), p, "测试会话")
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.svc.Start(context.Background(), p, c.ID, "k-"+strconv.FormatInt(c.ID, 10), text, page)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func (e *env) claim(t *testing.T, r Run) Run {
	t.Helper()
	live, err := e.svc.Claim(context.Background(), r.ID, "worker-test")
	if err != nil {
		t.Fatal(err)
	}
	return live
}
func (e *env) execute(t *testing.T, r Run) {
	t.Helper()
	if err := e.svc.ExecuteRun(context.Background(), e.claim(t, r)); err != nil {
		t.Fatal(err)
	}
}
func (e *env) status(t *testing.T, id int64) (string, string) {
	t.Helper()
	var status, code string
	if err := e.db.QueryRow(`SELECT status,error_code FROM agent_run WHERE id=?`, id).Scan(&status, &code); err != nil {
		t.Fatal(err)
	}
	return status, code
}
func (e *env) eventTypes(t *testing.T, id int64) []string {
	t.Helper()
	rows, err := e.db.Query(`SELECT type FROM agent_run_event WHERE run_id=? ORDER BY seq`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
func (e *env) lastEvent(t *testing.T, id int64) map[string]any {
	t.Helper()
	var b []byte
	if err := e.db.QueryRow(`SELECT payload FROM agent_run_event WHERE run_id=? ORDER BY seq DESC LIMIT 1`, id).Scan(&b); err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// toolCodes 返回每次工具调用的状态与错误码（成功时错误码为空）。
func (e *env) toolCodes(t *testing.T, id int64) []string {
	t.Helper()
	rows, err := e.db.Query(`SELECT tool,status,JSON_UNQUOTE(JSON_EXTRACT(result,'$.error.code')) FROM agent_tool_call WHERE run_id=? ORDER BY seq`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var tool, status string
		var code sql.NullString
		if err := rows.Scan(&tool, &status, &code); err != nil {
			t.Fatal(err)
		}
		out = append(out, tool+":"+status+":"+code.String)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	e, ok := errs.As(err)
	if !ok || e.Code != code {
		t.Fatalf("期望错误码 %s，实际 %v", code, err)
	}
}
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("等待超时：%s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
func joined(v []string) string { return strings.Join(v, ",") }
