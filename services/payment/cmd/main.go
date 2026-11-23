// payment 服务进程：MySQL、发号与 Kitex（docs/platform/11）。
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/Zesadv7/voyacart-agent/api/gen/payment/paymentservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/payment/internal/service"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
)

func main() {
	log := observe.NewLogger(os.Stdout, "payment", slog.LevelInfo)
	env := config.FromOS()
	addr := env.Required("PAYMENT_ADDR")
	dsn := env.Required("MYSQL_DSN")
	etcdEndpoints := env.List("ETCD_ENDPOINTS", nil)
	publicPEM := env.Secret("PAYMOCK_PUBLIC")
	payBase := env.String("PAYMOCK_URL", "http://127.0.0.1:8099/pay/")
	channelURL := env.String("PAYMOCK_API_URL", "")
	var apiKey, reversalKey []byte
	if channelURL != "" {
		apiKey = env.Secret("PAYMOCK_API_KEY")
		reversalKey = env.Secret("PAYMOCK_REVERSAL_KEY")
	}
	probeAddr := env.String("PROBE_ADDR", ":8082")
	if err := env.Err(); err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	block, _ := pem.Decode(publicPEM)
	if block == nil {
		panic("payment: 模拟通道公钥不是 PEM")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		panic(err)
	}
	pub, ok := parsed.(ed25519.PublicKey)
	if !ok {
		panic(fmt.Errorf("payment: 公钥不是 Ed25519"))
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
	lease, err := idgen.AcquireMachine(ctx, etcd, "payment@"+addr, 30*time.Second)
	if err != nil {
		panic(err)
	}
	svc := service.New(db, idgen.FromLease(lease), pub, func(no string) string { return payBase + no })
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	refundKey, err := rpc.LoadOperationsKey(env, "AFTERSALE_REFUND_RPC_KEY")
	if err != nil {
		panic(err)
	}
	kitex := paymentservice.NewServer(svc, append(rpc.ServerOptions(listener), rpc.RequireOperationsKey(refundKey, "Refund"))...)
	app := lifecycle.NewService(log, "payment")
	app.FailWhen("idgen", lease.Lost, idgen.ErrLeaseLost, lease.Check)
	app.AddCheck("mysql", func(ctx context.Context) error { return db.PingContext(ctx) })
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	app.OnStop("idgen", func(ctx context.Context) error { return lease.Release(ctx) })
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	probeMux := http.NewServeMux()
	probeMux.Handle("/", app.Probes())
	if channelURL != "" {
		channel, err := svc.ConfigureMockChannel(channelURL, apiKey, reversalKey)
		if err != nil {
			panic(err)
		}
		runtime.StartJob(log, app, etcd, "payment-mock-query", 30*time.Second, svc.PollMockCharges)
		runtime.StartJob(log, app, etcd, "payment-mock-reversal", 30*time.Second, svc.RetryMockReversals)
		runtime.StartJob(log, app, etcd, "payment-mock-reconcile", time.Minute, func(ctx context.Context) error {
			date, counts, err := svc.ReconcileNextMockDay(ctx, time.Now())
			if err == nil && date != "" {
				log.Info("模拟通道日对账完成", "date", date, "counts", counts)
			}
			return err
		})
		probeMux.HandleFunc("POST /internal/payments/reconcile/{date}", func(w http.ResponseWriter, r *http.Request) {
			if !channel.Authorized(r) {
				http.Error(w, "未授权", http.StatusUnauthorized)
				return
			}
			day, err := mockchannel.Day(r.PathValue("date"))
			if err != nil || !day.Before(mockchannel.Today(time.Now())) {
				http.Error(w, "对账日期必须为已结束的交易日", http.StatusBadRequest)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			defer cancel()
			counts, err := svc.ReconcileMockDay(ctx, day)
			if err != nil {
				log.ErrorContext(ctx, "手动对账失败", "date", r.PathValue("date"), "err", err)
				http.Error(w, "模拟通道对账失败，请重试", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			if err := json.NewEncoder(w).Encode(counts); err != nil {
				log.WarnContext(ctx, "写入模拟对账结果失败", "err", err)
			}
		})
	}
	if _, err := runtime.StartOutbox(log, db, app, env, "vc_payment"); err != nil {
		panic(err)
	}
	// 关单时关闭仍在支付中的支付单，之后到达的回调记为关单后到账。
	if err := runtime.StartConsumer(log, db, app, env, "cg_payment", map[string]string{"vc_order": "closed"}, 1, svc.HandleEvent); err != nil {
		panic(err)
	}
	// 最后注册、最先停止：先停止接收 RPC，再停消费/投递，最后关闭数据库与租约。
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("kitex 退出", "err", err)
		}
	}()
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "payment", probeMux, runtime.Queues.Handle), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = probes.ListenAndServe() }()
	app.OnStop("probes", func(ctx context.Context) error { return probes.Shutdown(ctx) })
	if err := app.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
		os.Exit(1)
	}
}
