package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/Zesadv7/voyacart-agent/pkg/config"
)

// captchaVerifier 校验前端提交的人机验证凭证。
type captchaVerifier interface {
	Verify(ctx context.Context, token, ip string) (bool, error)
}

// httpCaptcha 调用人机验证服务的校验接口：表单 POST secret、response、remoteip，响应 JSON 的 success 表示通过
// （与常见服务的 siteverify 接口同形）。服务不可用或返回非 200 时报错，不当作未通过。
type httpCaptcha struct {
	url    string
	secret string
	client *http.Client
}

func (h *httpCaptcha) Verify(ctx context.Context, token, ip string) (bool, error) {
	form := url.Values{"secret": {h.secret}, "response": {token}, "remoteip": {ip}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url, strings.NewReader(form.Encode()))
	if err != nil {
		return false, fmt.Errorf("buyer-gateway: 构造人机验证请求: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := h.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("buyer-gateway: 人机验证服务: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("buyer-gateway: 人机验证服务返回 %d", resp.StatusCode)
	}
	var out struct {
		Success bool `json:"success"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return false, fmt.Errorf("buyer-gateway: 解析人机验证结果: %w", err)
	}
	return out.Success, nil
}

// devCaptcha 是开发联调旁路：只接受前端模拟验证发出的 mock-captcha-ok。
type devCaptcha struct{}

func (devCaptcha) Verify(_ context.Context, token, _ string) (bool, error) {
	return token == "mock-captcha-ok", nil
}

// captchaFromEnv 按配置选择校验器。VC_CAPTCHA_DEV_BYPASS=true 只允许与 VC_APP_ENV=dev 同时出现，否则返回错误让启动失败；
// 未开旁路时必须配置 VC_CAPTCHA_VERIFY_URL 与 VC_CAPTCHA_SECRET_FILE，缺失记入 env.Err()。
func captchaFromEnv(env *config.Env) (captchaVerifier, error) {
	appEnv := env.String("APP_ENV", "")
	if env.Bool("CAPTCHA_DEV_BYPASS", false) {
		if appEnv != "dev" {
			return nil, fmt.Errorf("VC_CAPTCHA_DEV_BYPASS 只允许在 VC_APP_ENV=dev 时开启，当前 VC_APP_ENV=%q", appEnv)
		}
		return devCaptcha{}, nil
	}
	verifyURL := env.Required("CAPTCHA_VERIFY_URL")
	secret := env.Secret("CAPTCHA_SECRET")
	return &httpCaptcha{url: verifyURL, secret: string(secret), client: &http.Client{Timeout: rpcTimeout}}, nil
}
