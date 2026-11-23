package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

// captchaServer 模拟人机验证服务：只有 secret 正确且凭证为 real-ok 时 success=true；fail 为 true 时返回 503。
func captchaServer(t *testing.T, fail *bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if *fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		ok := r.PostFormValue("secret") == "k" && r.PostFormValue("response") == "real-ok" && r.PostFormValue("remoteip") != ""
		w.Header().Set("Content-Type", "application/json")
		if ok {
			_, _ = w.Write([]byte(`{"success":true}`))
		} else {
			_, _ = w.Write([]byte(`{"success":false}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// 发码与登录的 captcha_passed 由配置的校验器判定：mock-captcha-ok 不再直接放行；校验服务故障时返回 500，不当作未通过继续。
func TestCaptchaMockTokenNotTrusted(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	_, _, _, verifier := generateKeys(t)
	users := &mockUsers{}
	a := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, users, &mockProducts{})
	providerDown := false
	srv := captchaServer(t, &providerDown)
	env := config.FromMap(map[string]string{"VC_CAPTCHA_VERIFY_URL": srv.URL, "VC_CAPTCHA_SECRET_FILE": "/run/secrets/captcha"},
		map[string][]byte{"/run/secrets/captcha": []byte("k\n")})
	captcha, err := captchaFromEnv(env)
	if err != nil || env.Err() != nil {
		t.Fatalf("配置 = %v / %v", err, env.Err())
	}
	a.captcha = captcha
	hz := newTestApp(a)
	json := ut.Header{Key: "Content-Type", Value: "application/json"}
	send := func(key, token string) int {
		w := ut.PerformRequest(hz.Engine, "POST", routePrefix+"/auth/sms-codes",
			jsonBody(t, map[string]string{"phone": "13800138000", "scene": "login", "captcha_token": token}),
			json, ut.Header{Key: "Idempotency-Key", Value: key})
		return w.Code
	}
	login := func(key, token string) int {
		w := ut.PerformRequest(hz.Engine, "POST", routePrefix+"/auth/sessions",
			jsonBody(t, map[string]string{"phone": "13800138000", "password": "secret-1", "captcha_token": token}),
			json, ut.Header{Key: "Idempotency-Key", Value: key})
		return w.Code
	}
	if send("sms-mock", "mock-captcha-ok") != 201 || login("login-mock", "mock-captcha-ok") != 201 {
		t.Fatal("发码或登录失败")
	}
	if users.lastSms.GetCaptchaPassed() || users.lastLogin.GetCaptchaPassed() {
		t.Fatalf("mock-captcha-ok 被视为通过：发码 %v，登录 %v", users.lastSms.GetCaptchaPassed(), users.lastLogin.GetCaptchaPassed())
	}
	if send("sms-real", "real-ok") != 201 || login("login-real", "real-ok") != 201 {
		t.Fatal("发码或登录失败")
	}
	if !users.lastSms.GetCaptchaPassed() || !users.lastLogin.GetCaptchaPassed() {
		t.Fatalf("校验服务通过的凭证未生效：发码 %v，登录 %v", users.lastSms.GetCaptchaPassed(), users.lastLogin.GetCaptchaPassed())
	}
	providerDown = true
	users.lastSms = nil
	if code := send("sms-down", "real-ok"); code != 500 || users.lastSms != nil {
		t.Fatalf("校验服务故障 status = %d，下游请求 = %+v", code, users.lastSms)
	}
}

// 开发旁路只在 VC_APP_ENV=dev 时可开启，其他环境开启即启动失败；未开旁路时必须配置校验服务。
func TestCaptchaFromEnv(t *testing.T) {
	for name, vars := range map[string]map[string]string{
		"生产环境开旁路": {"VC_APP_ENV": "prod", "VC_CAPTCHA_DEV_BYPASS": "true"},
		"未设环境开旁路": {"VC_CAPTCHA_DEV_BYPASS": "true"},
	} {
		if _, err := captchaFromEnv(config.FromMap(vars, nil)); err == nil {
			t.Fatalf("%s 应启动失败", name)
		}
	}
	env := config.FromMap(map[string]string{"VC_APP_ENV": "prod"}, nil)
	if _, err := captchaFromEnv(env); err != nil || env.Err() == nil {
		t.Fatalf("未配置校验服务应记入配置错误: %v / %v", err, env.Err())
	}
	dev := config.FromMap(map[string]string{"VC_APP_ENV": "dev", "VC_CAPTCHA_DEV_BYPASS": "true"}, nil)
	captcha, err := captchaFromEnv(dev)
	if err != nil || dev.Err() != nil {
		t.Fatalf("开发旁路 = %v / %v", err, dev.Err())
	}
	ctx := context.Background()
	if ok, _ := captcha.Verify(ctx, "mock-captcha-ok", "127.0.0.1"); !ok {
		t.Fatal("开发旁路应接受 mock-captcha-ok")
	}
	if ok, _ := captcha.Verify(ctx, "other", "127.0.0.1"); ok {
		t.Fatal("开发旁路只接受 mock-captcha-ok")
	}
}
