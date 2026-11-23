// merchant 服务进程：MySQL、发号与 Kitex（docs/platform/11）。
package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/merchant/internal/service"
)

// decodeKey 接受原始字节或十六进制编码的密钥。
func decodeKey(raw []byte, size int) ([]byte, error) {
	if len(raw) == size {
		return raw, nil
	}
	if len(raw) != size*2 {
		return nil, fmt.Errorf("merchant: 密钥需为 %d 字节或 %d 个十六进制字符", size, size*2)
	}
	b := make([]byte, size)
	if _, err := hex.Decode(b, raw); err != nil {
		return nil, err
	}
	return b, nil
}

func main() {
	log := observe.NewLogger(os.Stdout, "merchant", slog.LevelInfo)
	env := config.FromOS()
	addr := env.String("MERCHANT_ADDR", ":8889")
	dsn := env.Required("MYSQL_DSN")
	etcdEndpoints := env.List("ETCD_ENDPOINTS", nil)
	probeAddr := env.String("PROBE_ADDR", ":8082")
	// 员工手机号加密与内容指纹，与 user 服务同一套 PII 密钥配置方式。
	dataKey := env.Secret("PII_KEY")
	macKey := env.Secret("PII_MAC_KEY")
	if err := env.Err(); err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	key, err := decodeKey(dataKey, 32)
	if err != nil {
		panic(err)
	}
	mac, err := decodeKey(macKey, 32)
	if err != nil {
		panic(err)
	}
	box, err := pii.New(map[uint16][]byte{1: key}, 1, mac)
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
	lease, err := idgen.AcquireMachine(ctx, etcd, "merchant@"+addr, 30*time.Second)
	if err != nil {
		panic(err)
	}
	svc := service.New(db, idgen.FromLease(lease), box)
	if err := svc.CheckLegacyData(ctx); err != nil {
		log.Error("存在已通过但未建店的入驻申请，拒绝启动", "err", err)
		os.Exit(1)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	kitex := merchantservice.NewServer(svc, rpc.ServerOptions(listener)...)
	app := lifecycle.NewService(log, "merchant")
	app.FailWhen("idgen", lease.Lost, idgen.ErrLeaseLost, lease.Check)
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	app.OnStop("idgen", func(ctx context.Context) error { return lease.Release(ctx) })
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	if _, err := runtime.StartOutbox(log, db, app, env, "vc_merchant"); err != nil {
		panic(err)
	}
	// 最后注册、最先停止：先停止接收 RPC，再停消费/投递，最后关闭数据库与租约。
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("kitex 退出", "err", err)
		}
	}()
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "merchant", app.Probes(), runtime.Queues.Handle)}
	go func() { _ = probes.ListenAndServe() }()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	if err := app.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
		os.Exit(1)
	}
}
