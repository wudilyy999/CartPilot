package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/pkg/kerrors"
	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/agent/agentservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/cart/cartservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics/logisticsservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/marketingservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/notify/notifyservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment/paymentservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/search/searchservice"
	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/api/gen/user/userservice"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idempotency"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/ratelimit"
)

const routePrefix = "/api/buyer/v1"

type appState struct {
	log         *slog.Logger
	users       userservice.Client
	products    productservice.Client
	merchants   merchantservice.Client
	searchIndex searchservice.Client
	carts       cartservice.Client
	stocks      inventoryservice.Client
	notices     notifyservice.Client
	orders      orderservice.Client
	payments    paymentservice.Client
	shipments   logisticsservice.Client
	rdb         redis.Cmdable
	prefix      string
	sessions    *auth.Sessions
	verify      *auth.Verifier
	idem        *idempotency.Store
	limits      *ratelimit.Limiter

	aftersales     aftersaleservice.Client
	promos         marketingservice.Client
	flash          flashCache
	captcha        captchaVerifier
	agent          agentservice.Client
	agentHTTP      agentHTTPConfig
	paymockKey     []byte
	buyerItemKey   string
	buyerReviewKey string
	buyerVisitKey  string
	eventsRDB      redis.Cmdable
	eventLimit     int32
	eventCount     atomic.Int32
	streamCtx      context.Context
}

func newApp(log *slog.Logger, rdb redis.Cmdable, prefix string, verifier *auth.Verifier, users userservice.Client, products productservice.Client) *appState {
	return &appState{
		log:       log,
		users:     users,
		products:  products,
		rdb:       rdb,
		prefix:    prefix,
		sessions:  auth.NewSessions(rdb, prefix, auth.Buyer),
		verify:    verifier,
		idem:      idempotency.New(rdb, prefix),
		limits:    ratelimit.New(rdb, prefix),
		streamCtx: context.Background(),
	}
}

// 请求上下文中的身份：由鉴权中间件写入，handler 读取。
type identity struct {
	uid int64
	sid string
}

const identityKey = "buyerIdentity"

// retryableKey 由 fail 写入：本次响应是可重试错误，幂等层不缓存它，同键重试会重新执行。
const retryableKey = "retryableFailure"

// committedKey 由写接口在写入已提交、响应没生成时写入（值为重新生成响应所需的数据）：幂等层标记已提交，不释放键。
// 只有经 cartWrite 包裹的接口可以写它，重放时由 cartWrite 跳过写入。
// replayKey 由幂等层在同键重放已提交的请求时写入（值为当时保存的数据）：处理函数只重新生成响应，不能再执行写入。
const (
	committedKey = "committedWrite"
	replayKey    = "replayCommitted"
)

func current(c *app.RequestContext) identity {
	return c.Value(identityKey).(identity)
}

// ---------- 响应 DTO：JSON 中 ID 为字符串，时间为 UTC 毫秒数字 ----------

type profile struct {
	ID          string `json:"id"`
	Nickname    string `json:"nickname"`
	PhoneMasked string `json:"phone_masked"`
	MemberSince int64  `json:"member_since"`
}

func toProfile(p *user.Profile) profile {
	return profile{ID: strconv.FormatInt(p.GetId(), 10), Nickname: p.GetNickname(), PhoneMasked: p.GetPhoneMasked(), MemberSince: p.GetMemberSinceMs()}
}

type tokenPair struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int32  `json:"expires_in"`
}

func toTokenPair(t *user.TokenPair) tokenPair {
	return tokenPair{AccessToken: t.GetAccessToken(), RefreshToken: t.GetRefreshToken(), ExpiresIn: t.GetExpiresIn()}
}

type sessionView struct {
	ID           string `json:"id"`
	Device       string `json:"device"`
	Location     string `json:"location"`
	LastActiveAt int64  `json:"last_active_at"`
	Current      bool   `json:"current"`
}

type addressView struct {
	ID          string `json:"id"`
	Receiver    string `json:"receiver"`
	PhoneMasked string `json:"phone_masked"`
	Region      string `json:"region"`
	Detail      string `json:"detail"`
	IsDefault   bool   `json:"is_default"`
}

