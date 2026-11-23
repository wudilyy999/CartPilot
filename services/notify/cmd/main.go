// notify 服务进程：MySQL、发号与 Kitex（docs/platform/11）。
package main

import (
	"context"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/Zesadv7/voyacart-agent/api/gen/notify/notifyservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/notify/internal/service"
)

func main() {
	log := observe.NewLogger(os.Stdout, "notify", slog.LevelInfo)
	env := config.FromOS()
	addr := env.Required("NOTIFY_ADDR")
	dsn := env.Required("MYSQL_DSN")
	etcdEndpoints := env.List("ETCD_ENDPOINTS", nil)
	probeAddr := env.String("PROBE_ADDR", ":8082")
	redisAddrs := env.List("REDIS_ADDRS", nil)
	redisPrefix := env.String("REDIS_PREFIX", "vc:")
	redisPassword := ""
	if len(redisAddrs) > 0 && env.String("REDIS_PASSWORD_FILE", "") != "" {
		redisPassword = strings.TrimSpace(string(env.Secret("REDIS_PASSWORD")))
	}
	if err := env.Err(); err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	ctx := context.Background()
	db, err := store.OpenConfigured(ctx, env, dsn, store.Pool{MaxOpen: 32, MaxIdle: 8, MaxLifetime: time.Hour})
	if err != nil {
		panic(err)
	}
	etcd, err := clientv3.New(clientv3.Config{Endpoints: etcdEndpoints, DialTimeout: 5 * time.Second})
	if err != nil {
		panic(err)
	}
	lease, err := idgen.AcquireMachine(ctx, etcd, "notify@"+addr, 30*time.Second)
	if err != nil {
		panic(err)
	}
	svc := service.New(db, idgen.FromLease(lease))
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	kitex := notifyservice.NewServer(svc, rpc.ServerOptions(listener)...)
	app := lifecycle.NewService(log, "notify")
	app.FailWhen("idgen", lease.Lost, idgen.ErrLeaseLost, lease.Check)
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	app.OnStop("idgen", func(ctx context.Context) error { return lease.Release(ctx) })
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	if len(redisAddrs) > 0 {
		rdb := redis.NewUniversalClient(&redis.UniversalOptions{Addrs: redisAddrs, Password: redisPassword})
		svc.EnableBuyerEvents()
		app.AddCheck("buyer-events-redis", func(ctx context.Context) error { return rdb.Ping(ctx).Err() })
		app.OnStop("buyer-events-redis", func(context.Context) error { return rdb.Close() })
		publishCtx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			tick := time.NewTicker(250 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-publishCtx.Done():
					return
				case <-tick.C:
					ctx, stop := context.WithTimeout(publishCtx, 3*time.Second)
					err := svc.PublishBuyerEvents(ctx, rdb, redisPrefix)
					stop()
					if err != nil && publishCtx.Err() == nil {
						log.Error("买家通知投递失败，将重试", "err", err)
					}
				}
			}
		}()
		app.OnStop("buyer-events", func(ctx context.Context) error {
			cancel()
			select {
			case <-done:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}
	// 消费者在 mysql 之后注册，停机时先于数据库关闭。
	if err := runtime.StartConsumer(log, db, app, env, "cg_notify", map[string]string{"vc_order": "paid || shipped || remind_ship"}, 1, svc.HandleEvent); err != nil {
		panic(err)
	}
	// 最后注册、最先停止：先停止接收 RPC，再停消费/投递，最后关闭数据库与租约。
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("kitex 退出", "err", err)
		}
	}()
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "notify", app.Probes(), runtime.Queues.Handle)}
	go func() { _ = probes.ListenAndServe() }()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	if err := app.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
		os.Exit(1)
	}
}
