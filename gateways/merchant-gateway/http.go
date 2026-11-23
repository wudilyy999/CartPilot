package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/pkg/kerrors"
	"github.com/minio/minio-go/v7"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/agent/agentservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics/logisticsservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/shopcouponservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/notify/notifyservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement/settlementservice"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idempotency"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/ratelimit"
)

const routePrefix = "/api/merchant/v1"
const identityKey = "merchant.identity"

type gateway struct {
	media              *minio.Client
	imageBucket        string
	stockInsights      singleflight.Group
	agentReads         singleflight.Group
	dashboardReads     singleflight.Group
	agent              agentservice.Client
	agentModel         string
	agentWriteKey      string
	agentEffectsKey    string
	aftersale          aftersaleservice.Client
	orders             orderservice.Client
	logistics          logisticsservice.Client
	notify             notifyservice.Client
	settlement         settlementservice.Client
	inventory          inventoryservice.Client
	shopCoupons        shopcouponservice.Client
	shopMarketingKey   string
	merchantProductKey string
	statsKey           string
	catalog            productservice.Client
	products           productmanageservice.Client
	log                *slog.Logger
	merchant           merchantservice.Client
	redis              redis.Cmdable
	prefix             string
	signer             *auth.Signer
	verify             *auth.Verifier
	sessions           *auth.Sessions
	idem               *idempotency.Store
	box                *pii.Box
	limits             *ratelimit.Limiter
}

type identity struct {
	expires time.Time
	staff   int64
	shop    int64
	sid     string
	access  *merchant.StaffAccess
}

func current(c *app.RequestContext) identity {
	return c.Value(identityKey).(identity)
}

func (g *gateway) register(h *server.Hertz) {
	r := h.Group(routePrefix, func(ctx context.Context, c *app.RequestContext) {
		rid := hex.EncodeToString(randBytes(12))
		c.Response.Header.Set("X-Request-Id", rid)
		c.Response.Header.Set("Cache-Control", "no-store")
		c.Next(observe.WithRequestID(ctx, rid))
	})
	r.GET("/auth/captcha", g.public("captcha", 30, g.captcha))
	r.POST("/auth/sessions", g.public("login", 15, g.idempotent(g.loginSubject, g.login)))
	r.POST("/auth/activation", g.public("activation", 15, g.idempotent(g.loginSubject, g.activate)))
	r.POST("/auth/sessions/shop", g.require("", g.idempotent(sessionSubject, g.selectShop)))
	r.DELETE("/auth/sessions/current", g.require("@logout", g.idempotent(sessionSubject, g.logout)))
	r.GET("/me/staff", g.require("", g.meStaff))
	r.GET("/me", g.require("@shop", g.me))
	r.GET("/dashboard/today", g.require("dashboard.view", g.dashboardToday))
	r.GET("/dashboard/todos", g.require("dashboard.view", g.dashboardTodos))
	g.registerImages(r)
	g.registerOnboarding(r)
	g.registerShop(r)
	g.registerProducts(r)
	g.registerReviews(r)
	r.GET("/data/trends", g.require("data.view", g.shopTrends))
	r.GET("/data/product-ranking", g.require("data.view", g.shopRanking))
	g.registerInventory(r)
	g.registerFinance(r)
	if g.shopCoupons != nil {
		g.registerShopCoupon(r)
		g.registerShopFlash(r)
	}
	g.registerOrders(r)
	g.registerAftersale(r)
	g.registerMessages(r)
	g.registerAgent(r)
}

func (g *gateway) decode(ctx context.Context, c *app.RequestContext, out any) bool {
	if err := c.BindJSON(out); err != nil {
		g.fail(ctx, c, errs.Invalid("请求体格式不正确"))
		return false
	}
	return true
}

func (g *gateway) respond(ctx context.Context, c *app.RequestContext, status int, out any, err error) {
	if err != nil {
		g.fail(ctx, c, err)
	} else if status == http.StatusNoContent {
		c.Status(status)
	} else {
		c.JSON(status, out)
	}
}

