// marketing 服务进程：MySQL、发号与 Kitex（docs/platform/11）。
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

	inventory "github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/marketingservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/shopcouponservice"
	order "github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/api/gen/user/userservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/marketing/internal/service"
)

func main() {
	log := observe.NewLogger(os.Stdout, "marketing", slog.LevelInfo)
	env := config.FromOS()
	addr := env.Required("MARKETING_ADDR")
	dsn := env.Required("MYSQL_DSN")
	etcdEndpoints := env.List("ETCD_ENDPOINTS", nil)
	probeAddr := env.String("PROBE_ADDR", ":8082")
	orderQueryURL := env.Required("ORDER_PAID_QUERY_URL")
	redisAddr := env.Required("REDIS_ADDR")
	redisPwdFile := env.String("REDIS_PASSWORD_FILE", "")
	prefix := env.String("REDIS_PREFIX", "vc:")
	inventoryAddr := env.String("INVENTORY_SERVICE_ADDR", "127.0.0.1:8891")
	userAddr := env.String("USER_SERVICE_ADDR", "127.0.0.1:8888")
	orderAddr := env.String("ORDER_SERVICE_ADDR", "127.0.0.1:8892")
	if err := env.Err(); err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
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
	etcd, err := clientv3.New(clientv3.Config{Endpoints: etcdEndpoints, DialTimeout: 5 * time.Second})
	if err != nil {
		panic(err)
	}
	lease, err := idgen.AcquireMachine(ctx, etcd, "marketing@"+addr, 30*time.Second)
	if err != nil {
		panic(err)
	}
	ids := idgen.FromLease(lease)
	svc := service.New(db, ids, log)
	products := productservice.MustNewClient("product", rpc.ClientOptions(env.String("PRODUCT_SERVICE_ADDR", "127.0.0.1:8890"), 3*time.Second)...)
	svc.GetSkus = func(ctx context.Context, req *product.GetSkusReq) (*product.SkuSnapshots, error) {
		return products.GetSkus(ctx, req)
	}
	svc.GetProduct = func(ctx context.Context, req *product.GetReq) (*product.ProductDetail, error) {
		return products.GetProduct(ctx, req)
	}
	svc.Orders = orderStates{url: orderQueryURL, client: &http.Client{Timeout: 3 * time.Second}}
	// 秒杀：Redis 名额与预约流、库存服务的活动池、order 服务核实排队过久的预约、user 服务的账号信息（风控）。
	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, Password: readPassword(redisPwdFile)})
	stockClient := inventoryservice.MustNewClient("inventory", rpc.ClientOptions(inventoryAddr, 3*time.Second)...)
	userClient := userservice.MustNewClient("user", rpc.ClientOptions(userAddr, 3*time.Second)...)
	orderClient := orderservice.MustNewClient("order", rpc.ClientOptions(orderAddr, 3*time.Second)...)
	svc.ReadTrade = func(ctx context.Context, req *order.GetTradeReq) (*order.TradeView, error) {
		return orderClient.GetTrade(ctx, req)
	}
	risk := service.NewFlashRisk(rdb, prefix, profiles{userClient})
	svc.Flash = service.NewFlash(db, ids, rdb, flashPool{stockClient}, flashOrders{orderClient}, risk, prefix, log)
	host, err := os.Hostname()
	if err != nil {
		panic(err)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	flashOpsKey, err := rpc.LoadOperationsKey(env, "FLASH_OPERATIONS_RPC_KEY")
	if err != nil {
		panic(err)
	}
	options := append(rpc.ServerOptions(listener), rpc.FlashOperationsAccess(flashOpsKey), rpc.RequireAgentEffectsKey(effectsKey,
		"PreviewAgentClaim", "ExecuteAgentClaim", "GetAgentClaimReceipt"))
	shopCouponEnabled := env.String("SHOP_MARKETING_RPC_KEY_FILE", "") != ""
	if shopCouponEnabled {
		key, err := rpc.LoadOperationsKey(env, "SHOP_MARKETING_RPC_KEY")
		if err != nil {
			panic(err)
		}
		if strings.EqualFold(key, flashOpsKey) || strings.EqualFold(flashOpsKey, effectsKey) {
			panic("秒杀运营与商家、助手密钥须独立")
		}
		options = append(options, rpc.RequireOperationsKey(key, "ListShopTemplates", "CreateShopTemplate", "StopShopTemplate", "GetShopTemplateStats", "ListShopFlashSessions", "ListShopFlashRegistrations", "SubmitShopFlash"))
	}
	kitex := marketingservice.NewServer(svc, options...)
	if shopCouponEnabled {
		if err := shopcouponservice.RegisterService(kitex, svc); err != nil {
			panic(err)
		}
	}
	app := lifecycle.NewService(log, "marketing")
	app.FailWhen("idgen", lease.Lost, idgen.ErrLeaseLost, lease.Check)
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.AddCheck("redis", func(ctx context.Context) error { return rdb.Ping(ctx).Err() })
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	app.OnStop("idgen", func(ctx context.Context) error { return lease.Release(ctx) })
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	app.OnStop("redis", func(context.Context) error { return rdb.Close() })
	if _, err := runtime.StartOutbox(log, db, app, env, "vc_coupon", "vc_flash"); err != nil {
		panic(err)
	}
	// 支付成功核销、关单退回锁定的券；秒杀预约的建单结果与订单终态推进预约状态并回补名额。
	if err := runtime.StartConsumer(log, db, app, env, "cg_marketing", map[string]string{"vc_order": "paid || closed", "vc_aftersale": "refund_total"}, env.Int("MQ_POLLERS", 16), svc.HandleEvent); err != nil {
		panic(err)
	}
	// 秒杀建单结果独立拉取，与支付/关单事件共用原业务幂等键。
	if err := runtime.StartConsumerWithBatch(log, db, app, env, "cg_marketing_flash", map[string]string{"vc_flash": "created || failed"}, env.Int("FLASH_MQ_POLLERS", 8), 4, 60*time.Second, svc.HandleEvent); err != nil {
		panic(err)
	}
	// 秒杀定时任务：预热、预约流转运、回补、对账、结束归还，多实例只由选出的一个执行。
	// 每秒一轮，每轮对每个活动连续转运到读空（单活动单轮上限 8 秒）。
	runtime.StartJob(log, app, etcd, "marketing-flash-jobs", time.Second, func(ctx context.Context) error {
		return svc.RunFlashJobs(ctx, "marketing@"+host)
	})
	// 库存重试有独立选主和并发上限，慢库存调用不阻塞预热与预约转运。
	runtime.StartJob(log, app, etcd, "marketing-flash-stock-transfers", time.Second, svc.Flash.ResumeTransfers)
	// 兜底：锁券超时仍未收到终态事件时，按订单服务确认的状态核销或退回。
	reclaimCtx, stopReclaim := context.WithCancel(context.Background())
	reclaimDone := make(chan struct{})
	go func() {
		defer close(reclaimDone)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-reclaimCtx.Done():
				return
			case <-ticker.C:
				if _, err := svc.ReclaimExpiredLocks(reclaimCtx); err != nil && reclaimCtx.Err() == nil {
					log.Warn("回收过期锁券失败", "err", err)
				}
			}
		}
	}()
	app.OnStop("reclaim", func(ctx context.Context) error {
		stopReclaim()
		select {
		case <-reclaimDone:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	// 最后注册、最先停止：先停止接收 RPC，再停消费/投递，最后关闭数据库与租约。
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("kitex 退出", "err", err)
		}
	}()
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "marketing", app.Probes(), opsapi.Dispatch("risk-", risk.Ops, runtime.Queues.Handle))}
	go func() { _ = probes.ListenAndServe() }()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	if err := app.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
		os.Exit(1)
	}
}

