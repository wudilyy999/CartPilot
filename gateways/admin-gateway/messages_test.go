package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/bytedance/gopkg/cloud/metainfo"
	"github.com/cloudwego/kitex/server"
	"github.com/google/uuid"
)

func TestMessageConsole(t *testing.T) {
	a := sqlApp(t)
	c := webTest{t, a.handler()}
	root := c.session("/auth/sessions", makeEnrollment(t, a, "chief", true)).Access
	role := c.post("/system/roles", `{"name":"值班","permissions":["ops:mq:view","ops:deadletter:handle"]}`, root, 200)["id"]
	c.post("/system/staff", fmt.Sprintf(`{"username":"operator","name":"值班","role_ids":[%q]}`, role), root, 200)
	operator := c.session("/auth/sessions", makeEnrollment(t, a, "operator", false)).Access
	// 使用运营网关实际验签链路。测试私钥仅供内部请求，已签发的浏览器令牌仍由原 verifier 验证。
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	a.signer, err = auth.ParsePrivateKey(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), "admin")
	if err != nil {
		t.Fatal(err)
	}
	der, err = x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	env := config.FromMap(map[string]string{"VC_OPS_PUBLIC_KEY_FILE": "pub"}, map[string][]byte{"pub": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})})
	db := testkit.MySQL(t, "../../services/notify/migrations")
	var console runtime.QueueConsole
	var calls atomic.Int64
	console.RegisterConsumer(db, "cg_notify", map[string]string{"vc_order": "paid"}, func(_ context.Context, e mq.Envelope) error {
		if e.EventID != "secret-key" || e.EventType != "order.paid" {
			return fmt.Errorf("原消息不匹配")
		}
		calls.Add(1)
		return nil
	})
	console.RegisterConsumer(db, "cg_order", map[string]string{"vc_review": "submitted"}, func(context.Context, mq.Envelope) error { panic("评价不得走通用处理器") })
	srv := httptest.NewServer(opsapi.Mount(env, "notify", http.NotFoundHandler(), console.Handle))
	defer srv.Close()
	a.opsServices = map[string]string{"notify": strings.TrimPrefix(srv.URL, "http://")}
	resp, err := http.Post(srv.URL+"/internal/ops/jobs", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatal(resp.Status)
	}
	raw, err := json.Marshal(mq.Envelope{EventID: "secret-key", EventType: "order.paid", OccurredAt: time.Now(), SchemaVersion: 1, Data: json.RawMessage(`{"buyer_text":"synthetic-private"}`)})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range [][]string{{"cg_notify", "a", "vc_order", "paid"}, {"cg_notify", "b", "vc_order", "paid"}, {"cg_order", "c", "vc_review", "submitted"}, {"cg_notify", "d", "vc_order", "wrong"}} {
		if _, err := db.Exec("INSERT INTO mq_dead_letter(consumer_group,message_id,topic,tag,message_key,payload,cause,created_at) VALUES(?,?,?,?,'secret-key',?,'synthetic-private',UTC_TIMESTAMP(3))", row[0], row[1], row[2], row[3], raw); err != nil {
			t.Fatal(err)
		}
	}
	const path = "/ops/mq/dead-letters"
	list := c.request("GET", path+"?topic=vc_order&page_size=2", "", operator, "", 200)
	if list["total"] != float64(3) || len(list["items"].([]any)) != 2 {
		t.Fatal(list)
	}
	got := c.request("GET", path+"/notify.1", "", operator, "", 200)
	encoded, _ := json.Marshal(got)
	if got["attempts"] != nil || strings.Contains(string(encoded), "synthetic-private") || strings.Contains(string(encoded), "secret-key") || !strings.Contains(string(encoded), "sha256") {
		t.Fatal("详情泄漏或缺失指纹")
	}
	// Broker 键区分大小写。不同键的载荷不能阻止原投递。
	if _, err := db.Exec("INSERT INTO mq_dead_letter(consumer_group,message_id,topic,tag,message_key,payload,cause,created_at) VALUES('cg_notify','other-case','vc_order','paid','SECRET-KEY',?,'fixture',UTC_TIMESTAMP(3))", []byte("other")); err != nil {
		t.Fatal(err)
	}
	k := uuid.NewString()
	for range 2 {
		c.request("POST", path+"/notify.1/replay", "{}", operator, k, 200)
	}
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	c.post(path+"/notify.1/discard", `{"reason":"已处理"}`, operator, 409)
	c.post(path+"/notify.2/discard", `{"reason":" "}`, operator, 400)
	c.post(path+"/notify.2/discard", `{"reason":"重复投递"}`, operator, 200)
	c.post(path+"/notify.3/replay", `{"reason":"复核"}`, operator, 403)
	c.post(path+"/notify.4/replay", "{}", operator, 422)
	got = c.request("GET", path+"/notify.2", "", operator, "", 200)
	if got["status"] != "discarded" || got["handled_at"] == nil || got["handled_by"] == nil || got["reason"] != "重复投递" {
		t.Fatal(got)
	}
	// 第一条已重放、第二条已弃置；相同原键的新投递仍须与这些历史证据比较。
	res, err := db.Exec("INSERT INTO mq_dead_letter(consumer_group,message_id,topic,tag,message_key,payload,cause,created_at) VALUES('cg_notify','changed','vc_order','paid','secret-key',?,'fixture',UTC_TIMESTAMP(3))", append(raw, ' '))
	if err != nil {
		t.Fatal(err)
	}
	changed, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	denied := c.post(fmt.Sprintf("%s/notify.%d/replay", path, changed), "{}", operator, 409)
	if denied["code"] != "DEAD_LETTER_PAYLOAD_MISMATCH" || calls.Load() != 1 {
		t.Fatal(denied, calls.Load())
	}
	var open bool
	if err := db.QueryRow("SELECT status='open' AND handled_by IS NULL FROM mq_dead_letter WHERE record_id=?", changed).Scan(&open); err != nil || !open {
		t.Fatal(err, open)
	}
	var audited int
	if err := a.db.QueryRow("SELECT COUNT(*) FROM admin_audit_log WHERE permission=? AND result='succeeded'", mqHandle).Scan(&audited); err != nil || audited != 2 {
		t.Fatal(audited, err)
	}
	for _, v := range []string{"/ops/mq/topics", "/ops/outbox", "/ops/jobs"} {
		c.request("GET", v, "", operator, "", 200)
	}
	// 两个运营入口必须经相同的专用 RPC；公共消息端点只能交还原始投递标识。
	orderSrv := httptest.NewServer(opsapi.Mount(env, "order", http.NotFoundHandler(), console.Handle))
	defer orderSrv.Close()
	a.opsServices["order"] = strings.TrimPrefix(orderSrv.URL, "http://")
	probe := &replayAuditProbe{db: a.db}
	a.orderLookupKey, a.reviewReplayKey = "test-read-key", "test-replay-key"
	addr := localKitex(t, func(ln net.Listener) server.Server {
		return orderservice.NewServer(probe, append(rpc.ServerOptions(ln), rpc.OrderReviewReplayAccess(a.reviewReplayKey))...)
	})
	a.order = orderservice.MustNewClient("order", rpc.ClientOptions(addr, 3*time.Second)...)
	if _, err := a.order.ReplayReviewProjection(rpc.WithOperationsKey(t.Context(), a.orderLookupKey), &order.ReviewReplayReq{}); !errs.Is(err, rpc.ErrOperationsKey) {
		t.Fatalf("查单凭据应被拒绝: %v", err)
	}
	if _, err := db.Exec("UPDATE mq_dead_letter SET message_key='123' WHERE record_id=3"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path + "/order.3/replay", "/ops/mq/order-review/123/failures/c/replay"} {
		result := c.post(p, `{"reason":"复核评价"}`, root, 200)
		if result["status"] != "replayed" || result["review_delivery"] != nil {
			t.Fatal(result)
		}
	}
	if probe.calls.Load() != 2 {
		t.Fatal("写凭据或独立审计未覆盖两个入口", probe.calls.Load())
	}

}

type replayAuditProbe struct {
	order.OrderService
	db    *sql.DB
	calls atomic.Int64
}

func (p *replayAuditProbe) ReplayReviewProjection(ctx context.Context, q *order.ReviewReplayReq) (*order.ReviewReplayReceipt, error) {
	actor, _ := metainfo.GetValue(ctx, "ops-review-actor")
	request, _ := metainfo.GetValue(ctx, "ops-review-request")
	encoded, _ := metainfo.GetValue(ctx, "ops-review-reason")
	reason, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	var pending bool
	if err := p.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM admin_audit_log WHERE actor_id=? AND request_id=? AND reason=? AND result='pending')", actor, request, string(reason)).Scan(&pending); err != nil {
		return nil, err
	}
	if !pending || q.EventId != "123" || q.MessageId != "c" || string(reason) != "复核评价" {
		return nil, fmt.Errorf("重放之前无匹配审计或原投递")
	}
	p.calls.Add(1)
	return &order.ReviewReplayReceipt{ContentFingerprint: "fixture"}, nil
}
