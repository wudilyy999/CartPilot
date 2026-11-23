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
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idempotency"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/ratelimit"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

type accountRPC struct {
	merchantservice.Client
	attempts int
	active   bool
	frozen   bool
}

func (m *accountRPC) Login(_ context.Context, req *merchant.LoginReq, _ ...callopt.Option) (*merchant.StaffProfile, error) {
	m.attempts++
	if !m.active || req.GetPhone() != "13800000001" || req.GetPassword() != "test-only-pass" {
		return nil, errs.Business("CREDENTIALS_INVALID", "账号或密码不正确")
	}
	return m.GetStaff(context.Background(), &merchant.ByIdReq{Id: 70})
}

func (m *accountRPC) ActivateStaff(_ context.Context, req *merchant.ActivateStaffReq, _ ...callopt.Option) (*merchant.Empty, error) {
	if m.active || req.GetPhone() != "13800000001" || req.GetCode() != "test-only-code" || req.GetPassword() != "test-only-pass" {
		return nil, errs.Business("ACTIVATION_INVALID", "激活码不正确或已过期")
	}
	m.active = true
	return &merchant.Empty{}, nil
}

func (m *accountRPC) GetStaff(_ context.Context, req *merchant.ByIdReq, _ ...callopt.Option) (*merchant.StaffProfile, error) {
	return &merchant.StaffProfile{Id: req.GetId(), Name: "测试员工", Shops: []*merchant.StaffShop{
		{ShopId: 101, Name: "店铺一", Role: "owner", Status: "active"},
		{ShopId: 102, Name: "店铺二", Role: "service", Status: "active"},
	}}, nil
}

func (m *accountRPC) GetStaffAccess(_ context.Context, req *merchant.StaffShopReq, _ ...callopt.Option) (*merchant.StaffAccess, error) {
	if req.GetAccountId() != 70 || (req.GetShopId() != 101 && req.GetShopId() != 102) {
		return nil, errs.PermissionDenied
	}
	role, status := "owner", "active"
	perms := []string{"products.view", "products.edit"}
	if m.frozen {
		status, perms = "frozen", []string{"products.view"}
	}
	if req.GetShopId() == 102 {
		role, perms = "service", []string{"orders.view"}
	}
	return &merchant.StaffAccess{Role: role, StaffName: "测试员工", Shop: &merchant.StaffShop{ShopId: req.GetShopId(), Status: status}, Permissions: perms}, nil
}

func testGateway(t *testing.T, m merchantservice.Client) *gateway {
	t.Helper()
	rdb, prefix := testkit.Redis(t)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	privDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := auth.ParsePrivateKey(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER}), "test")
	if err != nil {
		t.Fatal(err)
	}
	verify, err := auth.ParsePublicKeys(auth.Merchant, map[string][]byte{"test": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})})
	if err != nil {
		t.Fatal(err)
	}
	box, err := pii.New(map[uint16][]byte{1: randBytes(32)}, 1, randBytes(32))
	if err != nil {
		t.Fatal(err)
	}
	return &gateway{
		log: slog.New(slog.NewTextHandler(io.Discard, nil)), merchant: m, redis: rdb, prefix: prefix,
		signer: signer, verify: verify, box: box, sessions: auth.NewSessions(rdb, prefix, auth.Merchant),
		idem: idempotency.New(rdb, prefix), limits: ratelimit.New(rdb, prefix),
	}
}

func request(t *testing.T, hz *server.Hertz, method, path, token, key, body string, want int) string {
	t.Helper()
	headers := []ut.Header{{Key: "Content-Type", Value: "application/json"}}
	if token != "" {
		headers = append(headers, ut.Header{Key: "Authorization", Value: "Bearer " + token})
	}
	if key != "" {
		headers = append(headers, ut.Header{Key: "Idempotency-Key", Value: key})
	}
	w := ut.PerformRequest(hz.Engine, method, routePrefix+path, &ut.Body{Body: strings.NewReader(body), Len: len(body)}, headers...)
	if w.Code != want {
		t.Fatalf("%s %s: 状态 %d，预期 %d：%s", method, path, w.Code, want, w.Body.String())
	}
	return w.Body.String()
}

func resultToken(t *testing.T, body string) string {
	t.Helper()
	var out struct {
		Session struct {
			AccessToken string `json:"access_token"`
		}
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.Session.AccessToken == "" {
		t.Fatalf("响应缺少访问令牌：%v", err)
	}
	return out.Session.AccessToken
}

func TestMerchantActivationLoginSelectAndRevoke(t *testing.T) {
	m := &accountRPC{}
	g := testGateway(t, m)
	hz := server.New()
	g.register(hz)
	activate := `{"phone":"13800000001","activation_code":"test-only-code","password":"test-only-pass"}`
	request(t, hz, "POST", "/auth/activation", "", "a1", activate, 204)
	request(t, hz, "POST", "/auth/activation", "", "a1", activate, 204)
	if out := request(t, hz, "POST", "/auth/activation", "", "a2", activate, 422); !strings.Contains(out, "ACTIVATION_INVALID") {
		t.Fatal(out)
	}
	get := request(t, hz, "GET", "/auth/captcha", "", "", "", 200)
	var captcha struct {
		ID    string `json:"captcha_id"`
		Image string `json:"image"`
	}
	if err := json.Unmarshal([]byte(get), &captcha); err != nil || !strings.HasPrefix(captcha.Image, "data:image/png;base64,") {
		t.Fatalf("验证码响应错误：%v", err)
	}
	ctx := context.Background()
	if err := g.redis.Set(ctx, g.captchaKey(captcha.ID), g.captchaProof(captcha.ID, "1379"), accessTTL).Err(); err != nil {
		t.Fatal(err)
	}
	input := `{"account":"13800000001","password":"test-only-pass","captcha_code":"1379","captcha_id":"` + captcha.ID + `"}`
	login := request(t, hz, "POST", "/auth/sessions", "", "login", input, 201)
	token := resultToken(t, login)
	if out := request(t, hz, "POST", "/auth/sessions", "", "login", input, 201); out != login || m.attempts != 1 {
		t.Fatal("同键重试重新登录或返回了不同令牌")
	}
	request(t, hz, "POST", "/auth/sessions", "", "new-login", input, 422)
	request(t, hz, "GET", "/me", token, "", "", 403)
	request(t, hz, "POST", "/auth/sessions/shop", token, "select-foreign", `{"shop_id":"103"}`, 403)
	chosen := resultToken(t, request(t, hz, "POST", "/auth/sessions/shop", token, "select-own", `{"shop_id":"101"}`, 200))
	m.frozen = true
	if out := request(t, hz, "GET", "/me", chosen, "", "", 200); strings.Contains(out, "products.edit") || !strings.Contains(out, "frozen") {
		t.Fatal(out)
	}
	request(t, hz, "DELETE", "/auth/sessions/current", chosen, "logout", "", 204)
	request(t, hz, "DELETE", "/auth/sessions/current", chosen, "logout", "", 204)
	request(t, hz, "GET", "/me", chosen, "", "", 401)
	request(t, hz, "GET", "/me/staff", token, "", "", 401)
}
