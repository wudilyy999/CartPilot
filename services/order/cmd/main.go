// order 服务进程：分片 MySQL、发号、库存客户端与 Kitex（docs/platform/11）。
package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"golang.org/x/sync/singleflight"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"

	"time"

	"github.com/cloudwego/kitex/client/callopt"
	"github.com/redis/go-redis/v9"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	inventory "github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics/logisticsservice"
	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/marketingservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderopsservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment/paymentservice"
	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/api/gen/user/userservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/sharding"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/order/internal/service"
)

func main() {
	log := observe.NewLogger(os.Stdout, "order", slog.LevelInfo)
	env := config.FromOS()
	statsKey, statsErr := rpc.LoadOperationsKey(env, "SHOP_STATS_RPC_KEY")
	if statsErr != nil {
		panic(statsErr)
	}
	addr := env.Required("ORDER_ADDR")
	dsn := env.Required("MYSQL_DSN")
	etcdEndpoints := env.List("ETCD_ENDPOINTS", nil)
	inventoryAddr := env.String("INVENTORY_SERVICE_ADDR", "127.0.0.1:8891")
	productAddr := env.String("PRODUCT_SERVICE_ADDR", "127.0.0.1:8890")
	marketingAddr := env.String("MARKETING_SERVICE_ADDR", "127.0.0.1:8893")
	paymentAddr := env.String("PAYMENT_SERVICE_ADDR", "127.0.0.1:8894")
	userAddr := env.String("USER_SERVICE_ADDR", "127.0.0.1:8888")
	merchantAddr := env.String("MERCHANT_SERVICE_ADDR", "127.0.0.1:8889")
	aftersaleAddr := env.String("AFTERSALE_SERVICE_ADDR", "127.0.0.1:8899")
	logisticsAddr := env.String("LOGISTICS_SERVICE_ADDR", "127.0.0.1:8898")
	redisAddr := env.Required("REDIS_ADDR")
	redisPwdFile := env.String("REDIS_PASSWORD_FILE", "")
	prefix := env.String("REDIS_PREFIX", "vc:")
	dataKey := env.Secret("PII_KEY")
	macKey := env.Secret("PII_MAC_KEY")
	probeAddr := env.String("PROBE_ADDR", ":8082")
	limitPrepareQueue := env.Bool("ORDER_LIMIT_PREPARE_QUEUE", false)
	operationsKey, err := rpc.LoadOperationsKey(env, "ORDER_LOOKUP_RPC_KEY")
	if err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	replayKey, err := rpc.LoadOperationsKey(env, "ORDER_REVIEW_REPLAY_RPC_KEY")
	if err != nil {
		log.Error("评价重放凭据配置错误", "err", err)
		os.Exit(1)
	}
	itemKey, err := rpc.LoadOperationsKey(env, "BUYER_ITEM_RPC_KEY")
	if err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	effectsKey, err := rpc.LoadOperationsKey(env, "AGENT_EFFECTS_RPC_KEY")
	if err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	if !rpc.DistinctKeys(statsKey, itemKey, operationsKey, replayKey, effectsKey) {
		log.Error("经营统计、买家订单行、运营订单核对、评价重放和助手交易 RPC 需要不同密钥")
		os.Exit(1)
	}
	box, err := piiBox(dataKey, macKey)
	if err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	ctx := context.Background()
	db, err := store.OpenConfigured(ctx, env, dsn, store.Pool{MaxOpen: 64, MaxIdle: 16, MaxLifetime: time.Hour})
	if err != nil {
		panic(err)
	}
	readDB, err := store.ReserveReadPool(ctx, dsn, db)
	if err != nil {
		panic(err)
	}
	readRouter, err := sharding.New([]*sql.DB{readDB}, 64)
	if err != nil {
		panic(err)
	}
	// 单库 64 表；生产可把 32-63 迁到第二库并传入两个 *sql.DB。
	router, err := sharding.New([]*sql.DB{db}, 64)
	if err != nil {
		panic(err)
	}
	etcd, err := clientv3.New(clientv3.Config{Endpoints: etcdEndpoints, DialTimeout: 5 * time.Second})
	if err != nil {
		panic(err)
	}
	lease, err := idgen.AcquireMachine(ctx, etcd, "order@"+addr, 30*time.Second)
	if err != nil {
		panic(err)
	}
	stockClient := inventoryservice.MustNewClient("inventory", rpc.ClientOptions(inventoryAddr, 3*time.Second)...)
	stock := inventoryAdapter{reserve: stockClient.Reserve, release: stockClient.Release}
	paymentClient := paymentservice.MustNewClient("payment", rpc.ClientOptions(paymentAddr, 3*time.Second)...)
	svc := service.New(router, idgen.FromLease(lease), stock, func(ctx context.Context, req *payment.ByNoReq) (*payment.TradeCloseResult_, error) {
		return paymentClient.FenceTradeClose(ctx, req)
	})
	svc.LimitPrepareQueue = limitPrepareQueue
	svc.ReadRouter = readRouter
	shipmentAftersales := aftersaleservice.MustNewClient("aftersale", rpc.ClientOptions(aftersaleAddr, 3*time.Second)...)
	shipmentLogistics := logisticsservice.MustNewClient("logistics", rpc.ClientOptions(logisticsAddr, 3*time.Second)...)
	svc.LatestShipmentAftersales = func(ctx context.Context, req *aftersale.LatestByItemsReq) (*aftersale.AftersaleList, error) {
		return shipmentAftersales.LatestByItems(ctx, req)
	}
	svc.CreateLogisticsShipment = func(ctx context.Context, req *logistics.CreateShipmentReq) (*logistics.Shipment, error) {
		return shipmentLogistics.CreateShipment(ctx, req)
	}
	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, Password: readPassword(redisPwdFile)})
	productClient := productservice.MustNewClient("product", rpc.ClientOptions(productAddr, 3*time.Second)...)
	marketingClient := marketingservice.MustNewClient("marketing", rpc.ClientOptions(marketingAddr, 3*time.Second)...)
	userClient := userservice.MustNewClient("user", rpc.ClientOptions(userAddr, 3*time.Second)...)
	merchantClient := merchantservice.MustNewClient("merchant", rpc.ClientOptions(merchantAddr, 3*time.Second)...)
	svc.ReceiverStaffAccess = func(ctx context.Context, req *merchant.StaffShopReq) (*merchant.StaffAccess, error) {
		return merchantClient.GetStaffAccess(ctx, req)
	}
	svc.Checkout = &service.Checkout{
		Redis: rdb, Prefix: prefix, PII: box,
		Products:  productsAdapter{productClient},
		Coupons:   couponsAdapter{marketingClient},
		Addresses: addressesAdapter{userClient},
		Freight:   &freightAdapter{c: merchantClient},
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	options := append(rpc.ServerOptions(listener),
		rpc.RequireOperationsKey(operationsKey, "GetOpsOrder", "ListOpsOrders", "GetOpsOrderDashboard", "ListReviewProjectionFailures"),
		rpc.OrderReviewReplayAccess(replayKey),
		rpc.RequireMerchantKey(statsKey, "GetShopPaidDays", "GetShopProductRanking"),
		rpc.RequireBuyerKey(itemKey, "GetOrderByItem"),
		rpc.RequireAgentEffectsKey(effectsKey, "ExecuteAgentCheckout", "GetAgentCheckoutReceipt"))
	kitex := orderservice.NewServer(svc, options...)
	if err := orderopsservice.RegisterService(kitex, svc); err != nil {
		panic(err)
	}
	app := lifecycle.NewService(log, "order")
	app.FailWhen("idgen", lease.Lost, idgen.ErrLeaseLost, lease.Check)
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.AddCheck("mysql-read", func(ctx context.Context) error { return readDB.PingContext(ctx) })
	app.AddCheck("redis", func(ctx context.Context) error { return rdb.Ping(ctx).Err() })
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	app.OnStop("idgen", func(ctx context.Context) error { return lease.Release(ctx) })
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	app.OnStop("mysql-read", func(context.Context) error { return readDB.Close() })
	app.OnStop("redis", func(context.Context) error { return rdb.Close() })
	if _, err := runtime.StartOutbox(log, db, app, env, "vc_order", "vc_order_delay", "vc_flash"); err != nil {
		panic(err)
	}
	if err := runtime.StartConsumer(log, db, app, env, "cg_order", map[string]string{"vc_payment": "succeeded", "vc_order_delay": "close_timeout", "vc_aftersale": "opened || refunded || closed", "vc_order": "shipped", "vc_review": "submitted", "vc_logistics": "delivered"}, env.Int("MQ_POLLERS", 56), svc.HandleEvent); err != nil {
		panic(err)
	}
	// 秒杀普通消息独立拉取，4 条逐条处理（每条 5 秒），60 秒不可见时间覆盖确认与死信写入。
	if err := runtime.StartConsumerWithBatch(log, db, app, env, "cg_order_flash", map[string]string{"vc_flash": "reserved"}, env.Int("FLASH_MQ_POLLERS", 8), 4, 60*time.Second, svc.HandleEvent); err != nil {
		panic(err)
	}
	// 关单兜底：延迟消息丢失时每分钟补关超时交易，多实例只由选出的一个执行。
	runtime.StartJob(log, app, etcd, "order-close-overdue", time.Minute, func(ctx context.Context) error {
		n, err := svc.CloseOverdue(ctx, 200)
		if n > 0 {
			log.Info("兜底关单", "closed", n)
		}
		return err
	})
	runtime.StartJob(log, app, etcd, "order-auto-confirm", time.Hour, func(ctx context.Context) error {
		n, err := svc.ConfirmDueReceipts(ctx, 200)
		if n > 0 {
			log.Info("自动确认收货", "completed", n)
		}
		return err
	})
	// 最后注册、最先停止：先停止接收 RPC，再停消费/投递，最后关闭数据库与租约。
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("kitex 退出", "err", err)
		}
	}()
	mux := http.NewServeMux()
	mux.Handle("/", app.Probes())
	mux.HandleFunc("/internal/orders/state", func(w http.ResponseWriter, r *http.Request) {
		state, err := svc.QueryTradeState(r.Context(), r.URL.Query().Get("trade_no"))
		if errs.Is(err, errs.NotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"state": state})
	})
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "order", mux, runtime.Queues.Handle)}
	go func() { _ = probes.ListenAndServe() }()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	if err := app.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
		os.Exit(1)
	}
}

