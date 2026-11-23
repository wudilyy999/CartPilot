// product 服务进程：MySQL、Redis 缓存、etcd 发号、outbox 投递、vc_merchant 消费与 Kitex（docs/platform/11）。
package main

import (
	"context"
	"errors"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productindexservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/product/internal/service"
)

func main() {
	log := observe.NewLogger(os.Stdout, "product", slog.LevelInfo)
	env := config.FromOS()
	statsKey, statsErr := rpc.LoadOperationsKey(env, "SHOP_STATS_RPC_KEY")
	if statsErr != nil {
		panic(statsErr)
	}
	addr := env.Required("PRODUCT_ADDR")
	dsn := env.Required("MYSQL_DSN")
	redisAddr := env.Required("REDIS_ADDR")
	passwordFile := env.String("REDIS_PASSWORD_FILE", "")
	prefix := env.String("REDIS_PREFIX", "vc:")
	probeAddr := env.String("PROBE_ADDR", ":8082")
	orderAddr := env.String("ORDER_SERVICE_ADDR", "127.0.0.1:8892")
	etcdEndpoints := env.List("ETCD_ENDPOINTS", nil)
	var operationsKey string
	if env.String("REVIEW_RPC_KEY_FILE", "") != "" {
		key, err := rpc.LoadOperationsKey(env, "REVIEW_RPC_KEY")
		if err != nil {
			panic(err)
		}
		operationsKey = key
	}
	visitKey, visitErr := rpc.LoadOperationsKey(env, "BUYER_VISIT_RPC_KEY")
	merchantKey, merchantErr := rpc.LoadOperationsKey(env, "MERCHANT_PRODUCT_RPC_KEY")
	itemKey, itemKeyErr := rpc.LoadOperationsKey(env, "BUYER_ITEM_RPC_KEY")
	reviewKey, reviewKeyErr := rpc.LoadOperationsKey(env, "BUYER_REVIEW_RPC_KEY")
	effectsKey, effectsKeyErr := rpc.LoadOperationsKey(env, "AGENT_MERCHANT_EFFECTS_RPC_KEY")
	if err := errors.Join(env.Err(), visitErr, merchantErr, itemKeyErr, reviewKeyErr, effectsKeyErr); err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	if !rpc.DistinctKeys(statsKey, visitKey, merchantKey, itemKey, reviewKey, operationsKey, effectsKey) {
		log.Error("经营统计、访问埋点、商品管理、订单行、评价、运营和助手 RPC 须分别配置密钥")
		os.Exit(1)
	}
	redisPassword := ""
	if passwordFile != "" {
		b, err := os.ReadFile(passwordFile)
		if err != nil {
			panic(err)
		}
		redisPassword = strings.TrimSpace(string(b))
	}
	ctx := context.Background()
	db, err := store.OpenConfigured(ctx, env, dsn, store.Pool{MaxOpen: 64, MaxIdle: 16, MaxLifetime: time.Hour})
	if err != nil {
		panic(err)
	}
	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, Password: redisPassword, ContextTimeoutEnabled: true, MaxRetries: -1, DialTimeout: 100 * time.Millisecond})
	// 商家写入需要发号（商品、规格、价格日志、outbox 事件 ID）。
	etcd, err := clientv3.New(clientv3.Config{Endpoints: etcdEndpoints, DialTimeout: 5 * time.Second})
	if err != nil {
		panic(err)
	}
	lease, err := idgen.AcquireMachine(ctx, etcd, "product@"+addr, 30*time.Second)
	if err != nil {
		panic(err)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	svc := service.New(db, rdb, prefix, idgen.FromLease(lease))
	stocks := inventoryservice.MustNewClient("inventory", rpc.ClientOptions(env.String("INVENTORY_SERVICE_ADDR", "127.0.0.1:8891"), 2*time.Second)...)
	svc.InventoryEffects = func(ctx context.Context, req *inventory.AgentStockReq) (*inventory.AgentStockReceipt, error) {
		return stocks.ExecuteAgentStock(rpc.WithAgentEffectsKey(ctx, effectsKey), req)
	}
	orders := orderservice.MustNewClient("order", rpc.ClientOptions(orderAddr, 3*time.Second)...)
	svc.ReviewOrder = func(ctx context.Context, req *order.OrderItemRef) (*order.OrderSummary, error) {
		return orders.GetOrderByItem(rpc.WithBuyerKey(ctx, itemKey), req)
	}
	var handler product.ProductService = svc
	// 按网关经 TTHeader 传来的 RPC 超时取消处理，超时后不再继续占用数据库；业务错误经响应头回传。
	kitex := productservice.NewServer(handler, append(rpc.ServerOptions(listener),
		rpc.RequireMerchantKey(statsKey, "GetShopTraffic"), rpc.MerchantProductAccess(merchantKey),
		rpc.RequireOperationsKey(operationsKey, "ListPendingReviews", "DecideReview", "ListPendingReviewAppeals", "DecideReviewAppeal"),
		rpc.RequireBuyerKey(visitKey, "RecordProductVisit"),
		rpc.RequireBuyerKey(reviewKey, "SubmitReview", "GetReviewSubmissionState"),
		rpc.RequireAgentEffectsKey(effectsKey, "PreviewAgentPrice", "ExecuteAgentPrice", "GetAgentPriceReceipt", "ExecuteAgentStockFenced"))...)
	// 商家商品管理与运营审核注册为同一 Kitex 进程上的第二个服务。
	if err := productmanageservice.RegisterService(kitex, svc); err != nil {
		panic(err)
	}
	if err := productindexservice.RegisterService(kitex, svc); err != nil {
		panic(err)
	}
	app := lifecycle.NewService(log, "product")
	app.FailWhen("idgen", lease.Lost, idgen.ErrLeaseLost, lease.Check)
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.AddCheck("redis", func(ctx context.Context) error { return rdb.Ping(ctx).Err() })
	// 停机按注册逆序：probes → kitex（等在途请求）→ outbox 投递 → 租约 → redis → mysql，存储在请求排空后才关闭。
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	app.OnStop("redis", func(context.Context) error { return rdb.Close() })
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	app.OnStop("idgen", func(ctx context.Context) error { return lease.Release(ctx) })
	runtime.StartJob(log, app, etcd, "product.agent-stock-fences", 2*time.Second, svc.ReconcileStockFences)
	runtime.StartJob(log, app, etcd, "product.presence", 30*time.Second, svc.RefreshPresence)
	runtime.StartJob(log, app, etcd, "product.search-retention", 10*time.Second, func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return svc.TrimSearchChanges(ctx)
	})
	if _, err := runtime.StartOutbox(log, db, app, env, "vc_product", "vc_review"); err != nil {
		panic(err)
	}
	// 店铺开立与状态变更同步到本库（docs/platform/10 §1 vc_merchant）。
	if err := runtime.StartConsumer(log, db, app, env, "cg_product", map[string]string{"vc_merchant": "approved || frozen || unfrozen"}, 1, svc.HandleEvent); err != nil {
		panic(err)
	}
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("kitex 退出", "err", err)
		}
	}()
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "product", app.Probes(), opsapi.Dispatch("category-", svc.CategoryOps, runtime.Queues.Handle))}
	go func() { _ = probes.ListenAndServe() }()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	if err := app.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
		os.Exit(1)
	}
}
