package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/redis/go-redis/v9"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/agent/agentmetricsservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/llm/llmservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/marketingservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/notify/notifyservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderopsservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment/paymentservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement/settlementservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/user/userlookupservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/cloudwego/kitex/client"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("运营网关退出", "err", err)
		os.Exit(1)
	}
}

func run(args []string) (runErr error) {
	if len(args) > 1 || (len(args) == 1 && args[0] != "bootstrap" && args[0] != "enroll") {
		return errors.New("用法: admin-gateway [bootstrap|enroll]")
	}
	env := config.FromOS()
	dsn := env.String("MYSQL_DSN", "")
	if dsn == "" {
		dsn = string(env.Secret("ADMIN_MYSQL_DSN"))
	}
	seedKey := env.Secret("ADMIN_TOTP_KEY")
	var signingKey []byte
	var operationsKey, arbitrationKey, orderLookupKey, reviewReplayKey, reviewKey, flashOpsKey string
	var proxies []netip.Prefix
	var enrollment accountEnrollment
	if len(args) == 0 {
		signingKey = env.Secret("ADMIN_JWT_PRIVATE")
		seen := make(map[string]bool, 4)
		for name, key := range map[string]*string{
			"SETTLEMENT_RPC_KEY": &operationsKey, "ARBITRATION_RPC_KEY": &arbitrationKey, "ORDER_LOOKUP_RPC_KEY": &orderLookupKey, "ORDER_REVIEW_REPLAY_RPC_KEY": &reviewReplayKey,
			"REVIEW_RPC_KEY": &reviewKey, "FLASH_OPERATIONS_RPC_KEY": &flashOpsKey,
		} {
			value, err := rpc.LoadOperationsKey(env, name)
			if err != nil {
				return err
			}
			*key = value
			normalized := strings.ToLower(value)
			if seen[normalized] {
				return errors.New("各运营领域须配置独立的内部密钥")
			}
			seen[normalized] = true
		}
		for _, raw := range env.List("ADMIN_TRUSTED_PROXY_CIDRS", nil) {
			p, err := netip.ParsePrefix(raw)
			if err != nil {
				return fmt.Errorf("VC_ADMIN_TRUSTED_PROXY_CIDRS: %w", err)
			}
			proxies = append(proxies, p)
		}
	} else {
		enrollment = accountEnrollment{
			Username: env.Required("ADMIN_ENROLL_USERNAME"),
			Password: string(env.Secret("ADMIN_ENROLL_PASSWORD")),
			Seed:     string(env.Secret("ADMIN_ENROLL_TOTP")),
			Name:     env.String("ADMIN_ENROLL_NAME", ""),
		}
	}
	if err := env.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := store.OpenConfigured(ctx, env, dsn, store.Pool{MaxOpen: 20, MaxIdle: 10, MaxLifetime: 10 * time.Minute})
	if err != nil {
		return err
	}
	defer db.Close()
	a := &app{db: db, log: slog.Default(), proxies: proxies, operationsKey: operationsKey, arbitrationKey: arbitrationKey, orderLookupKey: orderLookupKey, reviewReplayKey: reviewReplayKey, reviewKey: reviewKey, flashOpsKey: flashOpsKey}
	if err := a.configureAuth(signingKey, seedKey); err != nil {
		return err
	}
	if len(args) == 0 && len(signingKey) == 0 {
		return errors.New("ADMIN_JWT_PRIVATE 文件不能为空")
	}
	if len(args) != 0 {
		return a.enroll(ctx, enrollment, args[0] == "bootstrap")
	}

	stopTracing, err := observe.StartTracing(context.Background(), "admin-gateway")
	if err != nil {
		return err
	}
	if stopTracing != nil {
		defer func() {
			flush, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			runErr = errors.Join(runErr, stopTracing(flush))
		}()
	}
	// 确认迁移已完成，避免库可连但无表时错误报告网关就绪。
	rows, err := db.QueryContext(ctx, `SELECT id, attempt, attempt_at FROM admin_audit_log LIMIT 0`)
	if err != nil {
		return fmt.Errorf("检查 admin_db 迁移: %w", err)
	}
	if err := rows.Close(); err != nil {
		return err
	}

	if addr := env.String("REDIS_ADDR", ""); addr != "" {
		pwd := ""
		if env.String("REDIS_PASSWORD_FILE", "") != "" {
			pwd = string(env.Secret("REDIS_PASSWORD"))
			if err := env.Err(); err != nil {
				return err
			}
		}
		client := redis.NewClient(&redis.Options{Addr: addr, Password: pwd})
		defer client.Close()
		a.settingsRedis = client
		a.redisPrefix = env.String("REDIS_PREFIX", "vc:")
	}
	a.llmOpsAddr = env.String("LLM_OPS_ADDR", "llm-gateway:8082")
	a.opsServices = map[string]string{}
	for _, name := range env.List("OPS_SERVICES", nil) {
		a.opsServices[name] = env.String(strings.ToUpper(name)+"_OPS_ADDR", name+":8082")
	}
	options := func(envName, addr string) []client.Option {
		return rpc.ClientOptions(env.String(envName, addr), 3*time.Second)
	}
	a.merchant = merchantservice.MustNewClient("merchant", options("MERCHANT_SERVICE_ADDR", "127.0.0.1:8889")...)
	a.product = productmanageservice.MustNewClient("product", options("PRODUCT_SERVICE_ADDR", "127.0.0.1:8890")...)
	a.marketing = marketingservice.MustNewClient("marketing", options("MARKETING_SERVICE_ADDR", "127.0.0.1:8893")...)
	a.order = orderservice.MustNewClient("order", options("ORDER_SERVICE_ADDR", "127.0.0.1:8892")...)
	a.orderOps = orderopsservice.MustNewClient("order", options("ORDER_SERVICE_ADDR", "127.0.0.1:8892")...)
	a.buyerLookup = userlookupservice.MustNewClient("user", options("USER_SERVICE_ADDR", "127.0.0.1:8888")...)
	a.payment = paymentservice.MustNewClient("payment", options("PAYMENT_SERVICE_ADDR", "127.0.0.1:8894")...)
	a.aftersale = aftersaleservice.MustNewClient("aftersale", options("AFTERSALE_SERVICE_ADDR", "127.0.0.1:8899")...)
	a.settlement = settlementservice.MustNewClient("settlement", options("SETTLEMENT_SERVICE_ADDR", "127.0.0.1:8897")...)
	if env.String("AGENT_METRICS_RPC_KEY_FILE", "") != "" {
		key, err := rpc.LoadOperationsKey(env, "AGENT_METRICS_RPC_KEY")
		if err != nil {
			return err
		}
		a.agentMetricsKey = key
		a.agentMetrics = agentmetricsservice.MustNewClient("agent", options("AGENT_SERVICE_ADDR", "127.0.0.1:9015")...)
	}
	a.llm = llmservice.MustNewClient("llm-gateway", options("LLM_SERVICE_ADDR", "127.0.0.1:9016")...)
	a.notify = notifyservice.MustNewClient("notify", options("NOTIFY_SERVICE_ADDR", "127.0.0.1:8896")...)

	srv := &http.Server{
		Addr: env.String("ADMIN_HTTP_ADDR", "127.0.0.1:8017"), Handler: a.handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second,
	}
	stop, unregister := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer unregister()
	exited := make(chan error, 1)
	go func() { exited <- srv.ListenAndServe() }()
	select {
	case err := <-exited:
		return fmt.Errorf("HTTP 启动失败: %w", err)
	case <-stop.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}
