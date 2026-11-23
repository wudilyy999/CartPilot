// user 服务进程：MySQL、Redis、etcd、Kitex 与本地消息投递器（docs/platform/11）。
package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/redis/go-redis/v9"
	clientv3 "go.etcd.io/etcd/client/v3"

	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/api/gen/user/userlookupservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/user/userservice"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/user/internal/service"
)

func decodeKey(raw []byte, size int) ([]byte, error) {
	if len(raw) == size {
		return raw, nil
	}
	if len(raw) != size*2 {
		return nil, fmt.Errorf("user: 密钥需为 %d 字节或 %d 个十六进制字符", size, size*2)
	}
	b := make([]byte, size)
	if _, err := hex.Decode(b, raw); err != nil {
		return nil, err
	}
	return b, nil
}

func readPassword(path string) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func main() {
	env := config.FromOS()
	addr := env.Required("USER_ADDR")
	mysqlDSN := env.Required("MYSQL_DSN")
	redisAddr := env.Required("REDIS_ADDR")
	redisPwdFile := env.String("REDIS_PASSWORD_FILE", "")
	etcdEndpoints := env.List("ETCD_ENDPOINTS", nil)
	prefix := env.String("REDIS_PREFIX", "vc:")
	privatePEM := env.Secret("JWT_PRIVATE")
	kid := env.Required("JWT_KID")
	dataKey := env.Secret("PII_KEY")
	macKey := env.Secret("PII_MAC_KEY")
	accessTTL := env.Duration("ACCESS_TTL", 15*time.Minute)
	refreshTTL := env.Duration("REFRESH_TTL", 30*24*time.Hour)
	if err := env.Err(); err != nil {
		panic(err)
	}
	key, err := decodeKey(dataKey, 32)
	if err != nil {
		panic(err)
	}
	mac, err := decodeKey(macKey, 32)
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	log := observe.NewLogger(os.Stdout, "user", slog.LevelInfo)
	db, err := store.OpenConfigured(ctx, env, mysqlDSN, store.Pool{MaxOpen: 32, MaxIdle: 8, MaxLifetime: time.Hour})
	if err != nil {
		panic(err)
	}
	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, Password: readPassword(redisPwdFile)})
	etcd, err := clientv3.New(clientv3.Config{Endpoints: etcdEndpoints, DialTimeout: 5 * time.Second})
	if err != nil {
		panic(err)
	}
	lease, err := idgen.AcquireMachine(ctx, etcd, "user@"+addr, 30*time.Second)
	if err != nil {
		panic(err)
	}
	signer, err := auth.ParsePrivateKey(privatePEM, kid)
	if err != nil {
		panic(err)
	}
	box, err := pii.New(map[uint16][]byte{1: key}, 1, mac)
	if err != nil {
		panic(err)
	}
	svc := service.New(db, rdb, prefix, idgen.FromLease(lease), signer, box, service.Config{
		AccessTTL: accessTTL, RefreshTTL: refreshTTL, SMSCodeTTL: 5 * time.Minute, LockTTL: 15 * time.Minute,
		DevCode: env.Bool("DEV_CODE", false), MaxSessions: 10, MaxAddresses: 20,
	})
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	// 按网关经 TTHeader 传来的 RPC 超时取消处理，超时后不再继续占用数据库。
	options := rpc.ServerOptions(listener)
	orderLookupEnabled := env.String("ORDER_LOOKUP_RPC_KEY_FILE", "") != ""
	if orderLookupEnabled {
		key, err := rpc.LoadOperationsKey(env, "ORDER_LOOKUP_RPC_KEY")
		if err != nil {
			panic(err)
		}
		options = append(options, rpc.RequireOperationsKey(key, "LookupBuyerByPhone"))
	}
	kitex := userservice.NewServer(svc, options...)
	if orderLookupEnabled {
		if err := userlookupservice.RegisterService(kitex, svc); err != nil {
			panic(err)
		}
	}
	app := lifecycle.NewService(log, "user")
	app.FailWhen("idgen", lease.Lost, idgen.ErrLeaseLost, lease.Check)
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.AddCheck("redis", func(ctx context.Context) error { return rdb.Ping(ctx).Err() })
	// 停机按注册逆序：probes → kitex（等在途请求）→ redis → mysql → idgen（Revoke 租约）→ etcd。
	// 租约释放要调用 etcd Revoke，所以 etcd 最先注册、最后关闭。
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	app.OnStop("idgen", func(ctx context.Context) error { return lease.Release(ctx) })
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	app.OnStop("redis", func(context.Context) error { return rdb.Close() })
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("kitex 退出", "err", err)
		}
	}()
	probes := &http.Server{Addr: env.String("PROBE_ADDR", "0.0.0.0:8082"), Handler: app.Probes()}
	go func() { _ = probes.ListenAndServe() }()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	if err := app.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
		os.Exit(1)
	}
	var _ user.UserService = svc
}
