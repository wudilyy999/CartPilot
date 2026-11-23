// agent 进程（docs/platform/07 §3）。同一镜像按 VC_AGENT_ROLES 启用角色，可在一个进程里同时启用多个：
//
//	server  ：Kitex 接口（会话、运行准入、预览决策、页面提示、托管任务、记忆与反馈）与受信网关转发的 SSE 事件流；
//	          后台对 executing 预览做只读查单收敛。
//	worker  ：消费 Redis Stream agent:runs 执行运行；回收失去租约的运行（标为 interrupted，不自动续跑）并补投未领取的排队运行。
//	trigger ：消费组 cg_agent_trigger 订阅平台事件，匹配托管任务写入待核对；定时核对规则、投递站内信、产生后台运行。
//	任一角色都运行发布循环：把运行排队与运行事件从 MySQL 投递到 Redis（多实例按行锁串行，不会重复）。
//
// 配置（全部带 VC_ 前缀；密钥只从 *_FILE 指向的文件读取）：
//
//	必填：MYSQL_DSN；非迁移模式另需 REDIS_ADDRS（兼容 REDIS_ADDR）、AGENT_INTERNAL_KEY_FILE、AGENT_COMMERCE_URL
//	      server 角色另需 AGENT_BUYER_WRITE_KEY_FILE
//	可选：AGENT_ROLES=server,worker,trigger、REDIS_CLUSTER（集群单种子时设 true）、REDIS_PASSWORD_FILE、KEY_PREFIX=vc:、ETCD_ENDPOINTS=127.0.0.1:2379、
//	      AGENT_ADDR=127.0.0.1:9015（Kitex）、AGENT_HTTP_ADDR=127.0.0.1:8015（SSE）、PROBE_ADDR=:8082、
//	      AGENT_DELEGATION_URL（默认同 AGENT_COMMERCE_URL）、AGENT_NOTIFY_URL（默认同 AGENT_COMMERCE_URL）、
//	      LLM_GATEWAY_URL=http://127.0.0.1:8016、AGENT_WORKERS=4（worker 并发数）、AGENT_QUEUE_LIMIT=200（排队上限）、
//	      MQ_ENDPOINT=127.0.0.1:8081、MQ_TLS=false（trigger 使用）、MIGRATE_ONLY=false
//
// 停机顺序：摘除就绪 → 停 SSE 与 Kitex（不再接入）→ 停事件消费与 worker（在途运行标为 interrupted）→ 停后台循环
// → 释放发号租约 → 关 etcd、Redis、MySQL。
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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/agent/agentmetricsservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/agent/agentservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	agent "github.com/Zesadv7/voyacart-agent/services/agent"
	llm "github.com/Zesadv7/voyacart-agent/services/llm-gateway"
	"github.com/redis/go-redis/v9"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func main() {
	log := observe.NewLogger(os.Stdout, "agent", slog.LevelInfo)
	if err := run(log); err != nil {
		log.Error("agent 退出", "err", err)
		os.Exit(1)
	}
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
		return errors.Join(agent.MigrateFresh(ctx, db), db.Close())
	}
	roles := env.List("AGENT_ROLES", []string{"server", "worker", "trigger"})
	redisAddrs := env.List("REDIS_ADDRS", env.List("REDIS_ADDR", nil))
	redisCluster := env.Bool("REDIS_CLUSTER", false)
	var redisPassword string
	if env.String("REDIS_PASSWORD_FILE", "") != "" {
		redisPassword = string(env.Secret("REDIS_PASSWORD"))
	}
	secret := string(env.Secret("AGENT_INTERNAL_KEY"))
	var metricsKey string
	if env.String("AGENT_METRICS_RPC_KEY_FILE", "") != "" {
		key, err := rpc.LoadOperationsKey(env, "AGENT_METRICS_RPC_KEY")
		if err != nil {
			return err
		}
		metricsKey = key
	}
	var writeKey, merchantWriteKey string
	if slices.Contains(roles, "server") {
		key, err := rpc.LoadOperationsKey(env, "AGENT_BUYER_WRITE_KEY")
		if err != nil {
			return err
		}
		if strings.EqualFold(secret, key) {
			return errors.New("助手通用密钥与买家写入密钥须相互独立")
		}
		writeKey = key
	}
	commerceURL := env.Required("AGENT_COMMERCE_URL")
	merchantURL := env.String("AGENT_MERCHANT_COMMERCE_URL", "")
	if slices.Contains(roles, "server") && merchantURL != "" {
		key, err := rpc.LoadOperationsKey(env, "AGENT_MERCHANT_WRITE_KEY")
		if err != nil {
			return err
		}
		if strings.EqualFold(key, secret) || strings.EqualFold(key, writeKey) {
			return errors.New("商家助手写入密钥须独立")
		}
		merchantWriteKey = key
	}
	delegationURL := env.String("AGENT_DELEGATION_URL", commerceURL)
	notifyURL := env.String("AGENT_NOTIFY_URL", commerceURL)
	llmURL := env.String("LLM_GATEWAY_URL", "http://127.0.0.1:8016")
	prefix := env.String("KEY_PREFIX", "vc:")
	endpoints := env.List("ETCD_ENDPOINTS", []string{"127.0.0.1:2379"})
	addr := env.String("AGENT_ADDR", "127.0.0.1:9015")
	httpAddr := env.String("AGENT_HTTP_ADDR", "127.0.0.1:8015")
	probeAddr := env.String("PROBE_ADDR", ":8082")
	workers := env.Int("AGENT_WORKERS", 4)
	queueLimit := env.Int("AGENT_QUEUE_LIMIT", 200)
	splitTriggers := env.Bool("AGENT_SPLIT_TRIGGER_GROUPS", true)
	if err := env.Err(); err != nil {
		return err
	}
	if len(redisAddrs) == 0 {
		return errors.New("VC_REDIS_ADDRS 或 VC_REDIS_ADDR 须提供至少一个地址")
	}
	if len(roles) == 0 || workers <= 0 || queueLimit <= 0 {
		return errors.New("VC_AGENT_ROLES 不能为空，VC_AGENT_WORKERS 与 VC_AGENT_QUEUE_LIMIT 须为正数")
	}
	for _, r := range roles {
		if r != "server" && r != "worker" && r != "trigger" {
			return fmt.Errorf("VC_AGENT_ROLES 含未知角色 %q（只能是 server、worker、trigger）", r)
		}
	}
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	instance := host + ":" + strconv.Itoa(os.Getpid())

	ctx := context.Background()
	app := lifecycle.NewService(log, "agent")
	// 下面先注册的后停：存储最先注册、最后关闭。
	db, err := store.OpenConfigured(ctx, env, dsn, store.Pool{MaxOpen: 32, MaxIdle: 8, MaxLifetime: time.Hour})
	if err != nil {
		return err
	}
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	rdb := redis.NewUniversalClient(&redis.UniversalOptions{Addrs: redisAddrs, Password: redisPassword, IsClusterMode: redisCluster})
	app.OnStop("redis", func(context.Context) error { return rdb.Close() })
	app.AddCheck("redis", func(ctx context.Context) error { return rdb.Ping(ctx).Err() })
	etcd, err := clientv3.New(clientv3.Config{Endpoints: endpoints, DialTimeout: 5 * time.Second})
	if err != nil {
		return errors.Join(err, app.Shutdown())
	}
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	lease, err := idgen.AcquireMachine(ctx, etcd, "agent@"+instance, 30*time.Second)
	if err != nil {
		return errors.Join(err, app.Shutdown())
	}
	app.FailWhen("idgen", lease.Lost, idgen.ErrLeaseLost, lease.Check)
	app.OnStop("idgen", func(ctx context.Context) error { return lease.Release(ctx) })

	// 模型流式调用由运行墙钟（买家 90 秒、商家 180 秒）约束，HTTP 客户端只设兜底上限。
	client := &http.Client{Timeout: 190 * time.Second}
	// 平台工具携带内部密钥和短期凭据，只允许访问配置的内部入口。
	platformTransport := http.DefaultTransport.(*http.Transport).Clone()
	platformTransport.Proxy = nil
	platformClient := &http.Client{
		Timeout: client.Timeout, Transport: platformTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	notifyClient := *platformClient
	notifyClient.Timeout = 5 * time.Second
	svc := agent.New(db, rdb, prefix, idgen.FromLease(lease),
		&agent.HTTPCommerce{BaseURL: commerceURL, MerchantBaseURL: merchantURL, ServiceSecret: secret, BuyerWriteKey: writeKey, MerchantWriteKey: merchantWriteKey, Client: platformClient},
		&agent.HTTPDelegator{BaseURL: delegationURL, MerchantBaseURL: merchantURL, ServiceSecret: secret, Client: platformClient},
		&llm.Client{BaseURL: llmURL, Secret: secret, HTTP: client})
	svc.QueueLimit = queueLimit
	svc.Notifier = &agent.HTTPNotifier{BaseURL: notifyURL, ServiceSecret: secret, Client: &notifyClient}

	// 后台循环：每个循环一个 goroutine，出错记日志后等下一轮（数据库或 Redis 的瞬时故障不应让进程退出）。
	loops, stopLoops := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	every := func(name string, interval time.Duration, wake <-chan struct{}, fn func(context.Context) error) {
		fn = runtime.Queues.ObserveJob(name, interval, fn)
		wg.Add(1)
		go func() {
			defer wg.Done()
			tick := time.NewTicker(interval)
			defer tick.Stop()
			for {
				select {
				case <-loops.Done():
					return
				case <-tick.C:
				case <-wake:
				}
				if err := fn(loops); err != nil && loops.Err() == nil {
					log.Error("后台任务失败，下一轮重试", "task", name, "err", err)
					if wake != nil {
						// 持续收到事件时，外部服务故障仍按原扫描间隔退避。
						select {
						case <-loops.Done():
							return
						case <-tick.C:
						}
					}
				}
			}
		}()
	}
	app.OnStop("loops", func(ctx context.Context) error {
		stopLoops()
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	every("publish", 200*time.Millisecond, nil, svc.Publish)

	if slices.Contains(roles, "worker") {
		every("ops-eval", 3*time.Second, nil, svc.RunEvalCase)
		every("recover", 5*time.Second, nil, func(ctx context.Context) error { return errors.Join(svc.Recover(ctx), svc.Requeue(ctx)) })
		// worker 单独取消：停机时在途运行的父上下文结束，运行以 interrupted 收尾。
		runs, stopRuns := context.WithCancel(context.Background())
		var running sync.WaitGroup
		for i := range workers {
			running.Add(1)
			name := "agent:" + instance + ":" + strconv.Itoa(i)
			go func() {
				defer running.Done()
				for runs.Err() == nil {
					if err := svc.Work(runs, name); err != nil && runs.Err() == nil {
						log.Error("worker 出错，1 秒后重新消费", "worker", name, "err", err)
						time.Sleep(time.Second)
					}
				}
			}()
		}
		app.OnStop("workers", func(ctx context.Context) error {
			stopRuns()
			done := make(chan struct{})
			go func() { running.Wait(); close(done) }()
			select {
			case <-done:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}
	if slices.Contains(roles, "trigger") {
		every("automation-checks", time.Second, svc.ChecksReady(), svc.RunChecks)
		legacy := agent.LegacyTriggerTopics()
		groups := agent.TriggerGroups
		if !splitTriggers {
			groups = []agent.TriggerGroup{{Name: "cg_agent_trigger", Topics: legacy, Pollers: 1}}
		}
		for _, group := range groups {
			if err := runtime.StartConsumer(log, db, app, env, group.Name, group.Topics, group.Pollers, svc.HandleEvent); err != nil {
				return errors.Join(err, app.Shutdown())
			}
		}
		for _, group := range agent.TriggerGroups {
			runtime.Queues.RegisterReplay(group.Name, group.Topics, svc.HandleEvent)
		}
		runtime.Queues.RegisterReplay("cg_agent_trigger", legacy, svc.HandleEvent)
	}
	if slices.Contains(roles, "server") {
		every("reconcile-proposals", 5*time.Second, nil, svc.ReconcileProposals)
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return errors.Join(err, app.Shutdown())
		}
		kitex := agentservice.NewServer(&agent.RPC{Service: svc, BuyerWriteKey: writeKey, MerchantWriteKey: merchantWriteKey}, append(rpc.ServerOptions(listener),
			rpc.RequireMerchantKey(merchantWriteKey, "StartProductDraft", "GetProductDraft"),
			rpc.RequireOperationsKey(metricsKey, "GetRuntimeMetrics"))...)
		if metricsKey != "" {
			if err := agentmetricsservice.RegisterService(kitex, svc); err != nil {
				return errors.Join(err, listener.Close(), app.Shutdown())
			}
		}
		app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
		go func() {
			if err := kitex.Run(); err != nil {
				log.Error("kitex 退出", "err", err)
			}
		}()
		// SSE 连接会一直保持到运行结束；停机时先取消处理器上下文，网关凭 Last-Event-ID 重连到其他实例续传。
		streams, stopStreams := context.WithCancel(context.Background())
		sse := &http.Server{Addr: httpAddr, Handler: svc.StreamHandler(secret), ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return streams }}
		app.OnStop("sse", func(ctx context.Context) error {
			stopStreams()
			return sse.Shutdown(ctx)
		})
		go func() {
			if err := sse.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				log.Error("SSE HTTP 退出", "err", err)
			}
		}()
	}
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "agent", app.Probes(), opsapi.Dispatch("ai-", svc.OpsAI, runtime.Queues.Handle)), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := probes.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			log.Error("探针 HTTP 退出", "err", err)
		}
	}()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	log.Info("agent 已启动", "roles", roles, "instance", instance, "workers", workers)
	return app.Wait(context.Background())
}