// inventoryAdapter 把 Kitex 客户端的可变参数方法适配成服务依赖的窄接口。
type inventoryAdapter struct {
	reserve func(context.Context, *inventory.ReserveReq, ...callopt.Option) (*inventory.ReserveResult_, error)
	release func(context.Context, *inventory.ReserveReq, ...callopt.Option) (*inventory.ChangeResult_, error)
}

func (a inventoryAdapter) Reserve(ctx context.Context, req *inventory.ReserveReq) (*inventory.ReserveResult_, error) {
	return a.reserve(ctx, req)
}
func (a inventoryAdapter) Release(ctx context.Context, req *inventory.ReserveReq) (*inventory.ChangeResult_, error) {
	return a.release(ctx, req)
}

type productsAdapter struct{ c productservice.Client }

type freightAdapter struct {
	c     merchantservice.Client
	reads singleflight.Group
}

func (a *freightAdapter) GetShippingTemplate(ctx context.Context, req *merchant.ByIdReq) (*merchant.ShippingTemplate, error) {
	// 同时读取同一运费模板时共用一次商家查询；价格计算本身仍按订单独立进行。
	id := req.GetId()
	parent := observe.TraceParent(ctx)
	ready := a.reads.DoChan(strconv.FormatInt(id, 10), func() (any, error) {
		read, cancel := context.WithTimeout(observe.RemoteParent(context.Background(), parent), 3*time.Second)
		defer cancel()
		return a.c.GetShippingTemplate(read, &merchant.ByIdReq{Id: id})
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ready:
		if r.Err != nil {
			return nil, r.Err
		}
		return r.Val.(*merchant.ShippingTemplate), nil
	}
}

func (a productsAdapter) GetSkus(ctx context.Context, req *product.GetSkusReq) (*product.SkuSnapshots, error) {
	return a.c.GetSkus(ctx, req)
}

type couponsAdapter struct{ c marketingservice.Client }

func (a couponsAdapter) Quote(ctx context.Context, req *marketing.QuoteReq) (*marketing.QuoteResp, error) {
	return a.c.Quote(ctx, req)
}
func (a couponsAdapter) Lock(ctx context.Context, req *marketing.LockReq) (*marketing.LockResp, error) {
	return a.c.Lock(ctx, req)
}
func (a couponsAdapter) Unlock(ctx context.Context, req *marketing.ByTradeReq) (*marketing.Empty, error) {
	return a.c.Unlock(ctx, req)
}

type addressesAdapter struct{ c userservice.Client }

func (a addressesAdapter) ListAddresses(ctx context.Context, req *user.UserRef) (*user.ListAddressesResp, error) {
	return a.c.ListAddresses(ctx, req)
}
func (a addressesAdapter) GetAddressSnapshot(ctx context.Context, req *user.AddressRef) (*user.AddressSnapshot, error) {
	return a.c.GetAddressSnapshot(ctx, req)
}

// piiBox 收货地址加密，密钥与 user 服务同一套（32 字节原文或 64 位十六进制）。
func piiBox(dataKey, macKey []byte) (*pii.Box, error) {
	key, err := decodeKey(dataKey)
	if err != nil {
		return nil, fmt.Errorf("PII_KEY: %w", err)
	}
	mac, err := decodeKey(macKey)
	if err != nil {
		return nil, fmt.Errorf("PII_MAC_KEY: %w", err)
	}
	return pii.New(map[uint16][]byte{1: key}, 1, mac)
}

func decodeKey(raw []byte) ([]byte, error) {
	if len(raw) == 32 {
		return raw, nil
	}
	if len(raw) != 64 {
		return nil, fmt.Errorf("需为 32 字节或 64 个十六进制字符")
	}
	b := make([]byte, 32)
	_, err := hex.Decode(b, raw)
	return b, err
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
