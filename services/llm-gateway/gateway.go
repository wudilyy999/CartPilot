// Package llmgateway 提供真实 OpenAI 兼容流式调用；不包含生产用伪模型。
// 路由、配额、限流、熔断与计量见 docs/platform/07 §10。
package llmgateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/ratelimit"
	"github.com/redis/go-redis/v9"
)

type Function struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Arguments   string          `json:"arguments,omitempty"`
}
type Tool struct {
	Type     string   `json:"type"`
	Function Function `json:"function"`
}
type ToolCall struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Function Function `json:"function"`
}
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// Request 的 Scene 决定路由与配额（buyer_chat、merchant_chat 等）；Subject 是配额主体，由调用方填写已鉴权身份。
type Request struct {
	CallID    string    `json:"call_id"`
	RunID     string    `json:"run_id"`
	Subject   string    `json:"subject"`
	Scene     string    `json:"scene"`
	Messages  []Message `json:"messages"`
	Tools     []Tool    `json:"tools,omitempty"`
	MaxTokens int       `json:"max_tokens"`
}
type Usage struct {
	Input   int64 `json:"prompt_tokens"`
	Output  int64 `json:"completion_tokens"`
	Total   int64 `json:"total_tokens"`
	Details struct {
		Cached int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}
type CallDelta struct {
	Index    int      `json:"index"`
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Function Function `json:"function"`
}
type Chunk struct {
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Content   string      `json:"content"`
			ToolCalls []CallDelta `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *Usage `json:"usage,omitempty"`
}

// Endpoint 是路由可选的一个模型（A-AI-02 里的“模型”）：Label 是路由与账本使用的名称，Model 是提供方的模型 ID。
// 没有 APIKey 的模型视为不可用，绝不以伪造回答顶替。
type Endpoint struct {
	Label, Provider, BaseURL, APIKey, Model                               string
	RPM                                                                   int
	InputMicrosPerMillion, OutputMicrosPerMillion, CachedMicrosPerMillion int64
}

// Route 是场景路由：主模型、备用模型、首包超时、单次最大输出与每个主体的日 token 配额。
type Route struct {
	Primary, Fallback string
	FirstTokenTimeout time.Duration
	MaxOutput         int
	DailyTokens       int64
}

// Breaker 按模型统计：Window 内连续失败 Failures 次（中间任一成功清零）即打开 OpenFor；到期后进入半开并放行请求，
// 半开期间一次失败立即重新打开、一次成功关闭。
type Breaker struct {
	Failures        int
	Window, OpenFor time.Duration
}

type Config struct {
	Prefix       string
	Endpoints    map[string]Endpoint
	Routes       map[string]Route
	MinuteTokens int64 // 全局每分钟 token 预算，跨实例共享
	Breaker      Breaker
}

type Gateway struct {
	DB       *sql.DB
	Redis    redis.UniversalClient
	Config   Config
	Provider *Provider
}

var Unavailable = errs.New(503, "LLM_UNAVAILABLE", "模型未配置或提供方不可用")
var QuotaExceeded = errs.New(429, "LLM_QUOTA_EXCEEDED", "模型预算不足")
var FirstTokenTimeout = errs.New(504, "LLM_TIMEOUT", "模型在首包超时内没有返回内容")

const reserveScript = `
local day=tonumber(redis.call('GET',KEYS[1]) or '0')
local minute=tonumber(redis.call('GET',KEYS[2]) or '0')
local n=tonumber(ARGV[1])
if day+n>tonumber(ARGV[2]) or minute+n>tonumber(ARGV[3]) then return 0 end
redis.call('INCRBY',KEYS[1],n); redis.call('EXPIRE',KEYS[1],172800)
redis.call('INCRBY',KEYS[2],n); redis.call('EXPIRE',KEYS[2],7200)
return 1`
const settleScript = `
redis.call('INCRBY',KEYS[1],ARGV[1]); redis.call('INCRBY',KEYS[2],ARGV[1]); return 1`

// 半开期只放行一个跨实例探测。探测过期后仅新请求持有的凭据可以改变半开状态。
const permitScript = `
if redis.call('EXISTS',KEYS[2])==1 then return '0' end
local generation=redis.call('GET',KEYS[5])
if not generation then
  generation='initial:'..ARGV[1]
  redis.call('SET',KEYS[5],generation)
end
if redis.call('EXISTS',KEYS[3])==0 then return '1:'..generation end
if redis.call('SET',KEYS[4],ARGV[1],'PX',ARGV[2],'NX') then return '2:'..generation end
return '0' `

const finishScript = `
if redis.call('GET',KEYS[5])~=ARGV[7] then return 0 end
local probe=ARGV[2]=='2'
if probe then
  if redis.call('GET',KEYS[4])~=ARGV[1] then return 0 end
  redis.call('DEL',KEYS[4])
elseif redis.call('EXISTS',KEYS[3])==1 then
  return 0
end
local verdict=ARGV[3]
if verdict=='success' then
  redis.call('DEL',KEYS[1],KEYS[2],KEYS[3])
  return 1
end
if verdict~='failure' then return 1 end
local trip=probe
if not probe then
  local n=redis.call('INCR',KEYS[1])
  if n==1 then redis.call('PEXPIRE',KEYS[1],ARGV[5]) end
  trip=n>=tonumber(ARGV[4])
end
if trip then
  redis.call('SET',KEYS[2],1,'PX',ARGV[6])
  redis.call('SET',KEYS[3],1)
  redis.call('SET',KEYS[5],'tripped:'..ARGV[1])
  redis.call('DEL',KEYS[1])
end
return 1`

const maxProviderDuration = 190 * time.Second

// chain 是一次请求的候选模型：主模型、备用模型（只取配置了密钥的）。只有一个可用模型时对它重试一次。
func (c Config) chain(r Route) []Endpoint {
	out := []Endpoint{}
	for _, label := range []string{r.Primary, r.Fallback} {
		if ep, ok := c.Endpoints[label]; ok && ep.APIKey != "" {
			out = append(out, ep)
		}
	}
	if len(out) == 1 {
		out = append(out, out[0])
	}
	return out
}

func (g *Gateway) breakerKeys(label string) []string {
	base := g.Config.Prefix + "{llm}:cb:" + label + ":"
	return []string{base + "fails", base + "open", base + "probe", base + "active", base + "generation"}
}

// breakerState 返回 closed、open 或 half_open。
func (g *Gateway) breakerState(ctx context.Context, label string) (string, error) {
	k := g.breakerKeys(label)
	n, err := g.Redis.Exists(ctx, k[1]).Result()
	if err != nil || n == 1 {
		return "open", err
	}
	n, err = g.Redis.Exists(ctx, k[2]).Result()
	if err != nil || n == 1 {
		return "half_open", err
	}
	return "closed", nil
}

// Stream 按场景路由调用模型：每次请求最多两次提供方调用，且第二次只发生在第一次被提供方以 429 明确拒绝、尚未产生任何内容时。
// 预占配额在提供方确认未消费时退回，在消费未知时保留，绝不因重试重复计费。
func (g *Gateway) Stream(ctx context.Context, req Request, emit func(Chunk) error) (usage *Usage, err error) {
	c := g.Config
	route, ok := c.Routes[req.Scene]
	if !ok {
		return nil, errs.InvalidField("scene", "未配置的场景")
	}
	chain := c.chain(route)
	if len(chain) == 0 {
		return nil, Unavailable
	}
	if req.CallID == "" || len(req.CallID) > 100 || req.Subject == "" || len(req.Subject) > 100 || len(req.RunID) > 64 || len(req.Messages) == 0 || req.MaxTokens <= 0 || req.MaxTokens > route.MaxOutput {
		return nil, errs.Invalid("模型请求标识、消息或输出预算不合法")
	}
	body, err := json.Marshal(struct {
		Messages []Message `json:"messages"`
		Tools    []Tool    `json:"tools,omitempty"`
	}{req.Messages, req.Tools})
	if err != nil {
		return nil, err
	}
	if len(body) > 512*1024 {
		return nil, errs.Invalid("模型上下文过大")
	}
	// UTF-8 字节上界保守预留；不把估算值冒充提供方 usage。
	reserved := int64(len(body) + req.MaxTokens + 1024)
	start := time.Now().UTC()
	used := chain[0]
	_, err = g.DB.ExecContext(ctx, `INSERT INTO llm_call (call_id,run_id,subject,scene,provider,model,status,reserved_tokens,created_at) VALUES (?,?,?,?,?,?,'reserving',?,?)`, req.CallID, req.RunID, req.Subject, req.Scene, used.Provider, used.Label, reserved, start)
	if err != nil {
		return nil, err
	}
	keys := []string{c.Prefix + "{llm}:day:" + start.Format("20060102") + ":" + req.Scene + ":" + req.Subject, c.Prefix + "{llm}:minute:" + start.Format("200601021504")}
	status, attempts := "failed", 0
	held, charge := false, int64(0) // charge 是最终计入配额的 token：确认未消费为 0，消费未知为预占值
	defer func() {
		endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if held && charge != reserved {
			err = errors.Join(err, g.Redis.Eval(endCtx, settleScript, keys, charge-reserved).Err())
		}
		var input, output, cached, total, cost any
		if usage != nil {
			input, output, cached, total = usage.Input, usage.Output, usage.Details.Cached, usage.Total
			cost = ((usage.Input-usage.Details.Cached)*used.InputMicrosPerMillion + usage.Details.Cached*used.CachedMicrosPerMillion + usage.Output*used.OutputMicrosPerMillion + 999999) / 1000000
		}
		_, e := g.DB.ExecContext(endCtx, `UPDATE llm_call SET status=?,provider=?,model=?,attempts=?,input_tokens=?,output_tokens=?,cached_tokens=?,total_tokens=?,cost_micros=?,latency_ms=?,updated_at=UTC_TIMESTAMP(3) WHERE call_id=?`, status, used.Provider, used.Label, attempts, input, output, cached, total, cost, time.Since(start).Milliseconds(), req.CallID)
		err = errors.Join(err, e)
	}()
	granted, err := g.Redis.Eval(ctx, reserveScript, keys, reserved, route.DailyTokens, c.MinuteTokens).Int()
	if err != nil {
		return nil, err
	}
	if granted == 0 {
		status = "quota_denied"
		return nil, QuotaExceeded
	}
	held = true
	limiter := ratelimit.New(g.Redis, c.Prefix)
	var skipped error
	for _, ep := range chain {
		state, err := g.breakerState(ctx, ep.Label)
		if err != nil {
			return nil, err
		}
		if state == "open" {
			skipped = errors.Join(skipped, fmt.Errorf("llm: %s 熔断中", ep.Label))
			continue
		}
		d, err := limiter.TokenBucket(ctx, "llm:"+ep.Label, float64(ep.RPM)/60, ep.RPM)
		if err != nil {
			return nil, err
		}
		if !d.Allowed {
			skipped = errors.Join(skipped, fmt.Errorf("llm: %s 达到每分钟请求上限", ep.Label))
			continue
		}
		breakerKeys := g.breakerKeys(ep.Label)
		permitKey := fmt.Sprintf("%s:%d", req.CallID, attempts+1)
		permitResult, err := g.Redis.Eval(ctx, permitScript, breakerKeys, permitKey, (maxProviderDuration + 5*time.Second).Milliseconds()).Text()
		if err != nil {
			return nil, err
		}
		permit, generation, _ := strings.Cut(permitResult, ":")
		if permit == "0" {
			skipped = errors.Join(skipped, fmt.Errorf("llm: %s 未取得熔断探测名额", ep.Label))
			continue
		}
		attempts++
		used = ep
		started := false
		var callerErr error
		// 首包超时只取消本次提供方调用；收到首个分片后由调用方的运行预算约束。
		bounded, stopProvider := context.WithTimeout(ctx, maxProviderDuration)
		callCtx, cancel := context.WithCancelCause(bounded)
		timer := time.AfterFunc(route.FirstTokenTimeout, func() { cancel(FirstTokenTimeout) })
		usage, err = g.Provider.Stream(callCtx, ep, req, func(ch Chunk) error {
			timer.Stop()
			started = true
			if e := emit(ch); e != nil {
				callerErr = e
				return e
			}
			return nil
		})
		timer.Stop()
		if err != nil && errors.Is(context.Cause(callCtx), FirstTokenTimeout) {
			err = errors.Join(FirstTokenTimeout, err)
		}
		cancel(nil)
		stopProvider()
		var pe *ProviderError
		rejected := !started && errors.As(err, &pe) && pe.Status < 500
		verdict := "neutral"
		switch {
		case err == nil:
			status, charge, verdict = "succeeded", usage.Total, "success"
		case !rejected:
			// 调用已发出，只要未确认拒绝，就先保留计费事实，即使随后 Redis 出错。
			status, charge = "outcome_unknown", reserved
			if usage != nil {
				status, charge = "failed", usage.Total
			}
		}
		if err != nil && ctx.Err() == nil && callerErr == nil && (!rejected || pe.Status == 429 || pe.Status == 401 || pe.Status == 403 || pe.Status >= 500) {
			verdict = "failure"
		}
		finishCtx, stopFinish := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		breakerErr := g.Redis.Eval(finishCtx, finishScript, breakerKeys, permitKey, permit, verdict, c.Breaker.Failures, c.Breaker.Window.Milliseconds(), c.Breaker.OpenFor.Milliseconds(), generation).Err()
		stopFinish()
		if breakerErr != nil {
			return usage, errors.Join(err, breakerErr)
		}
		if err == nil {
			return usage, nil
		}
		if rejected && pe.Status == 429 {
			skipped = errors.Join(skipped, err)
			continue
		}
		if rejected {
			return nil, errors.Join(Unavailable.With("provider_status", pe.Status), err)
		}
		return usage, err
	}
	status = "unavailable"
	return nil, errors.Join(Unavailable, skipped)
}

// Available 表示至少有一个场景配置了带密钥的模型。
func (g *Gateway) Available() bool {
	for _, r := range g.Config.Routes {
		if len(g.Config.chain(r)) > 0 {
			return true
		}
	}
	return false
}

// RouteStatus 与前端 ModelRoute（A-AI-02）一致；breaker 是主模型的熔断状态，available 表示主备至少一个有密钥。
type RouteStatus struct {
	MaxOutput        int    `json:"max_output"`
	Scene            string `json:"scene"`
	Primary          string `json:"primary"`
	Fallback         string `json:"fallback,omitempty"`
	TimeoutMS        int64  `json:"timeout_ms"`
	DailyQuotaTokens int64  `json:"daily_quota_tokens"`
	Breaker          string `json:"breaker"`
	Available        bool   `json:"available"`
}

func (g *Gateway) Routes(ctx context.Context) ([]RouteStatus, error) {
	out := []RouteStatus{}
	for scene, r := range g.Config.Routes {
		state, err := g.breakerState(ctx, r.Primary)
		if err != nil {
			return nil, err
		}
		out = append(out, RouteStatus{Scene: scene, MaxOutput: r.MaxOutput, Primary: r.Primary, Fallback: r.Fallback, TimeoutMS: r.FirstTokenTimeout.Milliseconds(), DailyQuotaTokens: r.DailyTokens, Breaker: state, Available: len(g.Config.chain(r)) > 0})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Scene < out[j].Scene })
	return out, nil
}

// Meter 是 A-AI-01 的模型调用计量：按 UTC 日、场景与实际使用的模型汇总。消费未知的调用单独计数，不计入 token 与成本。
type Meter struct {
	Date         string `json:"date"`
	Scene        string `json:"scene"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Calls        int64  `json:"calls"`
	Succeeded    int64  `json:"succeeded"`
	Failed       int64  `json:"failed"`
	Unknown      int64  `json:"outcome_unknown"`
	Rejected     int64  `json:"rejected"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	CachedTokens int64  `json:"cached_tokens"`
	CostMicros   int64  `json:"cost_micros"`
	AvgLatencyMS int64  `json:"avg_latency_ms"`
}

func (g *Gateway) Metering(ctx context.Context, from, to time.Time) ([]Meter, error) {
	if !from.Before(to) || to.Sub(from) > 31*24*time.Hour {
		return nil, errs.Invalid("统计区间须大于 0 且不超过 31 天")
	}
	rows, err := g.DB.QueryContext(ctx, `SELECT DATE_FORMAT(created_at,'%Y-%m-%d'),scene,provider,model,COUNT(*),
 SUM(status='succeeded'),SUM(status='failed'),SUM(status='outcome_unknown' OR (status='reserving' AND created_at<UTC_TIMESTAMP(3)-INTERVAL 5 MINUTE)),SUM(status IN ('quota_denied','unavailable')),
 COALESCE(SUM(input_tokens),0),COALESCE(SUM(output_tokens),0),COALESCE(SUM(cached_tokens),0),COALESCE(SUM(cost_micros),0),CAST(COALESCE(AVG(latency_ms),0) AS SIGNED)
 FROM llm_call WHERE created_at>=? AND created_at<? GROUP BY 1,2,3,4 ORDER BY 1,2,3,4`, from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Meter{}
	for rows.Next() {
		var m Meter
		if err := rows.Scan(&m.Date, &m.Scene, &m.Provider, &m.Model, &m.Calls, &m.Succeeded, &m.Failed, &m.Unknown, &m.Rejected, &m.InputTokens, &m.OutputTokens, &m.CachedTokens, &m.CostMicros, &m.AvgLatencyMS); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func ValidateUsage(u *Usage) error {
	if u == nil || u.Input < 0 || u.Output < 0 || u.Total != u.Input+u.Output || u.Details.Cached < 0 || u.Details.Cached > u.Input {
		return fmt.Errorf("llm: 提供方 usage 缺失或不合法")
	}
	return nil
}
