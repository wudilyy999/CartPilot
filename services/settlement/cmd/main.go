// settlement 服务进程：MySQL、发号与 Kitex（docs/platform/11）。
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement/settlementservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockpayout"
	"github.com/Zesadv7/voyacart-agent/services/settlement/internal/service"
)

// 结算入账只接受事件消费者。保留旧方法名以便旧客户端收到明确拒绝。
type rpcSettlement struct{ *service.Service }

func (rpcSettlement) RecordPaymentReceived(context.Context, *settlement.PaidReq) (*settlement.PostEntriesResp, error) {
	return nil, errs.PermissionDenied
}

func (rpcSettlement) SettleOrder(context.Context, *settlement.SettleOrderReq) (*settlement.PostEntriesResp, error) {
	return nil, errs.PermissionDenied
}

func main() {
	log := observe.NewLogger(os.Stdout, "settlement", slog.LevelInfo)
	env := config.FromOS()
	addr := env.Required("SETTLEMENT_ADDR")
	dsn := env.Required("MYSQL_DSN")
	etcdEndpoints := env.List("ETCD_ENDPOINTS", nil)
	probeAddr := env.String("PROBE_ADDR", ":8082")
	cyclesEnabled := env.Bool("SETTLEMENT_CYCLES_ENABLED", false)
	cyclesPaused := env.Bool("SETTLEMENT_CYCLES_PAUSED", false)
	operationsKey, err := rpc.LoadOperationsKey(env, "SETTLEMENT_RPC_KEY")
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
	lease, err := idgen.AcquireMachine(ctx, etcd, "settlement@"+addr, 30*time.Second)
	if err != nil {
		panic(err)
	}
	svc := service.New(db, idgen.FromLease(lease))
	if cyclesEnabled {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := svc.EnableSettlementCycles(probe, cyclesPaused)
		cancel()
		if err != nil {
			panic(err)
		}
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	refundKey, err := rpc.LoadOperationsKey(env, "AFTERSALE_REFUND_RPC_KEY")
	if err != nil {
		panic(err)
	}
	options := append(rpc.ServerOptions(listener),
		rpc.RequireOperationsKey(refundKey, "FreezeAftersaleRefund", "PostAftersaleRefund"),
		rpc.RequireOperationsKey(operationsKey, "DecideWithdrawal", "ListOpsWithdrawals", "GetWithdrawalByReview",
			"GenerateSettlementCycle", "ListSettlementCycles", "GetSettlementCycle", "DecideSettlementCycle",
			"GetSettlementCycleByReview", "ReconcilePaymentBill"))
	kitex := settlementservice.NewServer(&rpcSettlement{svc}, options...)
	app := lifecycle.NewService(log, "settlement")
	app.FailWhen("idgen", lease.Lost, idgen.ErrLeaseLost, lease.Check)
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	app.OnStop("idgen", func(ctx context.Context) error { return lease.Release(ctx) })
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	if err := runtime.StartConsumer(log, db, app, env, "cg_settlement", map[string]string{"vc_payment": "succeeded", "vc_merchant": "approved || frozen || unfrozen", "vc_order": "completed"}, 1, svc.HandleEvent); err != nil {
		panic(err)
	}
	probeMux := http.NewServeMux()
	probeMux.Handle("/", app.Probes())
	if base := env.String("PAYMOCK_PAYOUT_URL", ""); base != "" {
		key := env.Secret("PAYMOCK_PAYOUT_KEY")
		public := env.Secret("PAYMOCK_PUBLIC")
		if err := env.Err(); err != nil {
			panic(err)
		}
		block, _ := pem.Decode(public)
		if block == nil {
			panic("模拟打款公钥不是 PEM")
		}
		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			panic(err)
		}
		pub, ok := parsed.(ed25519.PublicKey)
		if !ok || len(key) < 32 {
			panic("模拟打款公钥或认证密钥无效")
		}
		payouts := &service.Payouts{Settlement: svc, Channel: &mockpayout.Client{Base: base, Key: key, Public: pub}, Log: log}
		probeMux.HandleFunc("POST "+mockpayout.NotifyPath, payouts.Notify)
		runtime.StartJob(log, app, etcd, "withdrawal-payout", 10*time.Second, payouts.Run)
	}
	if cyclesEnabled && !cyclesPaused {
		runtime.StartJob(log, app, etcd, "settlement-cycle", time.Minute, func(ctx context.Context) error {
			return svc.RunSettlementCycles(ctx, log)
		})
	}
	// 最后注册、最先停止：先停止接收 RPC，再停消费/投递，最后关闭数据库与租约。
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("kitex 退出", "err", err)
		}
	}()
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "settlement", probeMux, runtime.Queues.Handle), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second}
	go func() { _ = probes.ListenAndServe() }()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	if err := app.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
		os.Exit(1)
	}
}
