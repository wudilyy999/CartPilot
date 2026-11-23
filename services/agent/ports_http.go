package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// HTTPCommerce 面向网关内部的窄接口；真实领域适配由 root 接入。
// 网关必须自行验证用户/委托令牌与当前权限，禁止信任请求 JSON 的身份声明。
type HTTPCommerce struct {
	BaseURL, ServiceSecret string
	MerchantBaseURL        string
	BuyerWriteKey          string
	MerchantWriteKey       string
	Client                 *http.Client
}

func (p *HTTPCommerce) request(ctx context.Context, path, token string, input, output any) error {
	if p.BaseURL == "" || p.ServiceSecret == "" {
		return ToolUnavailable
	}
	b, err := json.Marshal(input)
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(p.BaseURL, "/")+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	if parent := observe.TraceParent(ctx); parent != "" {
		r.Header.Set("traceparent", parent)
	}
	r.Header.Set("X-Internal-Authorization", "Bearer "+p.ServiceSecret)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := p.Client.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		var e errs.Error
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&e); err != nil {
			return errs.New(502, "TOOL_UPSTREAM_INVALID", "工具错误响应不是业务错误").With("upstream_status", resp.StatusCode)
		}
		if e.Code == "" {
			return errs.New(502, "TOOL_UPSTREAM_INVALID", "工具错误响应缺少错误码")
		}
		e.Status = resp.StatusCode
		return &e
	}
	d := json.NewDecoder(io.LimitReader(resp.Body, 512*1024))
	if err := d.Decode(output); err != nil {
		return err
	}
	var tail any
	if err := d.Decode(&tail); err != io.EOF {
		return errs.New(502, "TOOL_UPSTREAM_INVALID", "工具响应包含额外数据")
	}
	return nil
}
func (p *HTTPCommerce) Read(ctx context.Context, a Authority, name string, args json.RawMessage) (ToolResult, error) {
	a.Principal.BuyerSessionID = ""
	a.Principal.MerchantSessionID = ""
	port := *p
	if a.Principal.Role == "merchant" {
		port.BaseURL = p.MerchantBaseURL
	}
	var out ToolResult
	err := port.request(ctx, "/internal/agent-tools/"+url.PathEscape(name), a.Token, struct {
		Authority Authority       `json:"authority"`
		Args      json.RawMessage `json:"args"`
	}{a, args}, &out)
	return out, err
}
func (p *HTTPCommerce) Preview(ctx context.Context, a Authority, kind string, args json.RawMessage) (Preview, error) {
	if kind != CheckoutSubmitKind {
		a.Principal.BuyerSessionID = ""
	}
	a.Principal.MerchantSessionID = ""
	port := *p
	if a.Principal.Role == "merchant" {
		port.BaseURL = p.MerchantBaseURL
	}
	var out Preview
	err := port.request(ctx, "/internal/agent-previews/"+url.PathEscape(kind), a.Token, struct {
		Authority Authority       `json:"authority"`
		Args      json.RawMessage `json:"args"`
	}{a, args}, &out)
	return out, err
}
func (p *HTTPCommerce) Execute(ctx context.Context, a Authority, in Execution) (Outcome, error) {
	if a.Principal.Act != "user" {
		return Outcome{}, errs.AgentScopeDenied
	}
	if in.Kind != CheckoutSubmitKind && in.Kind != "cart_changes" && in.Kind != "aftersale" && in.Kind != "coupon_claims" {
		a.Principal.BuyerSessionID = ""
	}
	port := *p
	port.ServiceSecret = p.BuyerWriteKey
	if a.Principal.Role == "merchant" {
		port.BaseURL, port.ServiceSecret = p.MerchantBaseURL, p.MerchantWriteKey
	} else {
		a.Principal.MerchantSessionID = ""
	}
	var out Outcome
	err := port.request(ctx, "/internal/agent-executions/"+url.PathEscape(in.Kind), a.Token, struct {
		Authority Authority `json:"authority"`
		Execution Execution `json:"execution"`
	}{a, in}, &out)
	return out, err
}
func (p *HTTPCommerce) Lookup(ctx context.Context, owner, kind, key string) (Outcome, error) {
	port := *p
	port.ServiceSecret = p.BuyerWriteKey
	if strings.HasPrefix(owner, "merchant:") && merchantWriteKind(kind) {
		port.BaseURL, port.ServiceSecret = p.MerchantBaseURL, p.MerchantWriteKey
	} else if kind != CheckoutSubmitKind && kind != "cart_changes" && kind != "aftersale" && kind != "coupon_claims" {
		return Outcome{Status: "not_found"}, nil
	}
	var out Outcome
	err := port.request(ctx, "/internal/agent-executions/by-request", "", struct {
		Owner string `json:"owner"`
		Kind  string `json:"kind"`
		Key   string `json:"idempotency_key"`
	}{owner, kind, key}, &out)
	return out, err
}

// HTTPNotifier 把托管提醒交给网关内部入口，由网关转 notify.Send（按 user_type+user_id+idempotency_key 幂等）。
type HTTPNotifier struct {
	BaseURL, ServiceSecret string
	Client                 *http.Client
}

func (p *HTTPNotifier) Notify(ctx context.Context, n Notice) error {
	port := HTTPCommerce{BaseURL: p.BaseURL, ServiceSecret: p.ServiceSecret, Client: p.Client}
	var out struct {
		ID string `json:"id"`
	}
	if err := port.request(ctx, "/internal/agent-notifications", "", n, &out); err != nil {
		return err
	}
	if out.ID == "" {
		return errs.New(502, "NOTIFY_INVALID", "通知服务未返回消息 ID")
	}
	return nil
}

type HTTPDelegator struct {
	BaseURL, ServiceSecret string
	MerchantBaseURL        string
	Client                 *http.Client
}

func (p *HTTPDelegator) Issue(ctx context.Context, principal Principal, run string, ttl time.Duration) (string, error) {
	port := HTTPCommerce{BaseURL: p.BaseURL, ServiceSecret: p.ServiceSecret, Client: p.Client}
	if principal.Role == "merchant" {
		port.BaseURL = p.MerchantBaseURL
	}
	var out struct {
		Token string `json:"token"`
	}
	err := port.request(ctx, "/internal/agent-delegations", "", struct {
		Principal Principal `json:"principal"`
		Run       string    `json:"run_id"`
		TTL       int64     `json:"ttl_seconds"`
	}{principal, run, int64(ttl / time.Second)}, &out)
	if err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", errs.New(502, "DELEGATION_INVALID", "委托服务未签发令牌")
	}
	return out.Token, nil
}