func (g *gateway) fail(ctx context.Context, c *app.RequestContext, err error) {
	e, ok := errs.As(err)
	if !ok {
		if kerrors.IsTimeoutError(err) || errors.Is(err, context.DeadlineExceeded) {
			e = errs.OutcomeUnknown
			if c.IsGet() {
				e = errs.Degraded("merchant_read")
			}
		} else {
			e = errs.New(http.StatusInternalServerError, "INTERNAL", "服务暂时不可用")
		}
		// 不记录下游原始错误：其中可能包含账号、请求体、SQL 或 URL。
		g.log.ErrorContext(ctx, "商家网关请求失败", "code", e.Code, "type", fmt.Sprintf("%T", err), "route", c.FullPath())
	}
	c.Set("merchant.retryable", e.Retryable)
	out := map[string]any{"code": e.Code, "message": e.Message, "retryable": e.Retryable, "request_id": observe.RequestID(ctx)}
	if e.Details != nil {
		out["details"] = e.Details
	}
	c.JSON(e.Status, out)
}

// require 只信任验签后的店铺 ID；角色与权限每次从 merchant 重新读取。
// 空权限表示账号级，@shop 表示只检查在职关系，不要求具体业务权限。
func (g *gateway) require(permission string, next app.HandlerFunc) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		raw, ok := strings.CutPrefix(string(c.GetHeader("Authorization")), "Bearer ")
		if !ok {
			g.fail(ctx, c, errs.Unauthenticated)
			return
		}
		claims, err := g.verify.Verify(raw)
		if err != nil {
			g.fail(ctx, c, errs.Unauthenticated)
			return
		}
		who := identity{staff: claims.UserID(), sid: claims.SID, expires: claims.ExpiresAt.Time}
		if claims.Shop != "" {
			who.shop, err = parseID("shop_id", claims.Shop)
			if err != nil {
				g.fail(ctx, c, errs.Unauthenticated)
				return
			}
		}
		if permission != "@logout" {
			alive, err := g.sessions.Alive(ctx, who.staff, who.sid)
			if err != nil {
				g.fail(ctx, c, err)
				return
			}
			if !alive {
				g.fail(ctx, c, errs.Unauthenticated)
				return
			}
		}
		if permission != "" && permission != "@logout" {
			if who.shop == 0 {
				g.fail(ctx, c, errs.New(403, "SHOP_NOT_SELECTED", "请先选择要管理的店铺"))
				return
			}
			who.access, err = g.merchant.GetStaffAccess(ctx, &merchant.StaffShopReq{AccountId: who.staff, ShopId: who.shop})
			if err != nil {
				g.fail(ctx, c, err)
				return
			}
			allowed := permission == "@shop"
			for _, p := range strings.Split(permission, "|") {
				allowed = allowed || slices.Contains(who.access.GetPermissions(), p)
			}
			if permission == "products.off_shelf" {
				allowed = slices.Contains(who.access.GetPermissions(), "products.edit") ||
					(who.access.GetShop().GetStatus() == "frozen" &&
						(who.access.GetRole() == "owner" || who.access.GetRole() == "operator"))
			}
			if !allowed {
				role := who.access.GetRole()
				frozenWrite := (permission == "products.edit" && (role == "owner" || role == "operator")) ||
					(permission == "finance.withdraw" && (role == "owner" || role == "finance"))
				if who.access.GetShop().GetStatus() == "frozen" && frozenWrite {
					g.fail(ctx, c, errs.Business("SHOP_FROZEN", "店铺已被冻结"))
				} else {
					g.fail(ctx, c, errs.PermissionDenied.With("permission", permission))
				}
				return
			}
		}
		c.Set(identityKey, who)
		next(observe.WithUserID(ctx, who.staff), c)
	}
}

func staffSubject(c *app.RequestContext) string {
	who := current(c)
	return "merchant:" + id(who.staff) + ":" + id(who.shop)
}

func sessionSubject(c *app.RequestContext) string {
	return staffSubject(c) + ":" + current(c).sid
}

func (g *gateway) loginSubject(c *app.RequestContext) string {
	var in struct {
		Account string `json:"account"`
		Phone   string `json:"phone"`
	}
	if err := c.BindJSON(&in); err != nil {
		return "merchant:public:invalid:" + c.ClientIP()
	}
	return "merchant:public:" + hex.EncodeToString(g.box.Digest(c.ClientIP()+"|"+in.Account+"|"+in.Phone))
}

func (g *gateway) public(group string, count int, next app.HandlerFunc) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		d, err := g.limits.SlidingWindow(ctx, group+":"+c.ClientIP(), time.Minute, count)
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		if !d.Allowed {
			c.Response.Header.Set("Retry-After", id(int64(d.RetryAfter.Seconds())+1))
			g.fail(ctx, c, errs.RateLimited)
			return
		}
		next(ctx, c)
	}
}

