package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment/paymentservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/paymock"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockpayout"
	"github.com/cloudwego/kitex/client/callopt"
)

var payPage = template.Must(template.New("pay").Parse(`<!doctype html><html lang="zh-CN"><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>模拟支付 · Voyacart</title>
<style>body{font:16px system-ui;margin:12vh auto;max-width:26em;padding:1em}button{font:inherit;padding:.6em 1.4em}</style>
<h1>Voyacart 模拟支付</h1><p>本地测试通道，不会扣款。</p>
<p>支付单 {{.Number}}</p><p>金额 ¥{{.Amount}}</p><form method="post"><button>确认模拟付款</button></form></html>`))

type payments interface {
	GetPayment(context.Context, *payment.ByNoReq, ...callopt.Option) (*payment.PaymentView, error)
	Notify(context.Context, *payment.NotifyReq, ...callopt.Option) (*payment.NotifyResult_, error)
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	env := config.FromOS()
	address := env.String("PAYMOCK_ADDR", ":8099")
	paymentAddr := env.Required("PAYMENT_SERVICE_ADDR")
	private := env.Secret("PAYMOCK_PRIVATE")
	confirmKey := env.Secret("PAYMOCK_CONFIRM_KEY")
	apiKey := env.Secret("PAYMOCK_API_KEY")
	reversalKey := env.Secret("PAYMOCK_REVERSAL_KEY")
	callbackURL := env.String("PAYMOCK_PAYOUT_CALLBACK_URL", "")
	var payoutKey []byte
	if callbackURL != "" {
		payoutKey = env.Secret("PAYMOCK_PAYOUT_KEY")
	}
	declineShop := env.Int("PAYMOCK_PAYOUT_DECLINE_SHOP", 0)
	dsn := env.Required("MYSQL_DSN")
	if err := env.Err(); err != nil {
		logger.Error("读取模拟支付配置", "err", err)
		os.Exit(1)
	}
	if len(confirmKey) < 32 || !mockchannel.SeparateKeys(apiKey, reversalKey) || bytes.Equal(confirmKey, reversalKey) {
		logger.Error("模拟支付密钥至少需要 32 字节，冲正密钥须独立")
		os.Exit(1)
	}
	block, _ := pem.Decode(private)
	if block == nil {
		logger.Error("模拟支付私钥不是 PEM")
		os.Exit(1)
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		logger.Error("解析模拟支付私钥失败", "err", err)
		os.Exit(1)
	}
	signer, ok := key.(ed25519.PrivateKey)
	if !ok {
		logger.Error("模拟支付私钥必须使用 Ed25519")
		os.Exit(1)
	}
	downstream := paymentservice.MustNewClient("payment", rpc.ClientOptions(paymentAddr, 3*time.Second)...)
	db, err := store.OpenConfigured(context.Background(), env, dsn, store.Pool{MaxOpen: 16, MaxIdle: 4, MaxLifetime: time.Hour})
	if err != nil {
		panic(err)
	}
	app := lifecycle.New(logger)
	app.OnStop("mysql", func(context.Context) error { return db.Close() })
	app.AddCheck("charge", func(ctx context.Context) error {
		// 新环境应先执行 paymock_db 迁移。
		rows, err := db.QueryContext(ctx, "SELECT payment_no FROM charge LIMIT 0")
		if err != nil {
			return err
		}
		return rows.Close()
	})
	mux := http.NewServeMux()
	mux.Handle("/healthz", app.Probes())
	mux.Handle("/readyz", app.Probes())
	if callbackURL != "" {
		if !mockchannel.SeparateKeys(payoutKey, apiKey) || bytes.Equal(payoutKey, reversalKey) || bytes.Equal(payoutKey, confirmKey) {
			panic("模拟打款需要独立密钥")
		}
		payout := &mockpayout.Channel{DB: db, MerchantSchema: "merchant_db", Key: payoutKey, Signer: signer, CallbackURL: callbackURL, DeclineShop: int64(declineShop), Log: logger}
		for _, method := range []string{"GET", "POST"} {
			mux.Handle(method+" "+mockpayout.Path+"{id}", payout)
		}
	}
	channelRoutes(mux, ledger{db}, signer, apiKey, reversalKey, logger)
	for _, method := range []string{"GET", "POST"} {
		mux.HandleFunc(method+" /paymock/pay/{payment}", payHandler(downstream, (ledger{db}).charge, signer, confirmKey, logger))
	}
	server := &http.Server{Addr: address, Handler: http.NewCrossOriginProtection().Handler(mux), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second}
	app.OnStop("http", server.Shutdown)
	go func() {
		if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			logger.Error("模拟支付监听失败", "err", err)
			os.Exit(1)
		}
	}()
	if err := app.Wait(context.Background()); err != nil {
		logger.Error("模拟支付停机失败", "err", err)
		os.Exit(1)
	}
}

