// 买家网关入口（docs/platform/04）：Hertz HTTP → Kitex user 服务。
package main

import (
	"context"
	"errors"
	"github.com/Zesadv7/voyacart-agent/pkg/gatewayobserve"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client"
	"github.com/cloudwego/kitex/transport"
	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/agent/agentservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/cart/cartservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/llm/llmservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics/logisticsservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/marketingservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/notify/notifyservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment/paymentservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/search/searchservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/user/userservice"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

// rpcTimeout 是网关调用下游的期限；cart 的用户锁等待须小于它，避免锁等待吃掉整个期限后仍返回不确定结果。
const rpcTimeout = 3 * time.Second

// downstream 是网关调用下游的客户端选项：统一 3 秒 RPC 超时，经 TTHeader 传给服务端，
// 服务端 rpc.ServerOptions 按同一期限取消处理，业务错误经响应头回传后还原为 *errs.Error。
func downstream(addr string) []client.Option {
	return append(rpc.ClientOptions(addr, rpcTimeout), client.WithTransportProtocol(transport.TTHeaderFramed))
}

func main() {
	log := observe.NewLogger(os.Stdout, "buyer-gateway", slog.LevelInfo)
	env := config.FromOS()

	httpAddr := env.String("HTTP_ADDR", ":8080")
	probeAddr := env.String("PROBE_ADDR", ":8081")
	redisAddr := env.String("REDIS_ADDRS", "127.0.0.1:6379")
	redisPasswordFile := env.String("REDIS_PASSWORD_FILE", "")
	prefix := env.String("REDIS_PREFIX", "vc:")
	userAddr := env.String("USER_SERVICE_ADDR", "127.0.0.1:8888")
	productAddr := env.String("PRODUCT_SERVICE_ADDR", "127.0.0.1:8890")
	searchAddr := env.String("SEARCH_SERVICE_ADDR", "")
	jwtPEM := env.Secret("JWT_PUBLIC")
	jwtKID := env.String("JWT_PUBLIC_KID", "k1")
	var paymockKey []byte
	if env.String("PAYMOCK_CONFIRM_KEY_FILE", "") != "" {
		paymockKey = env.Secret("PAYMOCK_CONFIRM_KEY")
		if len(paymockKey) < 32 {
			log.Error("模拟支付确认密钥至少需要 32 字节")
			os.Exit(1)
		}
	}
	// 只有这些网段的直连对端（入口负载均衡/反向代理）可以携带转发头；默认不信任任何代理。
	trustedProxies := env.List("TRUSTED_PROXY_CIDRS", nil)
	captcha, captchaErr := captchaFromEnv(env)
	agentAddr := env.String("AGENT_SERVICE_ADDR", "")
	internalAddr := env.String("BUYER_INTERNAL_ADDR", "")
	var llmAddr string
	if agentAddr != "" {
		llmAddr = env.Required("LLM_SERVICE_ADDR")
		internalAddr = env.Required("BUYER_INTERNAL_ADDR")
	}
	agentHTTP, agentErr := agentHTTPFromEnv(env)
	eventLimit := env.Int("BUYER_EVENTS_MAX_CONNECTIONS", 20000)
	itemKey, itemKeyErr := rpc.LoadOperationsKey(env, "BUYER_ITEM_RPC_KEY")
	visitKey, visitErr := rpc.LoadOperationsKey(env, "BUYER_VISIT_RPC_KEY")
	reviewKey, reviewKeyErr := rpc.LoadOperationsKey(env, "BUYER_REVIEW_RPC_KEY")
	if err := errors.Join(env.Err(), visitErr, captchaErr, agentErr, itemKeyErr, reviewKeyErr); err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	if !rpc.DistinctKeys(visitKey, itemKey, reviewKey, agentHTTP.effectsKey, agentHTTP.writeKey) {
		log.Error("商品访问、订单行、评价和助手交易 RPC 须分别配置密钥")
		os.Exit(1)
	}
	if eventLimit < 1 || eventLimit > math.MaxInt32 {
		log.Error("VC_BUYER_EVENTS_MAX_CONNECTIONS 须为正整数且不超过 2147483647")
		os.Exit(1)
	}

	redisPassword := ""
	if redisPasswordFile != "" {
		b, err := os.ReadFile(redisPasswordFile)
		if err != nil {
			log.Error("读取 Redis 密码失败", "err", err)
			os.Exit(1)
		}
		redisPassword = strings.TrimSpace(string(b))
	}
	addrs := strings.Split(redisAddr, ",")
	var rdb redis.Cmdable
	var closeRedis func() error
	if len(addrs) == 1 {
		client := redis.NewClient(&redis.Options{Addr: strings.TrimSpace(addrs[0]), Password: redisPassword})
		rdb, closeRedis = client, client.Close
	} else {
		for i := range addrs {
			addrs[i] = strings.TrimSpace(addrs[i])
		}
		client := redis.NewClusterClient(&redis.ClusterOptions{Addrs: addrs, Password: redisPassword})
		rdb, closeRedis = client, client.Close
	}

	verifier, err := auth.ParsePublicKeys(auth.Buyer, map[string][]byte{jwtKID: jwtPEM})
	if err != nil {
		log.Error("解析 JWT 公钥失败", "err", err)
		os.Exit(1)
	}

	userClient := userservice.MustNewClient("user", downstream(userAddr)...)
	productClient := productservice.MustNewClient("product", downstream(productAddr)...)
	app := newApp(log, rdb, prefix, verifier, userClient, productClient)
	app.buyerVisitKey = visitKey
	app.buyerItemKey, app.buyerReviewKey = itemKey, reviewKey
	// 阻塞读专用连接池，订阅流量不占用会话、限流和幂等的连接。
	eventRedis := redis.NewUniversalClient(&redis.UniversalOptions{
		Addrs: addrs, Password: redisPassword, PoolSize: eventLimit,
	})
	app.eventsRDB, app.eventLimit = eventRedis, int32(eventLimit)
	streamCtx, cancelStreams := context.WithCancel(context.Background())
	app.streamCtx = streamCtx
	app.captcha = captcha
	app.paymockKey = paymockKey
	if searchAddr != "" {
		app.searchIndex = searchservice.MustNewClient("search", rpc.ClientOptions(searchAddr, 1800*time.Millisecond)...)
	}
	app.merchants = merchantservice.MustNewClient("merchant", downstream(env.String("MERCHANT_SERVICE_ADDR", "127.0.0.1:8889"))...)
	app.carts = cartservice.MustNewClient("cart", downstream(env.String("CART_SERVICE_ADDR", "127.0.0.1:8895"))...)
	app.stocks = inventoryservice.MustNewClient("inventory", downstream(env.String("INVENTORY_SERVICE_ADDR", "127.0.0.1:8891"))...)
	app.notices = notifyservice.MustNewClient("notify", downstream(env.String("NOTIFY_SERVICE_ADDR", "127.0.0.1:8896"))...)
	app.orders = orderservice.MustNewClient("order", downstream(env.String("ORDER_SERVICE_ADDR", "127.0.0.1:8892"))...)
	app.payments = paymentservice.MustNewClient("payment", downstream(env.String("PAYMENT_SERVICE_ADDR", "127.0.0.1:8894"))...)
	app.shipments = logisticsservice.MustNewClient("logistics", downstream(env.String("LOGISTICS_SERVICE_ADDR", "127.0.0.1:8898"))...)
	app.promos = marketingservice.MustNewClient("marketing", downstream(env.String("MARKETING_SERVICE_ADDR", "127.0.0.1:8893"))...)
	app.aftersales = aftersaleservice.MustNewClient("aftersale", downstream(env.String("AFTERSALE_SERVICE_ADDR", "127.0.0.1:8899"))...)
	if agentAddr != "" {
		app.agent = agentservice.MustNewClient("agent", downstream(agentAddr)...)
		agentHTTP.models = llmservice.MustNewClient("llm-gateway", downstream(llmAddr)...)
		app.agentHTTP = agentHTTP
	}

	lc := lifecycle.NewService(log, "buyer-gateway")
	lc.AddCheck("redis", func(ctx context.Context) error { return rdb.Ping(ctx).Err() })
	probe := &http.Server{Addr: probeAddr, Handler: lc.Probes()}
	go func() {
		if err := probe.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("探针端口异常", "err", err)
		}
	}()

	clientIP, err := trustedClientIP(trustedProxies)
	if err != nil {
		log.Error("配置错误", "err", err)
		os.Exit(1)
	}
	hz := server.Default(server.WithHostPorts(httpAddr))
	hz.Use(gatewayobserve.HertzRequest)
	hz.SetClientIPFunc(clientIP)
	registerRoutes(hz, app)
	registerStops(lc, func(ctx context.Context) error {
		cancelStreams()
		return hz.Shutdown(ctx)
	}, probe.Shutdown, func(context.Context) error {
		return errors.Join(eventRedis.Close(), closeRedis())
	})
	if internalAddr != "" {
		listener, err := net.Listen("tcp", internalAddr)
		if err != nil {
			log.Error("无法监听买家网关内网端口", "err", err)
			os.Exit(1)
		}
		internal := server.Default(server.WithListener(listener), server.WithMaxRequestBodySize(128<<10))
		internal.Use(gatewayobserve.InternalRequest)
		registerInternalRoutes(internal, app)
		lc.OnStop("internal-http", internal.Shutdown)
		go func() {
			if err := internal.Run(); err != nil {
				log.Error("买家网关内网端口异常", "err", err)
			}
		}()
	}
	go func() { _ = hz.Run() }()

	if err := lc.Wait(context.Background()); err != nil {
		log.Error("停机错误", "err", err)
	}
}

// registerStops 注册停机动作（与测试共用，保证测试验证的就是进程实际使用的顺序）。
// lifecycle 按注册逆序停止，实际顺序为 http → probe → redis：先等在途请求结束，
// 它们的会话检查与幂等保存仍要用 Redis；排空期间探针仍可应答（/readyz 已因摘流返回 503），Redis 最后关闭。
func registerStops(lc *lifecycle.App, stopHTTP, stopProbe, closeRedis func(context.Context) error) {
	lc.OnStop("redis", closeRedis)
	lc.OnStop("probe", stopProbe)
	lc.OnStop("http", stopHTTP)
}
