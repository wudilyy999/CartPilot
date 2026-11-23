package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/gatewayobserve"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client"
	"github.com/cloudwego/kitex/transport"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/agent/agentservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics/logisticsservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/shopcouponservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/notify/notifyservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement/settlementservice"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/idempotency"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/ratelimit"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

func downstream(addr string) []client.Option {
	return append(rpc.ClientOptions(addr, 3*time.Second), client.WithTransportProtocol(transport.TTHeaderFramed))
}

func main() {
	log := observe.NewLogger(os.Stdout, "merchant-gateway", slog.LevelInfo)
	if err := run(log, config.FromOS()); err != nil {
		log.Error("商家网关退出", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, env *config.Env) error {
	httpAddr := env.String("HTTP_ADDR", ":8080")
	probeAddr := env.String("PROBE_ADDR", ":8081")
	internalAddr := env.String("MERCHANT_INTERNAL_ADDR", "")
	var toolKey, agentWriteKey, effectsKey string
	if internalAddr != "" {
		toolKey = string(env.Secret("AGENT_INTERNAL_KEY"))
		var err error
		agentWriteKey, err = rpc.LoadOperationsKey(env, "AGENT_MERCHANT_WRITE_KEY")
		if err != nil {
			return err
		}
		effectsKey, err = rpc.LoadOperationsKey(env, "AGENT_MERCHANT_EFFECTS_RPC_KEY")
		if err != nil {
			return err
		}
		if strings.EqualFold(toolKey, agentWriteKey) || strings.EqualFold(toolKey, effectsKey) || strings.EqualFold(agentWriteKey, effectsKey) {
			return errors.New("商家助手各内部密钥须独立")
		}
	}
	addrs := env.List("REDIS_ADDRS", []string{"127.0.0.1:6379"})
	prefix := env.String("REDIS_PREFIX", "vc:")
	kid := env.String("MERCHANT_JWT_KID", "merchant-k1")
	privatePEM, publicPEM := env.Secret("MERCHANT_JWT_PRIVATE"), env.Secret("MERCHANT_JWT_PUBLIC")
	keyHex, macHex := env.Secret("MERCHANT_GATEWAY_PII_KEY"), env.Secret("MERCHANT_GATEWAY_PII_MAC_KEY")
	imageBucket := env.String("IMAGE_BUCKET", "voyacart-images")
	imageStore, err := minio.New(env.String("OBJECTSTORE_ENDPOINT", "objectstore:9000"), &minio.Options{
		Creds:  credentials.NewStaticV4(env.String("OBJECTSTORE_ACCESS_KEY", "voyacart"), string(env.Secret("OBJECTSTORE_SECRET_KEY")), ""),
		Secure: env.Bool("OBJECTSTORE_TLS", false), Region: "us-east-1",
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return fmt.Errorf("对象存储配置: %w", err)
	}
	if err := env.Err(); err != nil {
		return err
	}
	if len(addrs) == 0 {
		return errors.New("VC_REDIS_ADDRS 至少需要一个地址")
	}
	signer, err := auth.ParsePrivateKey(privatePEM, kid)
	if err != nil {
		return err
	}
	verifier, err := auth.ParsePublicKeys(auth.Merchant, map[string][]byte{kid: publicPEM})
	if err != nil {
		return err
	}
	key, err := hex.DecodeString(string(keyHex))
	if err != nil {
		return errors.New("商家网关加密密钥须为 64 位十六进制")
	}
	mac, err := hex.DecodeString(string(macHex))
	if err != nil {
		return errors.New("商家网关指纹密钥须为 64 位十六进制")
	}
	box, err := pii.New(map[uint16][]byte{1: key}, 1, mac)
	if err != nil {
		return err
	}
	clientIP, err := trustedClientIP(env.List("TRUSTED_PROXY_CIDRS", nil))
	if err != nil {
		return fmt.Errorf("可信代理网段非法: %w", err)
	}
	redisPassword := ""
	if path := env.String("REDIS_PASSWORD_FILE", ""); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		redisPassword = strings.TrimSpace(string(b))
	}

	var rdb redis.UniversalClient
	if len(addrs) == 1 {
		rdb = redis.NewClient(&redis.Options{Addr: addrs[0], Password: redisPassword})
	} else {
		rdb = redis.NewClusterClient(&redis.ClusterOptions{Addrs: addrs, Password: redisPassword})
	}
	m := merchantservice.MustNewClient("merchant", downstream(env.String("MERCHANT_SERVICE_ADDR", "127.0.0.1:8889"))...)
	productAddr := env.String("PRODUCT_SERVICE_ADDR", "127.0.0.1:8890")
	merchantProductKey, err := rpc.LoadOperationsKey(env, "MERCHANT_PRODUCT_RPC_KEY")
	if err != nil {
		return err
	}
	statsKey, err := rpc.LoadOperationsKey(env, "SHOP_STATS_RPC_KEY")
	if err != nil {
		return err
	}
	g := &gateway{media: imageStore, imageBucket: imageBucket, statsKey: statsKey, merchantProductKey: merchantProductKey,
		agent:         agentservice.MustNewClient("agent", downstream(env.String("AGENT_SERVICE_ADDR", "127.0.0.1:9015"))...),
		agentModel:    env.String("AGENT_MODEL_LABEL", ""),
		agentWriteKey: agentWriteKey, agentEffectsKey: effectsKey,
		aftersale:  aftersaleservice.MustNewClient("aftersale", downstream(env.String("AFTERSALE_SERVICE_ADDR", "127.0.0.1:8899"))...),
		orders:     orderservice.MustNewClient("order", downstream(env.String("ORDER_SERVICE_ADDR", "127.0.0.1:8892"))...),
		logistics:  logisticsservice.MustNewClient("logistics", downstream(env.String("LOGISTICS_SERVICE_ADDR", "127.0.0.1:8898"))...),
		notify:     notifyservice.MustNewClient("notify", downstream(env.String("NOTIFY_SERVICE_ADDR", "127.0.0.1:8896"))...),
		settlement: settlementservice.MustNewClient("settlement", downstream(env.String("SETTLEMENT_SERVICE_ADDR", "127.0.0.1:8897"))...),
		inventory:  inventoryservice.MustNewClient("inventory", downstream(env.String("INVENTORY_SERVICE_ADDR", "127.0.0.1:8891"))...),
		catalog:    productservice.MustNewClient("product", downstream(productAddr)...),
		products:   productmanageservice.MustNewClient("product", downstream(productAddr)...),
		log:        log, merchant: m, redis: rdb, prefix: prefix + "merchant:",
		signer: signer, verify: verifier, box: box,
		sessions: auth.NewSessions(rdb, prefix, auth.Merchant),
		idem:     idempotency.New(rdb, prefix), limits: ratelimit.New(rdb, prefix+"merchant:"),
	}
	if env.String("SHOP_MARKETING_RPC_KEY_FILE", "") != "" {
		key, err := rpc.LoadOperationsKey(env, "SHOP_MARKETING_RPC_KEY")
		if err != nil {
			return err
		}
		g.shopMarketingKey = key
		g.shopCoupons = shopcouponservice.MustNewClient("marketing", downstream(env.String("MARKETING_SERVICE_ADDR", "127.0.0.1:8893"))...)
	}

	g.sessions.TTL = accessTTL
	hz := server.Default(server.WithHostPorts(httpAddr), server.WithMaxRequestBodySize(6*1024*1024))
	hz.Use(gatewayobserve.HertzRequest)
	hz.SetClientIPFunc(clientIP)
	g.register(hz)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lc := lifecycle.NewService(log, "merchant-gateway")
	lc.AddCheck("redis", func(ctx context.Context) error { return rdb.Ping(ctx).Err() })
	probe := &http.Server{Addr: probeAddr, Handler: lc.Probes(), ReadHeaderTimeout: 3 * time.Second}
	lc.OnStop("redis", func(context.Context) error { return rdb.Close() })
	lc.OnStop("probe", probe.Shutdown)
	lc.OnStop("http", hz.Shutdown)
	failed := make(chan error, 3)
	if internalAddr != "" {
		internal := server.Default(server.WithHostPorts(internalAddr), server.WithMaxRequestBodySize(32<<10))
		internal.Use(gatewayobserve.InternalRequest)
		g.registerAgentTools(internal, toolKey)
		lc.OnStop("internal-http", internal.Shutdown)
		go func() {
			if err := internal.Run(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				failed <- err
				cancel()
			}
		}()
	}
	go func() {
		if err := probe.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			failed <- err
			cancel()
		}
	}()
	go func() {
		if err := hz.Run(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			failed <- err
			cancel()
		}
	}()
	err = lc.Wait(ctx)
	select {
	case startErr := <-failed:
		return errors.Join(startErr, err)
	default:
		return err
	}
}