func toAddress(a *user.Address) addressView {
	return addressView{
		ID: strconv.FormatInt(a.GetId(), 10), Receiver: a.GetReceiver(), PhoneMasked: a.GetPhoneMasked(),
		Region: a.GetRegion(), Detail: a.GetDetail(), IsDefault: a.GetIsDefault(),
	}
}

// ---------- 请求 DTO ----------

type smsCodeInput struct {
	Phone        string `json:"phone"`
	Scene        string `json:"scene"`
	CaptchaToken string `json:"captcha_token"`
}

type loginInput struct {
	Phone        string `json:"phone"`
	SMSCode      string `json:"sms_code"`
	Password     string `json:"password"`
	DeviceName   string `json:"device_name"`
	CaptchaToken string `json:"captcha_token"`
	Scene        string `json:"scene"`
}

type resetInput struct {
	Phone       string `json:"phone"`
	SMSCode     string `json:"sms_code"`
	NewPassword string `json:"new_password"`
}

type refreshInput struct {
	RefreshToken string `json:"refresh_token"`
}

type passwordInput struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

type phoneInput struct {
	Phone   string `json:"phone"`
	SMSCode string `json:"sms_code"`
}

type addressInput struct {
	Receiver  string `json:"receiver"`
	Phone     string `json:"phone"`
	Region    string `json:"region"`
	Detail    string `json:"detail"`
	IsDefault bool   `json:"is_default"`
}

// ---------- 中间件 ----------

// requestContext 注入 request_id、访问日志，且不吞 panic（Hertz 默认 recovery 不接管时用 500）。
func (a *appState) requestContext(next app.HandlerFunc) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		rid := string(c.GetHeader("X-Request-Id"))
		if rid == "" {
			b := make([]byte, 12)
			_, _ = rand.Read(b)
			rid = hex.EncodeToString(b)
		}
		c.Response.Header.Set("X-Request-Id", rid)
		reqCtx := observe.WithRequestID(ctx, rid)
		start := time.Now()
		next(reqCtx, c)
		a.log.InfoContext(reqCtx, "access",
			"method", string(c.Method()), "path", string(c.Path()), "status", c.Response.StatusCode(), "took_ms", time.Since(start).Milliseconds())
	}
}

// requireAuth 作为路由中间件使用。
func (a *appState) requireAuth(next app.HandlerFunc) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		header := string(c.GetHeader("Authorization"))
		raw, ok := strings.CutPrefix(header, "Bearer ")
		if !ok || raw == "" {
			a.fail(ctx, c, errs.Unauthenticated)
			return
		}
		claims, err := a.verify.Verify(raw)
		if err != nil {
			a.fail(ctx, c, errs.Unauthenticated)
			return
		}
		uid := claims.UserID()
		alive, err := a.sessions.Alive(ctx, uid, claims.SID)
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		if !alive {
			a.fail(ctx, c, errs.Unauthenticated)
			return
		}
		reqCtx := observe.WithUserID(ctx, uid)
		c.Set(identityKey, identity{uid: uid, sid: claims.SID})
		next(reqCtx, c)
	}
}

// trustedClientIP 只在直连对端属于可信代理网段时才采信 X-Forwarded-For / X-Real-IP，
// 否则使用 TCP 对端地址，防止客户端伪造转发头绕过按 IP 限流与幂等主体。
func trustedClientIP(cidrs []string) (app.ClientIP, error) {
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, raw := range cidrs {
		_, network, err := net.ParseCIDR(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("buyer-gateway: 可信代理网段 %q 不合法: %w", raw, err)
		}
		nets = append(nets, network)
	}
	return app.ClientIPWithOption(app.ClientIPOptions{RemoteIPHeaders: []string{"X-Forwarded-For", "X-Real-IP"}, TrustedCIDRs: nets}), nil
}

// ipOf 取客户端 IP，用于限流与下游审计。
func ipOf(c *app.RequestContext) string {
	host, _, err := net.SplitHostPort(c.ClientIP())
	if err == nil {
		return host
	}
	return c.ClientIP()
}

// publicLimit 对公开接口按 IP 滑动窗口限流。
func (a *appState) publicLimit(ctx context.Context, c *app.RequestContext, group string, window time.Duration, limit int) bool {
	d, err := a.limits.BuyerPublicWindow(ctx, group, ipOf(c), window, limit)
	if err != nil {
		a.fail(ctx, c, err)
		return false
	}
	if !d.Allowed {
		c.Response.Header.Set("Retry-After", strconv.FormatInt(int64(d.RetryAfter.Seconds())+1, 10))
		a.fail(ctx, c, errs.RateLimited)
		return false
	}
	return true
}

