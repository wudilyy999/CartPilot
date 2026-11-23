package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/test/mock"
	"github.com/cloudwego/hertz/pkg/common/ut"
	callopt "github.com/cloudwego/kitex/client/callopt"

	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/golang-jwt/jwt/v5"
)

// mockUsers 实现 userservice.Client，仅覆盖本测试用到的业务分支。
type mockUsers struct {
	loginErr  *errs.Error
	loginN    int
	saved     []*user.Address
	lastSms   *user.SendSmsCodeReq
	lastLogin *user.LoginReq
}

func (m *mockUsers) SendSmsCode(_ context.Context, req *user.SendSmsCodeReq, _ ...callopt.Option) (*user.SendSmsCodeResp, error) {
	m.lastSms = req
	return &user.SendSmsCodeResp{ExpiresIn: 300, ResendAfter: 60, DevCode: optional("123456")}, nil
}

func (m *mockUsers) Login(_ context.Context, req *user.LoginReq, _ ...callopt.Option) (*user.LoginResp, error) {
	m.loginN++
	m.lastLogin = req
	if m.loginErr != nil {
		return nil, m.loginErr
	}
	return &user.LoginResp{
		Tokens:  &user.TokenPair{AccessToken: "access", RefreshToken: "refresh", ExpiresIn: 900},
		Profile: &user.Profile{Id: 42, Nickname: "买家", PhoneMasked: "138****5678", MemberSinceMs: 1737350400000},
	}, nil
}

func (m *mockUsers) SaveAddress(_ context.Context, req *user.SaveAddressReq, _ ...callopt.Option) (*user.Address, error) {
	if len(m.saved) >= 20 {
		return nil, errs.Business("ADDRESS_LIMIT", "最多保存 20 个地址")
	}
	id := int64(len(m.saved) + 1)
	row := &user.Address{Id: id, Receiver: req.GetReceiver(), PhoneMasked: "138****5678", Region: req.GetRegion(), Detail: req.GetDetail(), IsDefault: req.GetIsDefault()}
	m.saved = append(m.saved, row)
	return row, nil
}

func (m *mockUsers) ListAddresses(context.Context, *user.UserRef, ...callopt.Option) (*user.ListAddressesResp, error) {
	return &user.ListAddressesResp{Items: m.saved}, nil
}

// 以下方法测试中不会调用；显式 panic 让意外调用直接失败而非静默返回。
func (mockUsers) Refresh(context.Context, *user.RefreshReq, ...callopt.Option) (*user.TokenPair, error) {
	panic("unexpected Refresh")
}
func (mockUsers) Logout(context.Context, *user.SessionRef, ...callopt.Option) (*user.Empty, error) {
	panic("unexpected Logout")
}
func (mockUsers) ResetPassword(context.Context, *user.ResetPasswordReq, ...callopt.Option) (*user.Empty, error) {
	panic("unexpected ResetPassword")
}
func (mockUsers) ChangePassword(context.Context, *user.ChangePasswordReq, ...callopt.Option) (*user.Empty, error) {
	panic("unexpected ChangePassword")
}
func (mockUsers) ChangePhone(context.Context, *user.ChangePhoneReq, ...callopt.Option) (*user.Profile, error) {
	panic("unexpected ChangePhone")
}
func (mockUsers) GetProfile(context.Context, *user.UserRef, ...callopt.Option) (*user.Profile, error) {
	panic("unexpected GetProfile")
}
func (mockUsers) ListSessions(context.Context, *user.UserRef, ...callopt.Option) (*user.ListSessionsResp, error) {
	panic("unexpected ListSessions")
}
func (mockUsers) RevokeSession(context.Context, *user.SessionRef, ...callopt.Option) (*user.Empty, error) {
	panic("unexpected RevokeSession")
}
func (mockUsers) DeleteAddress(context.Context, *user.AddressRef, ...callopt.Option) (*user.Empty, error) {
	panic("unexpected DeleteAddress")
}
func (mockUsers) GetAddressSnapshot(context.Context, *user.AddressRef, ...callopt.Option) (*user.AddressSnapshot, error) {
	panic("unexpected GetAddressSnapshot")
}

// generateKeys 生成 Ed25519 密钥对供网关验签与测试签发访问令牌。
func generateKeys(t *testing.T) (priv, pub []byte, signer *auth.Signer, verifier *auth.Verifier) {
	t.Helper()
	public, secret, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pk, _ := x509.MarshalPKCS8PrivateKey(secret)
	pb, _ := x509.MarshalPKIXPublicKey(public)
	priv = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk})
	pub = pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pb})
	signer, err = auth.ParsePrivateKey(priv, "k1")
	if err != nil {
		t.Fatal(err)
	}
	verifier, err = auth.ParsePublicKeys(auth.Buyer, map[string][]byte{"k1": pub})
	if err != nil {
		t.Fatal(err)
	}
	return
}

