// aftersale 服务进程：MySQL、发号、结算与支付客户端、本地消息投递、超时扫描与 Kitex（docs/platform/11）。
package main

import (
	"context"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	aftersale "github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	payment "github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment/paymentservice"
	settlement "github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement/settlementservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/aftersale/internal/service"
	"github.com/Zesadv7/voyacart-agent/services/logistics/mockcarrier"
)

// moneyRefunder 执行退款 Saga 的资金步骤：结算服务复式记账，支付服务原路退款；均以售后单号幂等。
type moneyRefunder struct {
	settlement settlementservice.Client
	payment    paymentservice.Client
	key        string
}

func refundReq(a *aftersale.Aftersale) *settlement.AftersaleRefundReq {
	return &settlement.AftersaleRefundReq{AsNo: a.GetAsNo(), OrderNo: a.GetOrderNo(), ShopId: a.GetShopId(), AmountCents: a.GetAmountCents()}
}

// FreezeMerchant 锁定退款资金：由结算服务按订单是否已完成入账选择来源（平台收款清算 / 商家待结算）。
func (r moneyRefunder) FreezeMerchant(ctx context.Context, a *aftersale.Aftersale) error {
	_, err := r.settlement.FreezeAftersaleRefund(rpc.WithOperationsKey(ctx, r.key), refundReq(a))
	return err
}

// RefundBuyer 由支付服务原路退款；退款单号由售后单号确定性派生，重放得到同一笔退款。
func (r moneyRefunder) RefundBuyer(ctx context.Context, a *aftersale.Aftersale) error {
	_, err := r.payment.Refund(rpc.WithOperationsKey(ctx, r.key), &payment.RefundReq{TradeNo: a.GetTradeNo(), RefundNo: "RF" + a.GetAsNo(), AmountCents: a.GetAmountCents(), AftersaleNo: a.GetAsNo()})
	return err
}

// PostRefund 退款成功后出账：按冻结时确定的来源 → 退款清算 → 通道清算（08 §6.1）。
func (r moneyRefunder) PostRefund(ctx context.Context, a *aftersale.Aftersale) error {
	_, err := r.settlement.PostAftersaleRefund(rpc.WithOperationsKey(ctx, r.key), refundReq(a))
	return err
}

func main() {
	log := observe.NewLogger(os.Stdout, "aftersale", slog.LevelInfo)
	env := config.FromOS()
	statsKey, statsErr := rpc.LoadOperationsKey(env, "SHOP_STATS_RPC_KEY")
	if statsErr != nil {
		panic(statsErr)
	}
	addr := env.Required("AFTERSALE_ADDR")
	dsn := env.Required("MYSQL_DSN")
	etcdEndpoints := env.List("ETCD_ENDPOINTS", nil)
	settlementAddr := env.String("SETTLEMENT_SERVICE_ADDR", "127.0.0.1:8897")
	paymentAddr := env.String("PAYMENT_SERVICE_ADDR", "127.0.0.1:8894")
	probeAddr := env.String("PROBE_ADDR", ":8082")
	operationsKey, err := rpc.LoadOperationsKey(env, "ARBITRATION_RPC_KEY")
	if err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	ctx := context.Background()
	db, err := store.OpenConfigured(ctx, env, dsn, store.Pool{MaxOpen: 32, MaxIdle: 8, MaxLifetime: time.Hour})
	if err != nil {
		panic(err)
	}
	readDB, err := store.ReserveReadPool(ctx, dsn, db)
	if err != nil {
		panic(err)
	}
	etcd, err := clientv3.New(clientv3.Config{Endpoints: etcdEndpoints, DialTimeout: 5 * time.Second})
	if err != nil {
		panic(err)
	}
	lease, err := idgen.AcquireMachine(ctx, etcd, "aftersale@"+addr, 30*time.Second)
	if err != nil {
		panic(err)
	}
	refundKey, err := rpc.LoadOperationsKey(env, "AFTERSALE_REFUND_RPC_KEY")
	if err != nil {
		panic(err)
	}
	effectsKey, err := rpc.LoadOperationsKey(env, "AGENT_EFFECTS_RPC_KEY")
	if err != nil {
		panic(err)
	}
	if !rpc.DistinctKeys(statsKey, operationsKey, refundKey, effectsKey) {
		panic("售后经营统计、运营、退款及助手 RPC 须分别配置密钥")
	}
	refunder := moneyRefunder{
		key:        refundKey,
		settlement: settlementservice.MustNewClient("settlement", rpc.ClientOptions(settlementAddr, 3*time.Second)...),
		payment:    paymentservice.MustNewClient("payment", rpc.ClientOptions(paymentAddr, 3*time.Second)...),
	}
	svc := service.New(db, idgen.FromLease(lease), refunder, log)
	svc.CarrierKey, err = mockcarrier.PublicKey(env)
	if err != nil {
		panic(err)
	}
	svc.ReviewReadDB = readDB
	buyerItemKey, err := rpc.LoadOperationsKey(env, "BUYER_ITEM_RPC_KEY")
	if err != nil {
		panic(err)
	}
	orders := orderservice.MustNewClient("order", rpc.ClientOptions(env.String("ORDER_SERVICE_ADDR", "127.0.0.1:8892"), 3*time.Second)...)
	svc.ReadAgentOrder = func(ctx context.Context, req *order.OrderItemRef) (*order.OrderSummary, error) {
		return orders.GetOrderByItem(rpc.WithBuyerKey(ctx, buyerItemKey), req)
	}

	if err := svc.CheckLegacyData(ctx); err != nil {
		log.Error("存量售后数据未迁移，拒绝启动", "err", err)
		os.Exit(1)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	options := append(rpc.ServerOptions(listener), rpc.RequireMerchantKey(statsKey, "GetShopRefundDays"), rpc.RequireOperationsKey(operationsKey, "Rule", "ListArbitrations", "Close", "ResumeRefund"), rpc.RequireAgentEffectsKey(effectsKey, "ApplyFromAgent", "GetAgentApplyReceipt"))
	kitex := aftersaleservice.NewServer(svc, options...)
	app := lifecycle.NewService(log, "aftersale")
	app.FailWhen("idgen", lease.Lost, idgen.ErrLeaseLost, lease.Check)
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.AddCheck("mysql-read", func(ctx context.Context) error { return readDB.PingContext(ctx) })
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	app.OnStop("idgen", func(ctx context.Context) error { return lease.Release(ctx) })
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	app.OnStop("mysql-read", func(context.Context) error { return readDB.Close() })
	if _, err := runtime.StartOutbox(log, db, app, env, "vc_aftersale"); err != nil {
		panic(err)
	}
	// 售后超时与中断退款的兜底扫描（05 §6）：每分钟一次，多实例只由选出的一个执行。
	runtime.StartJob(log, app, etcd, "aftersale-timeouts", time.Minute, func(ctx context.Context) error {
		n, err := svc.SweepTimeouts(ctx, 200)
		if n > 0 {
			log.Info("售后超时处理", "handled", n)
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
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "aftersale", app.Probes(), runtime.Queues.Handle)}
	go func() { _ = probes.ListenAndServe() }()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	if err := app.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
		os.Exit(1)
	}
}