// withIdempotency 包裹非安全方法：Begin 占用，确定性的 2xx/4xx Complete，可重试错误与其他 5xx Abandon；
// 504 结果未知时保留处理中记录直到 InFlightTTL 过期，期间同键重试得到 409，避免换个时机重复执行。
// 处理函数写入 committedKey 时（写入已提交、响应没生成）改为 Commit：同键重试带着 replayKey 进入处理函数，只重新生成响应。
// subject 由调用方传入（公开接口用客户端 IP，受保护接口用用户 ID）。
func (a *appState) withIdempotency(subject func(*app.RequestContext) string, handle app.HandlerFunc) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		key := string(c.GetHeader("Idempotency-Key"))
		if key == "" {
			a.fail(ctx, c, errs.MissingIdempotency)
			return
		}
		body, err := c.Body()
		if err != nil {
			a.fail(ctx, c, errs.Invalid("请求体无法读取"))
			return
		}
		fp := idempotency.Fingerprint(string(c.Method()), string(c.Path()), body)
		sub := subject(c)
		token, cached, err := a.idem.Begin(ctx, sub, key, fp)
		if err != nil {
			switch {
			case errors.Is(err, idempotency.ErrInFlight):
				a.fail(ctx, c, errs.IdempotencyInFlight)
			case errors.Is(err, idempotency.ErrReused):
				a.fail(ctx, c, errs.IdempotencyReused)
			default:
				a.fail(ctx, c, err)
			}
			return
		}
		if cached != nil && !cached.Committed {
			c.Data(cached.Status, "application/json", cached.Body)
			return
		}
		if cached != nil {
			c.Set(replayKey, string(cached.Body))
		}
		handle(ctx, c)
		if data, ok := c.Get(committedKey); ok {
			// 业务写入已生效，即使等视图期间原请求取消，也要尝试保存已提交标记。
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			if stored, err := a.idem.Commit(saveCtx, sub, key, fp, token, []byte(data.(string))); err != nil {
				a.log.ErrorContext(ctx, "标记幂等已提交失败", "err", err)
			} else if !stored && cached == nil {
				a.log.ErrorContext(ctx, "幂等占用已失效，未保存已提交标记")
			}
			return
		}
		status := c.Response.StatusCode()
		if status >= 200 && status < 500 && !c.GetBool(retryableKey) {
			bodyCopy := append([]byte(nil), c.Response.Body()...)
			if _, err := a.idem.Complete(ctx, sub, key, fp, token, idempotency.Response{Status: status, Body: bodyCopy}); err != nil {
				a.log.ErrorContext(ctx, "保存幂等结果失败", "err", err)
			}
			return
		}
		if status == http.StatusGatewayTimeout {
			return
		}
		if err := a.idem.Abandon(ctx, sub, key, fp, token); err != nil {
			a.log.ErrorContext(ctx, "释放幂等键失败", "err", err)
		}
	}
}

func ipSubject(c *app.RequestContext) string { return ipOf(c) }

func userSubject(c *app.RequestContext) string {
	return strconv.FormatInt(current(c).uid, 10)
}

// ---------- 路由注册 ----------

