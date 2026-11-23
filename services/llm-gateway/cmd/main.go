// llm-gateway 进程：OpenAI 兼容模型的场景路由、配额、限流、熔断与计量（docs/platform/07 §10）。
//
// 配置（全部带 VC_ 前缀；密钥只从 *_FILE 指向的文件读取）：
//
//	必填：MYSQL_DSN、REDIS_ADDR、AGENT_INTERNAL_KEY_FILE（内部调用密钥，与 agent 共用）
//	可选：REDIS_PASSWORD_FILE、KEY_PREFIX=vc:、LLM_ADDR=127.0.0.1:9016（Kitex）、LLM_HTTP_ADDR=127.0.0.1:8016（流式）、
//	      PROBE_ADDR=:8082、LLM_MINUTE_TOKENS=2000000（全局每分钟预算）、
//	      LLM_BREAKER_FAILURES=5、LLM_BREAKER_WINDOW=1m、LLM_BREAKER_OPEN=30s、MIGRATE_ONLY=false
//	模型：LLM_MODELS=逗号分隔的模型名（例 qwen-max-latest,deepseek-v3），默认空，即全部不可用。每个模型 <M>（名称转大写、- 与 . 换成 _）：
//	      LLM_MODEL_<M>_BASE_URL（必填）、LLM_MODEL_<M>_PROVIDER（必填，账本里的提供方名）、LLM_MODEL_<M>_ID（默认同模型名）、
//	      LLM_MODEL_<M>_API_KEY_FILE（未设置则该模型不可用）、LLM_MODEL_<M>_RPM=60、
//	      LLM_MODEL_<M>_INPUT_MICROS_PER_MILLION / _OUTPUT_MICROS_PER_MILLION / _CACHED_MICROS_PER_MILLION=0（每百万 token 单价，微元）
//	场景：LLM_SCENES=buyer_chat,merchant_chat。每个场景 <S>：LLM_ROUTE_<S>_PRIMARY、LLM_ROUTE_<S>_FALLBACK（默认空）、
//	      LLM_ROUTE_<S>_TIMEOUT（首包超时，买家 30s、商家 45s、其他 30s）、LLM_ROUTE_<S>_MAX_OUTPUT=4096、
//	      LLM_ROUTE_<S>_DAILY_TOKENS（每主体日配额，买家 200000、商家 600000、其他 200000）。
//	      主模型为空的场景视为未配置，调用返回 LLM_UNAVAILABLE。
//
// 停机顺序：摘除就绪 → 停 HTTP 流（等待在途流结束）与 Kitex → 关 Redis → 关 MySQL。
package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/llm/llmservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	llm "github.com/Zesadv7/voyacart-agent/services/llm-gateway"
	"github.com/redis/go-redis/v9"
)

func main() {
	log := observe.NewLogger(os.Stdout, "llm-gateway", slog.LevelInfo)
	if err := run(log); err != nil {
		log.Error("llm-gateway 退出", "err", err)
		os.Exit(1)
	}
}

func envName(s string) string {
	return strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(s))
}

// loadConfig 读取模型与场景路由；配置错误一次性汇总返回，不用默认值掩盖非法输入。
func loadConfig(env *config.Env) (llm.Config, error) {
	c := llm.Config{
		Prefix:       env.String("KEY_PREFIX", "vc:"),
		Endpoints:    map[string]llm.Endpoint{},
		Routes:       map[string]llm.Route{},
		MinuteTokens: int64(env.Int("LLM_MINUTE_TOKENS", 2000000)),
		Breaker:      llm.Breaker{Failures: env.Int("LLM_BREAKER_FAILURES", 5), Window: env.Duration("LLM_BREAKER_WINDOW", time.Minute), OpenFor: env.Duration("LLM_BREAKER_OPEN", 30*time.Second)},
	}
	var bad []error
	for _, label := range env.List("LLM_MODELS", nil) {
		k := "LLM_MODEL_" + envName(label) + "_"
		ep := llm.Endpoint{
			Label: label, Provider: env.Required(k + "PROVIDER"), BaseURL: env.Required(k + "BASE_URL"), Model: env.String(k+"ID", label),
			RPM:                    env.Int(k+"RPM", 60),
			InputMicrosPerMillion:  int64(env.Int(k+"INPUT_MICROS_PER_MILLION", 0)),
			OutputMicrosPerMillion: int64(env.Int(k+"OUTPUT_MICROS_PER_MILLION", 0)),
			CachedMicrosPerMillion: int64(env.Int(k+"CACHED_MICROS_PER_MILLION", 0)),
		}
		if env.String(k+"API_KEY_FILE", "") != "" {
			ep.APIKey = string(env.Secret(k + "API_KEY"))
		}
		if ep.RPM <= 0 || ep.InputMicrosPerMillion < 0 || ep.OutputMicrosPerMillion < 0 || ep.CachedMicrosPerMillion < 0 {
			bad = append(bad, fmt.Errorf("模型 %s 的 RPM 或单价不合法", label))
		}
		c.Endpoints[label] = ep
	}
	timeouts := map[string]time.Duration{"buyer_chat": 30 * time.Second, "merchant_chat": 45 * time.Second}
	quotas := map[string]int{"buyer_chat": 200000, "merchant_chat": 600000}
	for _, scene := range env.List("LLM_SCENES", []string{"buyer_chat", "merchant_chat"}) {
		k := "LLM_ROUTE_" + envName(scene) + "_"
		timeout, quota := timeouts[scene], quotas[scene]
		if timeout == 0 {
			timeout, quota = 30*time.Second, 200000
		}
		r := llm.Route{Primary: env.String(k+"PRIMARY", ""), Fallback: env.String(k+"FALLBACK", ""), FirstTokenTimeout: env.Duration(k+"TIMEOUT", timeout), MaxOutput: env.Int(k+"MAX_OUTPUT", 4096), DailyTokens: int64(env.Int(k+"DAILY_TOKENS", quota))}
		for _, label := range []string{r.Primary, r.Fallback} {
			if _, ok := c.Endpoints[label]; label != "" && !ok {
				bad = append(bad, fmt.Errorf("场景 %s 引用了未在 VC_LLM_MODELS 中声明的模型 %s", scene, label))
			}
		}
		if (r.Primary == "" && r.Fallback != "") || (r.Fallback != "" && r.Fallback == r.Primary) || r.FirstTokenTimeout < time.Second || r.FirstTokenTimeout > 120*time.Second || r.MaxOutput <= 0 || r.MaxOutput > 32768 || r.DailyTokens <= 0 {
			bad = append(bad, fmt.Errorf("场景 %s 的主备模型、超时（1–120 秒）、输出上限或日配额不合法", scene))
		}
		c.Routes[scene] = r
	}
	if c.MinuteTokens <= 0 || c.Breaker.Failures <= 0 || c.Breaker.Window <= 0 || c.Breaker.OpenFor <= 0 {
		bad = append(bad, errors.New("全局分钟预算或熔断参数不合法"))
	}
	return c, errors.Join(append([]error{env.Err()}, bad...)...)
}

