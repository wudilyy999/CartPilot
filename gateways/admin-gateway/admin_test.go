package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/google/uuid"
)

func TestTOTPAndPasswordPolicy(t *testing.T) {
	seed := []byte("12345678901234567890")
	at := time.Unix(59, 0)
	if code := totpCode(seed, 1); code != "287082" {
		t.Fatalf("RFC 6238 测试向量：%s", code)
	}
	if step, ok := verifyTOTP(seed, "287082", at, -1); !ok || step != 1 {
		t.Fatalf("有效口令未通过：%d %t", step, ok)
	}
	if _, ok := verifyTOTP(seed, "287082", at, 1); ok {
		t.Fatal("重放口令获得通过")
	}
	if _, ok := verifyTOTP(seed, totpCode(seed, 5), at, -1); ok {
		t.Fatal("接受了窗口外口令")
	}
	for _, plain := range []string{"admin123", "admin123456789012345", "Voyacart-Admin-2026", "password-password", "operator-1234567890"} {
		if validPassword(plain, "operator") {
			t.Errorf("接受默认密码 %q", plain)
		}
	}
	if !validPassword("B1!Je4tK#zN5B!0pk", "operator") {
		t.Fatal("拒绝了合规密码")
	}
}

func TestClientIPOnlyTrustsConfiguredProxies(t *testing.T) {
	r := httptest.NewRequest("GET", "/healthz", nil)
	r.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.7, 10.0.0.3")
	r.RemoteAddr = "10.0.0.2:3050"
	a := &app{}
	if got := a.clientIP(r); got != "10.0.0.2" {
		t.Fatal(got)
	}
	a.proxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}
	if got := a.clientIP(r); got != "203.0.113.7" {
		t.Fatal(got)
	}
}

func sqlApp(t *testing.T) *app {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{db: testkit.MySQL(t, "migrations"), log: slog.Default()}
	if err := a.configureAuth(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), []byte(base64.StdEncoding.EncodeToString(randBytes(32)))); err != nil {
		t.Fatal(err)
	}
	return a
}

const testPassword = "B1!Je4tK#zN5B!0pk"

func makeEnrollment(t *testing.T, a *app, username string, root bool) string {
	t.Helper()
	seed := randBytes(20)
	err := a.enroll(t.Context(), accountEnrollment{Username: username, Password: testPassword, Name: "测试管理员", Seed: base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(seed)}, root)
	if err != nil {
		t.Fatal(err)
	}
	return loginBody(t, username, testPassword, totpCode(seed, time.Now().Unix()/30))
}

func loginBody(t *testing.T, username, plain, code string) string {
	t.Helper()
	b, err := json.Marshal(credentials{Username: username, Password: plain, TOTP: code})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type bearer struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
}

type webTest struct {
	t *testing.T
	h http.Handler
}

func (c webTest) request(method, path, body, access, key string, status int) object {
	c.t.Helper()
	req := httptest.NewRequest(method, prefix+path, strings.NewReader(body))
	if access != "" {
		req.Header.Set("Authorization", "Bearer "+access)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, req)
	if w.Code != status {
		c.t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	var out object
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		c.t.Fatal(err)
	}
	if trace := w.Header().Get("X-Request-Id"); trace == "" || w.Code >= 400 && out["request_id"] != trace {
		c.t.Fatalf("请求 ID 不一致: %q %v", trace, out)
	}
	return out
}

func (c webTest) post(path, body, access string, status int) object {
	c.t.Helper()
	return c.request(http.MethodPost, path, body, access, uuid.NewString(), status)
}

func (c webTest) session(path, body string) bearer {
	c.t.Helper()
	resp := c.post(path, body, "", 200)
	out := bearer{Access: resp["access_token"].(string), Refresh: resp["refresh_token"].(string)}
	if resp["expires_in"].(float64) != 600 || out.Access == "" || out.Refresh == "" {
		c.t.Fatal("会话字段不合法")
	}
	return out
}