// orderStates 通过订单服务内部接口确认交易状态；交易不存在说明下单事务未提交，锁券应退回。
type orderStates struct {
	url    string
	client *http.Client
}

func (o orderStates) TradeState(ctx context.Context, tradeNo string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.url+"?trade_no="+url.QueryEscape(tradeNo), nil)
	if err != nil {
		return "", err
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("marketing: 查询订单状态: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "closed", nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("marketing: 查询订单状态 HTTP %d", resp.StatusCode)
	}
	var body struct {
		State string `json:"state"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("marketing: 解析订单状态: %w", err)
	}
	if body.State == "pending" {
		return "pending_payment", nil
	}
	return body.State, nil
}

// flashPool 把库存服务的秒杀活动池接口适配成营销的 FlashInventory。
type flashPool struct{ c inventoryservice.Client }

func (p flashPool) Allocate(ctx context.Context, a service.FlashAllocation) error {
	_, err := p.c.AllocateFlash(ctx, &inventory.FlashAllocateReq{ActSkuId: a.ActivitySKUID, SkuId: a.SKUID, ShopId: a.ShopID, Total: a.Total})
	return err
}

func (p flashPool) Close(ctx context.Context, id int64) (service.FlashClosure, error) {
	resp, err := p.c.CloseFlash(ctx, &inventory.FlashCloseReq{ActSkuId: id})
	if err != nil {
		return service.FlashClosure{}, err
	}
	return service.FlashClosure{Sold: resp.GetSold(), Returned: resp.GetReturned()}, nil
}

type flashOrders struct{ c orderservice.Client }

func (o flashOrders) FlashOutcome(ctx context.Context, rid string, buyer int64) (service.FlashOutcome, error) {
	resp, err := o.c.GetFlashOutcome(ctx, &order.FlashOutcomeReq{ReservationId: rid, BuyerId: buyer})
	if err != nil {
		return service.FlashOutcome{}, err
	}
	return service.FlashOutcome{Status: resp.GetStatus(), TradeNo: resp.GetTradeNo(), Reason: resp.GetReason()}, nil
}

type profiles struct{ c userservice.Client }

func (p profiles) GetProfile(ctx context.Context, req *user.UserRef) (*user.Profile, error) {
	return p.c.GetProfile(ctx, req)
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
