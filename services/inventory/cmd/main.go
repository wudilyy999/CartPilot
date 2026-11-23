// inventory 服务进程：MySQL、Redis、etcd 发号、outbox 投递与 Kitex（docs/platform/11）。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/inventory/internal/service"
)

func main() {
	log := observe.NewLogger(os.Stdout, "inventory", slog.LevelInfo)
	env := config.FromOS()
	addr := env.Required("INVENTORY_ADDR")
	dsn := env.Required("MYSQL_DSN")
	redisAddr := env.Required("REDIS_ADDR")
	etcdEndpoints := env.List("ETCD_ENDPOINTS", nil)
	orderQueryURL := env.Required("ORDER_PAID_QUERY_URL")
	prefix := env.String("REDIS_PREFIX", "vc:")
	passwordFile := env.String("REDIS_PASSWORD_FILE", "")
	probeAddr := env.String("PROBE_ADDR", ":8082")
	if err := env.Err(); err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	effectsKey, err := rpc.LoadOperationsKey(env, "AGENT_MERCHANT_EFFECTS_RPC_KEY")
	if err != nil {
		log.Error("配置错误", "err", err)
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
	db, err := store.OpenConfigured(ctx, env, dsn, store.Pool{MaxOpen: 32, MaxIdle: 8, MaxLifetime: time.Hour})
	if err != nil {
		panic(err)
	}
	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, Password: redisPassword})
	etcd, err := clientv3.New(clientv3.Config{Endpoints: etcdEndpoints, DialTimeout: 5 * time.Second})
	if err != nil {
		panic(err)
	}
	lease, err := idgen.AcquireMachine(ctx, etcd, "inventory@"+addr, 30*time.Second)
	if err != nil {
		panic(err)
	}
	httpClient := &http.Client{Timeout: 3 * time.Second}
	orderState := func(ctx context.Context, tradeNo string) (service.OrderState, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, orderQueryURL+"?trade_no="+url.QueryEscape(tradeNo), nil)
		if err != nil {
			return service.OrderPending, err
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return service.OrderPending, fmt.Errorf("inventory: 查询订单状态: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return service.OrderClosed, nil
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return service.OrderPending, fmt.Errorf("inventory: 查询订单状态 HTTP %d", resp.StatusCode)
		}
		var body struct {
			State string `json:"state"` // paid / closed / pending
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			return service.OrderPending, fmt.Errorf("inventory: 解析订单状态: %w", err)
		}
		switch body.State {
		case "paid":
			return service.OrderPaid, nil
		case "closed":
			return service.OrderClosed, nil
		case "pending":
			return service.OrderPending, nil
		default:
			return service.OrderPending, fmt.Errorf("inventory: 无法识别订单状态 %q", body.State)
		}
	}
	svc, err := service.New(ctx, db, rdb, prefix, idgen.FromLease(lease), log, orderState)
	if err != nil {
		panic(err)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	options := append(rpc.ServerOptions(listener), rpc.RequireAgentEffectsKey(effectsKey,
		"PreviewAgentStock", "ExecuteAgentStock", "GetAgentStockReceipt"))
	kitex := inventoryservice.NewServer(svc, options...)
	app := lifecycle.NewService(log, "inventory")
	app.FailWhen("idgen", lease.Lost, idgen.ErrLeaseLost, lease.Check)
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.AddCheck("redis", func(ctx context.Context) error { return rdb.Ping(ctx).Err() })
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	app.OnStop("idgen", func(ctx context.Context) error { return lease.Release(ctx) })
	app.OnStop("redis", func(context.Context) error { return rdb.Close() })
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	runtime.StartJob(log, app, etcd, "inventory-expired-reservations", 30*time.Second, func(ctx context.Context) error {
		n, err := svc.ScanExpired(ctx, 100)
		if n > 0 {
			log.Info("过期库存预占已核对", "trades", n)
		}
		return err
	})
	// 库存预警与到货事件（stock.low / stock.restocked）与库存变更同事务写入 outbox，由投递器发往 vc_stock。
	if _, err := runtime.StartOutbox(log, db, app, env, "vc_stock"); err != nil {
		panic(err)
	}
	if err := runtime.StartConsumer(log, db, app, env, "cg_inventory_return", map[string]string{"vc_aftersale": "return_received"}, 1, svc.HandleEvent); err != nil {
		panic(err)
	}
	if err := runtime.StartConsumer(log, db, app, env, "cg_inventory", map[string]string{"vc_order": "paid || closed"}, 1, svc.HandleEvent); err != nil {
		panic(err)
	}
	// 商品保存时同事务发布的规格快照（product.skus_changed）：建库存行、标记已删除规格。
	if err := runtime.StartConsumer(log, db, app, env, service.ProductConsumerGroup, map[string]string{"vc_product": "skus_changed"}, 1, svc.HandleEvent); err != nil {
		panic(err)
	}
	// 最后注册、最先停止：先停止接收 RPC，再停消费/投递，最后关闭数据库与租约。
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("kitex 退出", "err", err)
		}
	}()
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "inventory", app.Probes(), runtime.Queues.Handle)}
	go func() { _ = probes.ListenAndServe() }()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	if err := app.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
		os.Exit(1)
	}
}
