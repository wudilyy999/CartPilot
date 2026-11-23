// carriermock 是本地独立承运商模拟进程，按原事件时间签名并回调 logistics。
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics/logisticsservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/services/logistics/mockcarrier"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	env := config.FromOS()
	address := env.String("CARRIERMOCK_ADDR", "127.0.0.1:8100")
	target := env.Required("LOGISTICS_SERVICE_ADDR")
	privatePEM := env.Secret("CARRIERMOCK_PRIVATE")
	apiKey := env.Secret("CARRIERMOCK_API_KEY")
	if err := env.Err(); err != nil {
		panic(err)
	}
	if len(apiKey) < 32 {
		panic("carriermock: 内网密钥至少需要 32 字节")
	}
	block, _ := pem.Decode(privatePEM)
	if block == nil {
		panic("carriermock: 模拟承运商私钥不是 PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		panic(err)
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		panic("carriermock: 模拟承运商私钥不是 Ed25519")
	}
	client := logisticsservice.MustNewClient("logistics", rpc.ClientOptions(target, 3*time.Second)...)
	app := lifecycle.New(log)
	mux := http.NewServeMux()
	mux.Handle("/", app.Probes())
	returns := aftersaleservice.MustNewClient("aftersale", rpc.ClientOptions(env.String("AFTERSALE_SERVICE_ADDR", "127.0.0.1:8899"), 3*time.Second)...)
	mux.HandleFunc("POST /internal/carriermock/return-delivery", mockcarrier.ReturnHandler(returns, key, apiKey, log))
	mux.HandleFunc("POST /internal/carriermock/tracking", mockcarrier.TrackingHandler(client, key, apiKey, log))
	server := &http.Server{Addr: address, Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second}
	app.OnStop("http", server.Shutdown)
	go func() {
		if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			log.Error("模拟承运商监听失败", "err", err)
			os.Exit(1)
		}
	}()
	if err := app.Wait(context.Background()); err != nil {
		log.Error("模拟承运商停机失败", "err", err)
		os.Exit(1)
	}
}
