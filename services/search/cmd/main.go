package main

import (
	"context"
	"errors"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/product/productindexservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/search/searchservice"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/pkg/runtime"
	"github.com/Zesadv7/voyacart-agent/services/search/internal/service"
	"github.com/redis/go-redis/v9"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func main() {
	log := observe.NewLogger(os.Stdout, "search", slog.LevelInfo)
	env := config.FromOS()
	addr := env.Required("SEARCH_ADDR")
	productAddr := env.Required("PRODUCT_SERVICE_ADDR")
	endpoint := env.Required("ELASTICSEARCH_URL")
	probeAddr := env.String("PROBE_ADDR", ":8082")
	redisAddrs := env.List("REDIS_ADDRS", []string{"127.0.0.1:6379"})
	prefix := env.String("REDIS_PREFIX", "vc:")
	etcdEndpoints := env.List("ETCD_ENDPOINTS", nil)
	var apiKey, redisPassword string
	if env.String("ELASTICSEARCH_API_KEY_FILE", "") != "" {
		apiKey = strings.TrimSpace(string(env.Secret("ELASTICSEARCH_API_KEY")))
	}
	if env.String("REDIS_PASSWORD_FILE", "") != "" {
		redisPassword = strings.TrimSpace(string(env.Secret("REDIS_PASSWORD")))
	}
	every := env.Duration("SEARCH_SYNC_INTERVAL", 2*time.Second)
	inferenceID := env.String("SEARCH_INFERENCE_ID", "")
	dimensions := env.Int("SEARCH_VECTOR_DIMENSIONS", 384)
	syncTimeout := env.Duration("SEARCH_SYNC_TIMEOUT", 5*time.Minute)
	if err := env.Err(); err != nil {
		log.Error("搜索配置错误", "err", err)
		os.Exit(1)
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
		every < time.Second || syncTimeout < time.Second || len(etcdEndpoints) == 0 {
		log.Error("检查 Elasticsearch 地址、同步周期及单轮超时（至少 1 秒）和 etcd 地址")
		os.Exit(1)
	}
	etcd, err := clientv3.New(clientv3.Config{Endpoints: etcdEndpoints, DialTimeout: 5 * time.Second})
	if err != nil {
		panic(err)
	}
	rdb := redis.NewUniversalClient(&redis.UniversalOptions{Addrs: redisAddrs, Password: redisPassword})
	index := productindexservice.MustNewClient("product", rpc.ClientOptions(productAddr, 5*time.Second)...)
	products := productservice.MustNewClient("product", rpc.ClientOptions(productAddr, 800*time.Millisecond)...)
	svc := service.New(endpoint, apiKey, prefix, &http.Client{Timeout: 10 * time.Second}, index, products, rdb, log)
	if inferenceID != "" {
		if err := svc.ConfigureSemantic(inferenceID, dimensions); err != nil {
			panic(err)
		}
	}
	svc.SyncTimeout = syncTimeout
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	kitex := searchservice.NewServer(svc, rpc.ServerOptions(listener)...)
	app := lifecycle.NewService(log, "search")
	app.AddCheck("index", svc.Ready)
	app.AddCheck("redis", func(ctx context.Context) error { return rdb.Ping(ctx).Err() })
	app.OnStop("redis", func(context.Context) error { return rdb.Close() })
	app.OnStop("etcd", func(context.Context) error { return etcd.Close() })
	runtime.StartJob(log, app, etcd, "search.catalog", every, svc.Sync)
	if inferenceID != "" {
		runtime.StartJob(log, app, etcd, "search.vectors", 2*time.Second, svc.Enrich)
	}
	app.OnStop("kitex", func(context.Context) error { return kitex.Stop() })
	go func() {
		if err := kitex.Run(); err != nil {
			log.Error("搜索 RPC 退出", "err", err)
		}
	}()
	probes := &http.Server{Addr: probeAddr, Handler: opsapi.Mount(env, "search", app.Probes(), runtime.Queues.Handle)}
	go func() {
		if err := probes.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("搜索探针退出", "err", err)
		}
	}()
	app.OnStop("probes", probes.Shutdown)
	if err := app.Wait(context.Background()); err != nil {
		log.Error("搜索进程停止失败", "err", err)
		os.Exit(1)
	}
}
