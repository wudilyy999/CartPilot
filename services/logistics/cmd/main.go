// logistics 服务进程：MySQL、发号与 Kitex（docs/platform/11）。
package main

import (
	"context"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"github.com/Zesadv7/voyacart-agent/services/logistics/mockcarrier"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/Zesadv7/voyacart-agent/api/gen/logistics/logisticsservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/logistics/internal/service"
)

func main() {
	log := observe.NewLogger(os.Stdout, "logistics", slog.LevelInfo)
	env := config.FromOS()
	addr := env.Required("LOGISTICS_ADDR")
	dsn := env.Required("MYSQL_DSN")
	etcdEndpoints := env.List("ETCD_ENDPOINTS", nil)
	probeAddr := env.String("PROBE_ADDR", ":8082")
	if err := env.Err(); err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	carrierKey, err := mockcarrier.PublicKey(env)
	if err != nil {
		panic(err)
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
	lease, err := idgen.AcquireMachine(ctx, etcd, "logistics@"+addr, 30*time.Second)
	if err != nil {
		panic(err)
	}
	svc := service.New(db, idgen.FromLease(lease), carrierKey)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	kitex := logisticsservice.NewServer(svc, rpc.ServerOptions(listener)...)
	app := lifecycle.NewService(log, "logistics")
	app.FailWhen("idgen", lease.Lost, idgen.ErrLeaseLost, lease.Check)
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	app.OnStop("idgen", func(ctx context.Context) error { return lease.Release(ctx) })
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	if _, err := runtime.StartOutbox(log, db, app, env, "vc_logistics"); err != nil {
		panic(err)
	}
	// 最后注册、最先停止：先停止接收 RPC，再停消费/投递，最后关闭数据库与租约。
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("kitex 退出", "err", err)
		}
	}()
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "logistics", app.Probes(), runtime.Queues.Handle)}
	go func() { _ = probes.ListenAndServe() }()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	if err := app.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
		os.Exit(1)
	}
}