func validateIdempotencyKey(key string) error {
	if key == "" {
		return errs.MissingIdempotency
	}
	if len(key) > 64 || strings.IndexFunc(key, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) >= 0 {
		return errs.InvalidField("Idempotency-Key", "请求号格式不正确")
	}
	return nil
}

// Redis 只存加密响应及带密钥的指纹；密码、令牌、激活码和联系方式不能以明文进入幂等记录。
func (g *gateway) idempotent(subject func(*app.RequestContext) string, next app.HandlerFunc, inFlight ...app.HandlerFunc) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		key := string(c.GetHeader("Idempotency-Key"))
		if err := validateIdempotencyKey(key); err != nil {
			g.fail(ctx, c, err)
			return
		}
		body, err := c.Body()
		if err != nil {
			g.fail(ctx, c, errs.Invalid("请求体无法读取"))
			return
		}
		sub := subject(c)
		var fingerprint string
		if c.FullPath() == routePrefix+"/uploads/content/:key" {
			fingerprint = imageUploadFingerprint(c, body)
			c.Set("merchant.imageFingerprint", fingerprint)
		} else {
			fingerprint = idempotency.Fingerprint(string(c.Method()), string(c.Request.URI().RequestURI()), body)
		}
		fp := hex.EncodeToString(g.box.Digest(fingerprint))
		token, replay, err := g.idem.Begin(ctx, sub, key, fp)
		switch {
		case errors.Is(err, idempotency.ErrInFlight):
			if len(inFlight) > 0 {
				inFlight[0](ctx, c)
			} else {
				g.fail(ctx, c, errs.IdempotencyInFlight)
			}
			return
		case errors.Is(err, idempotency.ErrReused):
			g.fail(ctx, c, errs.IdempotencyReused)
			return
		case err != nil:
			g.fail(ctx, c, err)
			return
		}
		aad := "merchant.idem:" + sub + ":" + key + ":" + fp
		c.Set("merchant.commit", func(data []byte) error {
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			stored, err := g.idem.Commit(saveCtx, sub, key, fp, token, g.box.Seal(string(data), aad))
			if err != nil || !stored {
				c.Set("merchant.committed", "pending")
				return errs.OutcomeUnknown
			}
			c.Set("merchant.committed", string(data))
			return nil
		})
		if replay != nil {
			out, err := g.box.Open(replay.Body, aad)
			if err != nil {
				g.fail(ctx, c, err)
				return
			}
			if replay.Committed {
				c.Set("merchant.committed", out)
			} else if replay.Status == http.StatusNoContent {
				c.Status(http.StatusNoContent)
			} else if replay.Status >= 400 {
				var payload map[string]json.RawMessage
				if err := json.Unmarshal([]byte(out), &payload); err != nil {
					g.fail(ctx, c, err)
					return
				}
				payload["request_id"], _ = json.Marshal(observe.RequestID(ctx))
				c.JSON(replay.Status, payload)
			} else {
				c.Data(replay.Status, "application/json", []byte(out))
			}
			if !replay.Committed {
				return
			}
		}
		next(ctx, c)
		status := c.Response.StatusCode()
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		switch {
		case status >= 200 && status < 500 && !c.GetBool("merchant.retryable"):
			sealed := g.box.Seal(string(c.Response.Body()), aad)
			stored, err := g.idem.Complete(saveCtx, sub, key, fp, token, idempotency.Response{Status: status, Body: sealed})
			if err != nil || !stored {
				g.log.ErrorContext(ctx, "保存商家幂等结果失败", "route", c.FullPath())
			}
		case status != http.StatusGatewayTimeout && c.GetString("merchant.committed") == "":
			if err := g.idem.Abandon(saveCtx, sub, key, fp, token); err != nil {
				g.log.ErrorContext(ctx, "释放商家幂等键失败", "route", c.FullPath())
			}
		}
	}
}

func id(n int64) string { return strconv.FormatInt(n, 10) }

func parseID(field, value string) (int64, error) {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return 0, errs.InvalidField(field, "必须是有效的 ID")
	}
	return n, nil
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func randomID() string { return base64.RawURLEncoding.EncodeToString(randBytes(24)) }

func trustedClientIP(cidrs []string) (app.ClientIP, error) {
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, raw := range cidrs {
		_, network, err := net.ParseCIDR(strings.TrimSpace(raw))
		if err != nil {
			return nil, err
		}
		nets = append(nets, network)
	}
	return app.ClientIPWithOption(app.ClientIPOptions{RemoteIPHeaders: []string{"X-Forwarded-For", "X-Real-IP"}, TrustedCIDRs: nets}), nil
}