func newTestEngine(a *appState) *server.Hertz {
	hz := server.New()
	registerRoutes(hz, a)
	return hz
}

func accessToken(t *testing.T, signer *auth.Signer, uid int64, sid string) string {
	t.Helper()
	raw, err := signer.Sign(auth.Claims{
		RegisteredClaims: jwt.RegisteredClaims{Subject: strconv.FormatInt(uid, 10)},
		Side:             auth.Buyer, SID: sid,
	}, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func newTestApp(a *appState) *server.Hertz { return newTestEngine(a) }

func TestLoginSuccess(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	_, _, _, verifier := generateKeys(t)
	users := &mockUsers{}
	a := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, users, &mockProducts{})
	hz := newTestApp(a)

	w := ut.PerformRequest(hz.Engine, "POST", routePrefix+"/auth/sessions",
		jsonBody(t, map[string]any{"phone": "13800138000", "sms_code": "123456", "device_name": "iPhone"}),
		ut.Header{Key: "Idempotency-Key", Value: "login-1"}, ut.Header{Key: "Content-Type", Value: "application/json"})
	if w.Code != 201 {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["access_token"] != "access" || resp["expires_in"] != float64(900) {
		t.Fatalf("response = %+v", resp)
	}
	u, ok := resp["user"].(map[string]any)
	if !ok || u["id"] != "42" {
		t.Fatalf("user = %+v", resp["user"])
	}
}

func TestLoginErrorPassThrough(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	_, _, _, verifier := generateKeys(t)
	users := &mockUsers{loginErr: errs.Business("ACCOUNT_LOCKED", "密码错误次数过多")}
	a := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, users, &mockProducts{})
	hz := newTestApp(a)

	w := ut.PerformRequest(hz.Engine, "POST", routePrefix+"/auth/sessions",
		jsonBody(t, map[string]string{"phone": "13800138000", "password": "wrong"}),
		ut.Header{Key: "Idempotency-Key", Value: "login-bad"}, ut.Header{Key: "Content-Type", Value: "application/json"})
	if w.Code != 422 || !strings.Contains(w.Body.String(), "ACCOUNT_LOCKED") {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
}

func TestIdempotentReplay(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	_, _, _, verifier := generateKeys(t)
	users := &mockUsers{}
	a := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, users, &mockProducts{})
	hz := newTestApp(a)

	first := ut.PerformRequest(hz.Engine, "POST", routePrefix+"/auth/sessions",
		jsonBody(t, map[string]string{"phone": "13800138000", "sms_code": "123456"}),
		ut.Header{Key: "Idempotency-Key", Value: "same"}, ut.Header{Key: "Content-Type", Value: "application/json"})
	second := ut.PerformRequest(hz.Engine, "POST", routePrefix+"/auth/sessions",
		jsonBody(t, map[string]string{"phone": "13800138000", "sms_code": "123456"}),
		ut.Header{Key: "Idempotency-Key", Value: "same"}, ut.Header{Key: "Content-Type", Value: "application/json"})
	if first.Code != 201 || second.Code != 201 || first.Body.String() != second.Body.String() {
		t.Fatalf("first = %d %s, second = %d %s", first.Code, first.Body.String(), second.Code, second.Body.String())
	}
	if users.loginN != 1 {
		t.Fatalf("下游调用次数 = %d，期望 1", users.loginN)
	}
}

func TestAuthenticationFailure(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	_, _, signer, verifier := generateKeys(t)
	users := &mockUsers{}
	a := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, users, &mockProducts{})
	hz := newTestApp(a)

	for name, token := range map[string]string{
		"伪造":  accessToken(t, signer, 42, "unknown-sid"),
		"无令牌": "",
	} {
		t.Run(name, func(t *testing.T) {
			headers := []ut.Header{{Key: "Content-Type", Value: "application/json"}}
			if token != "" {
				headers = append(headers, ut.Header{Key: "Authorization", Value: "Bearer " + token})
			}
			w := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/me/addresses", nil, headers...)
			if w.Code != 401 {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestRevokedSessionRejected(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	_, _, signer, verifier := generateKeys(t)
	a := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, &mockUsers{}, &mockProducts{})
	hz := newTestApp(a)
	sessions := auth.NewSessions(rdb, prefix, auth.Buyer)
	sid, _, err := sessions.Create(context.Background(), 42, "iPhone", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	token := accessToken(t, signer, 42, sid)
	header := ut.Header{Key: "Authorization", Value: "Bearer " + token}

	if w := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/me/addresses", nil, header); w.Code != 200 {
		t.Fatalf("会话有效时 status = %d", w.Code)
	}
	if _, err := sessions.Revoke(context.Background(), 42, sid); err != nil {
		t.Fatal(err)
	}
	w := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/me/addresses", nil, header)
	if w.Code != 401 || !strings.Contains(w.Body.String(), "UNAUTHENTICATED") {
		t.Fatalf("下线后 status = %d, body = %s", w.Code, w.Body.String())
	}
}

func TestForgedTokenWrongKey(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	_, _, _, verifier := generateKeys(t)
	_, _, otherSigner, _ := generateKeys(t)
	a := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, &mockUsers{}, &mockProducts{})
	hz := newTestApp(a)
	w := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/me/addresses", nil,
		ut.Header{Key: "Authorization", Value: "Bearer " + accessToken(t, otherSigner, 42, "sid")})
	if w.Code != 401 {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
}

func TestAddressCreateAndLimit(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	_, _, signer, verifier := generateKeys(t)
	users := &mockUsers{}
	a := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, users, &mockProducts{})
	hz := newTestApp(a)
	sessions := auth.NewSessions(rdb, prefix, auth.Buyer)
	sid, _, err := sessions.Create(context.Background(), 42, "iPhone", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	authHeader := ut.Header{Key: "Authorization", Value: "Bearer " + accessToken(t, signer, 42, sid)}

	w := ut.PerformRequest(hz.Engine, "POST", routePrefix+"/me/addresses",
		jsonBody(t, map[string]any{"receiver": "张三", "phone": "13800138000", "region": "上海", "detail": "浦东新区世纪大道 1 号"}),
		authHeader, ut.Header{Key: "Idempotency-Key", Value: "addr-1"}, ut.Header{Key: "Content-Type", Value: "application/json"})
	if w.Code != 201 {
		t.Fatalf("create status = %d, body = %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"id":"1"`) {
		t.Fatalf("create body = %s", w.Body.String())
	}

	users.saved = make([]*user.Address, 20)
	w = ut.PerformRequest(hz.Engine, "POST", routePrefix+"/me/addresses",
		jsonBody(t, map[string]any{"receiver": "李四", "phone": "13800138000", "region": "上海", "detail": "浦东新区世纪大道 2 号"}),
		authHeader, ut.Header{Key: "Idempotency-Key", Value: "addr-2"}, ut.Header{Key: "Content-Type", Value: "application/json"})
	if w.Code != 422 || !strings.Contains(w.Body.String(), "ADDRESS_LIMIT") {
		t.Fatalf("limit status = %d, body = %s", w.Code, w.Body.String())
	}
}

func jsonBody(t *testing.T, v any) *ut.Body {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return &ut.Body{Body: strings.NewReader(string(b)), Len: len(b)}
}

func TestValidPhoneAndAddressFields(t *testing.T) {
	if !validPhone("13800138000") || !validPhone("12800138000") || validPhone("1380013800") || validPhone("23800138000") {
		t.Fatal("validPhone 不正确")
	}
	if fields := checkAddress(addressInput{Receiver: "张三", Phone: "13800138000", Region: "上海", Detail: "浦东新区世纪大道"}, true); len(fields) != 0 {
		t.Fatalf("合法地址被拒绝: %v", fields)
	}
	if fields := checkAddress(addressInput{}, true); len(fields) != 4 {
		t.Fatalf("非法地址字段数 = %d, fields = %v", len(fields), fields)
	}
}

// 未配置可信代理时不采信转发头；直连对端在可信网段内才使用 X-Forwarded-For 中第一个不可信地址。
func TestTrustedClientIP(t *testing.T) {
	if _, err := trustedClientIP([]string{"not-a-cidr"}); err == nil {
		t.Fatal("非法网段应报错")
	}
	for _, tc := range []struct {
		name, remote, forwarded, want string
		cidrs                         []string
	}{
		{"默认不信任", "203.0.113.9:4000", "1.2.3.4", "203.0.113.9", nil},
		{"非可信对端", "203.0.113.9:4000", "1.2.3.4", "203.0.113.9", []string{"10.0.0.0/8"}},
		{"可信代理", "10.0.0.5:4000", "1.2.3.4, 10.0.0.7", "1.2.3.4", []string{"10.0.0.0/8"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fn, err := trustedClientIP(tc.cidrs)
			if err != nil {
				t.Fatal(err)
			}
			c := app.NewContext(0)
			c.SetConn(remoteConn{Conn: mock.NewConn(""), addr: tc.remote})
			c.Request.Header.Set("X-Forwarded-For", tc.forwarded)
			if got := fn(c); got != tc.want {
				t.Fatalf("ClientIP = %s, want %s", got, tc.want)
			}
		})
	}
}

type remoteConn struct {
	*mock.Conn
	addr string
}

func (c remoteConn) RemoteAddr() net.Addr {
	addr, err := net.ResolveTCPAddr("tcp", c.addr)
	if err != nil {
		panic(err)
	}
	return addr
}