func registerRoutes(hz *server.Hertz, a *appState) {
	v1 := hz.Group(routePrefix)
	// 非安全方法统一幂等：公开接口按 IP，受保护接口按用户。
	pub := func(h app.HandlerFunc) app.HandlerFunc { return a.withIdempotency(ipSubject, h) }
	authd := func(h app.HandlerFunc) app.HandlerFunc {
		return a.requireAuth(a.withIdempotency(userSubject, h))
	}
	// 公开接口：短信、登录、重置。
	v1.POST("/auth/sms-codes", a.requestContext(pub(a.sendSMSCode)))
	v1.POST("/auth/sessions", a.requestContext(pub(a.login)))
	v1.POST("/auth/password-resets", a.requestContext(pub(a.resetPassword)))
	v1.POST("/auth/sessions/refresh", a.requestContext(pub(a.refresh)))

	v1.DELETE("/auth/sessions/current", a.requestContext(authd(a.logout)))
	v1.PUT("/me/password", a.requestContext(authd(a.changePassword)))
	v1.PUT("/me/phone", a.requestContext(authd(a.changePhone)))
	v1.POST("/me/addresses", a.requestContext(authd(a.saveAddress)))
	v1.PUT("/me/addresses/:id", a.requestContext(authd(a.updateAddress)))
	v1.DELETE("/me/addresses/:id", a.requestContext(authd(a.deleteAddress)))
	v1.DELETE("/me/sessions/:sid", a.requestContext(authd(a.revokeSession)))

	// 安全方法只需鉴权，不需要幂等。
	protected := a.requireAuth
	a.registerAgentRoutes(v1, authd)
	v1.GET("/messages", a.requestContext(protected(a.listMessages)))
	v1.GET("/events", a.requestContext(protected(a.buyerEvents)))
	v1.POST("/messages/read", a.requestContext(authd(a.readMessages)))
	v1.GET("/cart", a.requestContext(protected(a.getCart)))
	v1.POST("/cart/items", a.requestContext(authd(a.addCartItem)))
	// 以下写接口返回整车视图：写入后读视图失败时，同键重试只重新读视图。
	v1.PATCH("/cart/items/:id", a.requestContext(authd(a.cartWrite(a.patchCartItem))))
	v1.DELETE("/cart/items", a.requestContext(authd(a.cartWrite(a.removeCartItems))))
	v1.POST("/cart/select", a.requestContext(authd(a.cartWrite(a.selectCartItems))))
	v1.DELETE("/cart/invalid", a.requestContext(authd(a.cartWrite(a.clearInvalidCart))))
	v1.GET("/cart/count", a.requestContext(protected(a.cartCount)))
	// 结算、下单、支付与订单（docs/platform/04 §6-8）。下单的网关幂等键同时作为 order 的请求号。
	v1.POST("/checkout/sessions", a.requestContext(authd(a.createCheckout)))
	v1.GET("/checkout/sessions/:id", a.requestContext(protected(a.getCheckout)))
	v1.PATCH("/checkout/sessions/:id", a.requestContext(authd(a.patchCheckout)))
	v1.POST("/orders", a.requestContext(authd(a.placeOrder)))
	v1.GET("/orders/by-request/:key", a.requestContext(protected(a.orderByRequest)))
	v1.GET("/trades/:no/cashier", a.requestContext(protected(a.cashier)))
	v1.POST("/trades/:no/payments", a.requestContext(authd(a.createPayment)))
	v1.GET("/trades/:no/payment-status", a.requestContext(protected(a.paymentStatus)))
	v1.GET("/orders", a.requestContext(protected(a.listOrders)))
	v1.GET("/orders/:no", a.requestContext(protected(a.getOrder)))
	v1.GET("/orders/:no/tracking", a.requestContext(protected(a.orderTracking)))
	v1.POST("/orders/:no/cancel", a.requestContext(authd(a.cancelOrder)))
	v1.POST("/orders/:no/remind-ship", a.requestContext(authd(a.remindShip)))
	v1.POST("/orders/:no/confirm-receipt", a.requestContext(authd(a.confirmReceipt)))
	v1.POST("/orders/:no/rebuy", a.requestContext(authd(a.rebuy)))
	v1.DELETE("/orders/:no", a.requestContext(authd(a.deleteOrder)))
	// 售后（docs/platform/04 §10）。
	v1.GET("/aftersale/eligibility", a.requestContext(protected(a.aftersaleEligibility)))
	v1.POST("/aftersales", a.requestContext(authd(a.createAftersale)))
	v1.GET("/aftersales", a.requestContext(protected(a.listAftersales)))
	v1.GET("/aftersales/:no", a.requestContext(protected(a.getAftersale)))
	v1.POST("/aftersales/:no/return-shipment", a.requestContext(authd(a.shipAftersaleReturn)))
	v1.POST("/aftersales/:no/cancel", a.requestContext(authd(a.cancelAftersale)))
	v1.POST("/aftersales/:no/escalate", a.requestContext(authd(a.escalateAftersale)))
	// 营销：券、价格试算、到货提醒（docs/platform/04 §4、B-PROD-05）。
	v1.POST("/coupons/:id/claims", a.requestContext(authd(a.claimCoupon)))
	v1.GET("/me/coupons", a.requestContext(protected(a.myCoupons)))
	v1.POST("/pricing/quote", a.requestContext(authd(a.quotePrice)))
	v1.PUT("/me/restock-alerts/:sku", a.requestContext(authd(a.subscribeRestock)))
	// 秒杀（docs/platform/04 §9、08 §4）：预约号含活动商品 ID，查询只返回本人的。
	v1.POST("/flash-sales/:id/tokens", a.requestContext(authd(a.issueFlashToken)))
	v1.POST("/flash-sales/:id/orders", a.requestContext(authd(a.submitFlash)))
	v1.GET("/flash-sales/reservations/:id", a.requestContext(protected(a.flashReservation)))
	v1.GET("/me/sessions", a.requestContext(protected(a.listSessions)))
	v1.GET("/me/addresses", a.requestContext(protected(a.listAddresses)))
	v1.GET("/me/profile", a.requestContext(protected(a.getProfile)))
	v1.GET("/me/overview", a.requestContext(protected(a.overview)))
	v1.GET("/reviews/eligibility", a.requestContext(protected(a.reviewEligibility)))
	// 商品库按规范化后的评价数据持久判重，不能用通用的原始 JSON 摘要覆盖重放语义。
	v1.POST("/reviews", a.requestContext(protected(a.submitReview)))

	// 商品目录公开接口：携带有效令牌时识别登录用户，未登录按匿名访问。
	open := a.withViewer
	v1.POST("/products/:id/views", a.requestContext(open(a.recordProductVisit)))
	v1.GET("/home", a.requestContext(open(a.home)))
	v1.GET("/home/feed", a.requestContext(open(a.homeFeed)))
	v1.GET("/categories", a.requestContext(open(a.categories)))
	v1.GET("/search", a.requestContext(open(a.search)))
	v1.GET("/search/suggest", a.requestContext(open(a.searchSuggest)))
	v1.GET("/search/hot", a.requestContext(open(a.searchHot)))
	v1.GET("/products/:id", a.requestContext(open(a.getProduct)))
	v1.GET("/products/:id/reviews", a.requestContext(open(a.listReviews)))
	v1.POST("/products/compare", a.requestContext(pub(a.compareProducts)))
	v1.GET("/shops/:id", a.requestContext(open(a.getShop)))
	v1.GET("/shops/:id/products", a.requestContext(open(a.listShopProducts)))
	v1.GET("/coupons/available", a.requestContext(open(a.availableCoupons)))
	v1.GET("/coupons/center", a.requestContext(open(a.couponCenter)))
	v1.GET("/flash-sales", a.requestContext(open(a.listFlashSales)))

	// 收藏、足迹与关注店铺。
	v1.PUT("/me/favorites/:id", a.requestContext(authd(a.addFavorite)))
	v1.DELETE("/me/favorites/:id", a.requestContext(authd(a.removeFavorite)))
	v1.GET("/me/favorites", a.requestContext(protected(a.listFavorites)))
	v1.GET("/me/history", a.requestContext(protected(a.listHistory)))
	v1.DELETE("/me/history", a.requestContext(authd(a.clearHistory)))
	v1.PUT("/me/followed-shops/:id", a.requestContext(authd(a.followShop)))
	v1.DELETE("/me/followed-shops/:id", a.requestContext(authd(a.unfollowShop)))
}

// ---------- 通用辅助 ----------

// fail 输出统一错误体（docs/platform/03 §4）：下游超时映射 504 OUTCOME_UNKNOWN，未识别错误为 500 并记日志。
func (a *appState) fail(ctx context.Context, c *app.RequestContext, err error) {
	var e *errs.Error
	switch {
	case errors.As(err, &e):
	case kerrors.IsTimeoutError(err) || errors.Is(err, context.DeadlineExceeded):
		e = errs.OutcomeUnknown
		a.log.WarnContext(ctx, "下游超时，结果未知", "err", err)
	default:
		e = &errs.Error{Status: http.StatusInternalServerError, Code: "INTERNAL", Message: "服务暂时不可用"}
		a.log.ErrorContext(ctx, "网关内部错误", "err", err)
	}
	body := map[string]any{
		"code": e.Code, "message": e.Message, "request_id": observe.RequestID(ctx), "details": e.Details, "retryable": e.Retryable,
	}
	if e.Details == nil {
		delete(body, "details")
	}
	if e.Retryable {
		c.Set(retryableKey, true)
	}
	c.JSON(e.Status, body)
}

func decode(c *app.RequestContext, out any) bool {
	return c.BindJSON(out) == nil
}