func TestAdminAccountsRBACAndAuditMySQL(t *testing.T) {
	a := sqlApp(t)
	c := webTest{t, a.handler()}
	rootLogin := makeEnrollment(t, a, "chief", true)
	if err := a.enroll(t.Context(), accountEnrollment{Username: "backup", Password: "admin123", Name: "测试"}, true); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("默认密码错误: %v", err)
	}
	c.post("/auth/sessions", loginBody(t, "chief", "admin123", "000000"), "", 401)
	root := c.session("/auth/sessions", rootLogin)
	c.post("/auth/sessions", rootLogin, "", 401) // 成功使用过的 TOTP 不能再登录。
	c.request("GET", "/me", "", "", "", 401)
	c.request("GET", "/me", "", root.Access, "", 200)

	c.post("/system/roles", `{"name":"越权","permissions":["system:role:edit"]}`, root.Access, 400)
	grant := c.post("/system/roles", `{"name":"待办维护","permissions":["dashboard:view","dashboard:todo:edit"]}`, root.Access, 200)["id"].(string)
	staff := c.post("/system/staff", `{"username":"desk","name":"值班员","role_ids":["`+grant+`"]}`, root.Access, 200)["id"].(string)
	c.post("/auth/sessions", loginBody(t, "desk", testPassword, "000000"), "", 401)
	deskLogin := makeEnrollment(t, a, "desk", false)
	desk := c.session("/auth/sessions", deskLogin)
	c.request("GET", "/system/staff", "", desk.Access, "", 403)
	c.post("/system/staff/"+staff+"/disable", `{"reason":"无权限"}`, desk.Access, 403)

	key := uuid.NewString()
	c.request("POST", "/dashboard/todos", `{"title":"查核活动"}`, desk.Access, "", 400)
	created := c.request("POST", "/dashboard/todos", `{"title":"查核活动","description":"检查状态"}`, desk.Access, key, 200)["id"].(string)
	got := c.request("POST", "/dashboard/todos", `{ "description":"检查状态", "title":"查核活动" }`, desk.Access, key, 200)["id"]
	if got != created {
		t.Fatalf("幂等写入返回了不同 ID: %v, want %s", got, created)
	}
	c.request("POST", "/dashboard/todos", `{"title":"另一条待办"}`, desk.Access, key, 409)
	out := c.request("GET", "/dashboard/todos", "", desk.Access, "", 200)
	if out["total"] != float64(1) {
		t.Fatalf("重复待办写入：%v", out)
	}
	c.post("/dashboard/todos/"+created+"/complete", "", desk.Access, 200)
	failKey := uuid.NewString()
	c.request("POST", "/dashboard/todos/"+created+"/complete", "", desk.Access, failKey, 409)
	c.request("POST", "/dashboard/todos/"+created+"/complete", "", desk.Access, failKey, 409)

	c.request("PUT", "/system/roles/"+grant, `{"name":"待办维护","permissions":["dashboard:view"]}`, root.Access, uuid.NewString(), 200)
	c.request("GET", "/me", "", desk.Access, "", 401)
	c.post("/auth/sessions/refresh", `{"refresh_token":"`+desk.Refresh+`"}`, "", 401)
	c.post("/system/staff/"+staff+"/disable", `{"reason":"值班结束"}`, root.Access, 200)
	if got := c.post("/system/staff/"+staff+"/enable", "", root.Access, 200)["status"]; got != "active" {
		t.Fatal(got)
	}

	c.post("/system/staff", `{"username":"shiftlead","name":"领班","role_ids":["`+grant+`"]}`, root.Access, 200)
	root2 := c.session("/auth/sessions/refresh", `{"refresh_token":"`+root.Refresh+`"}`)
	logs := c.request("GET", "/system/audit-logs?action=system%3Astaff%3Aedit&actor="+url.QueryEscape("值班员"), "", root.Access, "", 200)
	items := logs["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["code"] != "PERMISSION_DENIED" {
		t.Fatalf("权限拒绝未落审计：%v", logs)
	}
	c.post("/auth/sessions/refresh", `{"refresh_token":"`+root.Refresh+`"}`, "", 401)
	c.request("GET", "/me", "", root2.Access, "", 401)

	var leaked int
	if err := a.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM admin_audit_log WHERE permission LIKE 'auth:%' AND (response IS NOT NULL OR fingerprint IS NOT NULL)`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("认证秘密进入审计：%d %v", leaked, err)
	}

	lockLogin := makeEnrollment(t, a, "shiftlead", false)
	bad := loginBody(t, "shiftlead", "bad-password", "000000")
	for i := 0; i < 4; i++ {
		c.post("/auth/sessions", bad, "", 401)
	}
	c.post("/auth/sessions", bad, "", 429)
	c.post("/auth/sessions", lockLogin, "", 429)
}