func payHandler(client payments, charge func(context.Context, string, int64) (mockchannel.Fact, error), key ed25519.PrivateKey, confirmKey []byte, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		number := r.PathValue("payment")
		if !mockchannel.ValidPaymentNo(number) {
			http.NotFound(w, r)
			return
		}
		trade, ok := paymock.ConfirmTrade(confirmKey, number, r.URL.Query().Get("confirm"), time.Now())
		if !ok {
			http.Error(w, "确认链接无效或已过期，请回到订单页重新发起", http.StatusForbidden)
			return
		}
		ctx := r.Context()
		current, err := client.GetPayment(ctx, &payment.ByNoReq{No: number})
		if err != nil {
			if errs.Is(err, errs.NotFound) {
				http.NotFound(w, r)
				return
			}
			logger.ErrorContext(ctx, "读取模拟支付单失败", "err", err)
			http.Error(w, "暂时无法读取支付单", http.StatusBadGateway)
			return
		}
		if current.TradeNo != trade || current.PaymentNo != number {
			http.Error(w, "支付单与交易单不匹配", http.StatusForbidden)
			return
		}
		target := "/pay/result?trade=" + url.QueryEscape(current.TradeNo)
		if current.Status == "succeeded" {
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		if current.Status != "paying" {
			http.Error(w, "支付单已失效，请回到订单页查看", http.StatusConflict)
			return
		}
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			amount := fmt.Sprintf("%d.%02d", current.AmountCents/100, current.AmountCents%100)
			if err := payPage.Execute(w, struct{ Number, Amount string }{number, amount}); err != nil {
				logger.WarnContext(ctx, "输出模拟支付页面失败", "err", err)
			}
			return
		}
		fact, err := charge(ctx, number, current.AmountCents)
		if err != nil {
			logger.ErrorContext(ctx, "模拟通道记录扣款失败", "err", err)
			http.Error(w, "支付结果待确认，请回到订单页查询", http.StatusBadGateway)
			return
		}
		if fact.AmountCents != current.AmountCents || fact.Reversed {
			http.Error(w, "模拟通道流水与支付单不匹配或已冲正", http.StatusConflict)
			return
		}
		callback := &payment.NotifyReq{
			PaymentNo: number, AmountCents: fact.AmountCents, ChannelTxnNo: fact.Transaction,
			TimestampMs: time.Now().UnixMilli(), PaidAtMs: &fact.PaidAtMS,
		}
		callback.Signature = hex.EncodeToString(ed25519.Sign(key, mockchannel.NotifyMessage(callback)))
		result, err := client.Notify(ctx, callback)
		if err != nil {
			logger.ErrorContext(ctx, "模拟支付回调结果未知", "err", err)
			http.Error(w, "支付结果待确认，请回到订单页查询", http.StatusBadGateway)
			return
		}
		if !result.Accepted {
			http.Error(w, "支付回调未被接受", http.StatusConflict)
			return
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	}
}
