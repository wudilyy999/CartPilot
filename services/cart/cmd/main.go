// cart 服务进程：MySQL、Redis 与 Kitex（docs/platform/11）。
package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/cart/cartservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/cart/internal/service"
)

func main() {
	log := observe.NewLogger(os.Stdout, "cart", slog.LevelInfo)
	env := config.FromOS()
	addr := env.Required("CART_ADDR")
	dsn := env.Required("MYSQL_DSN")
	redisAddr := env.Required("REDIS_ADDR")
	password := env.String("REDIS_PASSWORD", "")
	prefix := env.String("KEY_PREFIX", "vc:")
	probeAddr := env.String("PROBE_ADDR", ":8082")
	effectsKey, err := rpc.LoadOperationsKey(env, "AGENT_EFFECTS_RPC_KEY")
	if err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	ctx := context.Background()
	db, err := store.OpenConfigured(ctx, env, dsn, store.Pool{MaxOpen: 32, MaxIdle: 8, MaxLifetime: time.Hour})
	if err != nil {
		panic(err)
	}
	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, Password: password})
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	svc := service.New(db, rdb, prefix, log)
	products := productservice.MustNewClient("product", rpc.ClientOptions(env.String("PRODUCT_SERVICE_ADDR", "127.0.0.1:8890"), time.Second)...)
	stocks := inventoryservice.MustNewClient("inventory", rpc.ClientOptions(env.String("INVENTORY_SERVICE_ADDR", "127.0.0.1:8891"), time.Second)...)
	svc.GetSkus = func(ctx context.Context, req *product.GetSkusReq) (*product.SkuSnapshots, error) {
		return products.GetSkus(ctx, req)
	}
	svc.GetStock = func(ctx context.Context, req *inventory.ListSkusReq) (*inventory.GetStockResp, error) {
		return stocks.GetStock(ctx, req)
	}
	// 按网关经 TTHeader 传来的 RPC 超时取消处理，超时后不再继续占用数据库。
	options := append(rpc.ServerOptions(listener), rpc.RequireAgentEffectsKey(effectsKey,
		"PreviewAgentRemove", "ExecuteAgentRemove", "GetAgentRemoveReceipt", "PreviewAgentCartWrite", "ExecuteAgentCartWrite"))
	kitex := cartservice.NewServer(svc, options...)
	app := lifecycle.NewService(log, "cart")
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.AddCheck("redis", func(ctx context.Context) error { return rdb.Ping(ctx).Err() })
	// 停机按注册逆序：probes → kitex（等在途请求）→ redis → mysql，存储在请求排空后才关闭。
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	app.OnStop("redis", func(context.Context) error { return rdb.Close() })
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("kitex 退出", "err", err)
		}
	}()
	probes := &http.Server{Addr: probeAddr, Handler: app.Probes()}
	go func() { _ = probes.ListenAndServe() }()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	if err := app.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
	}
}