func run(log *slog.Logger) error {
	env := config.FromOS()
	dsn := env.Required("MYSQL_DSN")
	if env.Bool("MIGRATE_ONLY", false) {
		if err := env.Err(); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		db, err := store.OpenConfigured(ctx, env, dsn, store.Pool{MaxOpen: 2, MaxIdle: 1, MaxLifetime: time.Minute})
		if err != nil {
			return err
		}
		return errors.Join(llm.MigrateFresh(ctx, db), db.Close())
	}
	redisAddr := env.Required("REDIS_ADDR")
	var redisPassword string
	if env.String("REDIS_PASSWORD_FILE", "") != "" {
		redisPassword = string(env.Secret("REDIS_PASSWORD"))
	}
	secret := string(env.Secret("AGENT_INTERNAL_KEY"))
	addr := env.String("LLM_ADDR", "127.0.0.1:9016")
	httpAddr := env.String("LLM_HTTP_ADDR", "127.0.0.1:8016")
	probeAddr := env.String("PROBE_ADDR", ":8082")
	c, err := loadConfig(env)
	if err != nil {
		return err
	}
	ctx := context.Background()
	db, err := store.OpenConfigured(ctx, env, dsn, store.Pool{MaxOpen: 16, MaxIdle: 4, MaxLifetime: time.Hour})
	if err != nil {
		return err
	}
	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, Password: redisPassword})
	if err := rdb.Ping(ctx).Err(); err != nil {
		return errors.Join(err, rdb.Close(), db.Close())
	}
	gw := &llm.Gateway{DB: db, Redis: rdb, Config: c, Provider: &llm.Provider{Client: &http.Client{Timeout: 190 * time.Second}}}
	routes, err := gw.Routes(ctx)
	if err != nil {
		return errors.Join(err, rdb.Close(), db.Close())
	}
	for _, r := range routes {
		log.Info("模型路由", "scene", r.Scene, "primary", r.Primary, "fallback", r.Fallback, "available", r.Available, "breaker", r.Breaker)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return errors.Join(err, rdb.Close(), db.Close())
	}
	kitex := llmservice.NewServer(&llm.RPC{Gateway: gw}, rpc.ServerOptions(listener)...)
	stream := &http.Server{Addr: httpAddr, Handler: gw.Handler(secret), ReadHeaderTimeout: 5 * time.Second}
	app := lifecycle.NewService(log, "llm-gateway")
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.AddCheck("redis", func(ctx context.Context) error { return rdb.Ping(ctx).Err() })
	// OnStop 逆序执行：先停接入，再关 Redis，最后关 MySQL（在途流结束时还要写账本）。
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	app.OnStop("redis", func(context.Context) error { return rdb.Close() })
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	app.OnStop("stream", func(ctx context.Context) error { return stream.Shutdown(ctx) })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("kitex 退出", "err", err)
		}
	}()
	go func() {
		if err := stream.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			log.Error("流式 HTTP 退出", "err", err)
		}
	}()
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "llm-gateway", app.Probes(), gw.OpsCalls), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := probes.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			log.Error("探针 HTTP 退出", "err", err)
		}
	}()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	return app.Wait(context.Background())
}
