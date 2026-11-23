package main

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// 秒杀会场的进程内缓存（docs/platform/04 B-FS-01：静态部分网关缓存 5 秒，余量允许秒级延迟）。
// 回源失败时 1 秒内不再回源；已有会场在 1 分钟内继续沿用，超过才报不可用。
const (
	flashBoardTTL   = 5 * time.Second
	flashRetryAfter = time.Second
	flashStaleMax   = time.Minute
)

// flashSessionZone 场次名按北京时间显示，如“20:00 场”。
var flashSessionZone = time.FixedZone("CST", 8*3600)

// 秒杀入口限流（docs/platform/08 §4.1）：同一用户取资格每秒 2 次、突发 5 次；同一活动商品全网每秒放行 2000 次。
const (
	flashUserRate   = 2
	flashUserBurst  = 5
	flashHotRate    = 2000
	flashHotBurst   = 2000
	flashReserveQty = 1
)

// flashErrors 把营销服务的秒杀拒绝原因换成前端合同的错误码与说法。
var flashErrors = map[string]*errs.Error{
	"SESSION_ENDED":          errs.Business("FLASH_ENDED", "本场已经结束"),
	"SOLD_OUT":               errs.Business("SOLD_OUT", "已经抢光了"),
	"LIMIT_REACHED":          errs.Business("FLASH_LIMIT_REACHED", "你已经抢到限购件数了"),
	"INVALID_TOKEN":          errs.Business("FLASH_TOKEN_INVALID", "抢购资格已失效，请重新点击抢购"),
	"FROZEN":                 errs.Business("FLASH_PAUSED", "活动暂停中，请稍后再试"),
	"TOKEN_ADDRESS_CONFLICT": errs.Business("FLASH_ADDRESS_CHANGED", "收货地址变了，请 30 秒后重新抢购"),
}

// flashReasons 预约落库时被拒的原因（名额已退回）。
var flashReasons = map[string]string{
	"STOCK_GATE":     "名额已抢完，没有抢到",
	"LIMIT_GATE":     "已达到每人限购件数",
	"SESSION_CLOSED": "本场已经结束，名额已退回",
	// 下单阶段被拒（order 消费 flashsale.reserved 时）。
	"ITEM_UNAVAILABLE":    "商品已下架，名额已退回",
	"ADDRESS_UNAVAILABLE": "收货地址已删除，名额已退回",
	"STOCK_POOL":          "名额已抢完，没有抢到",
}

type flashItemView struct {
	ActivitySkuID   string                `json:"activity_sku_id"`
	ProductID       string                `json:"product_id"`
	Title           string                `json:"title"`
	Image           string                `json:"image"`
	FlashPriceCents int64                 `json:"flash_price_cents"`
	PriceCents      int64                 `json:"price_cents"`
	Total           int32                 `json:"total"`
	SoldRatio       float64               `json:"sold_ratio"`
	PerUserLimit    int32                 `json:"per_user_limit"`
	SoldOut         bool                  `json:"sold_out"`
	MyReservation   *flashReservationView `json:"my_reservation,omitempty"`
}

type flashSessionView struct {
	ID         string          `json:"id"`
	Title      string          `json:"title"`
	StartsAt   string          `json:"starts_at"`
	EndsAt     string          `json:"ends_at"`
	Status     string          `json:"status"`
	Items      []flashItemView `json:"items"`
	ServerTime string          `json:"server_time"`
}

type flashReservationView struct {
	ReservationID string  `json:"reservation_id"`
	Status        string  `json:"status"`
	TradeNo       *string `json:"trade_no,omitempty"`
	Reason        *string `json:"reason,omitempty"`
}

type flashInfoView struct {
	SessionID       string  `json:"session_id"`
	FlashPriceCents int64   `json:"flash_price_cents"`
	EndsAt          string  `json:"ends_at"`
	SoldRatio       float64 `json:"sold_ratio"`
}

// flashBoard 是场次与活动商品的公共部分（不含个人预约），所有买家共用一份缓存。
type flashBoard struct {
	sessions []flashBoardSession
	at       time.Time
}

type flashBoardSession struct {
	id             int64
	startMs, endMs int64
	items          []flashBoardItem
}

type flashBoardItem struct {
	activityID int64
	skuID      int64
	view       flashItemView
}

// flashCache 进程内缓存会场；过期后同一实例只有一个回源调用，并发请求共享它的结果（含失败），
// 回源与发起请求的连接断开无关，避免一个客户端断开让同时等待的请求一起失败。
type flashCache struct {
	board   atomic.Pointer[flashBoard]
	failure atomic.Pointer[flashFailure]
	loader  singleflight.Group
}

// flashFailure 最近一次回源失败，用于短时负缓存。
type flashFailure struct {
	err error
	at  time.Time
}

// flashBoard 只服务会场展示（列表、首页、商品详情）；抢购写路径不依赖它。
func (a *appState) flashBoard(ctx context.Context) (*flashBoard, error) {
	stale := a.flash.board.Load()
	if stale != nil && time.Since(stale.at) < flashBoardTTL {
		return stale, nil
	}
	if stale != nil && time.Since(stale.at) >= flashStaleMax {
		stale = nil
	}
	if f := a.flash.failure.Load(); f != nil && time.Since(f.at) < flashRetryAfter {
		if stale != nil {
			return stale, nil
		}
		return nil, f.err
	}
	v, err, _ := a.flash.loader.Do("board", func() (any, error) {
		b, err := a.loadFlashBoard(context.WithoutCancel(ctx))
		if err != nil {
			a.flash.failure.Store(&flashFailure{err: err, at: time.Now()})
			return nil, err
		}
		a.flash.failure.Store(nil)
		a.flash.board.Store(b)
		return b, nil
	})
	if err != nil && stale != nil {
		a.log.WarnContext(ctx, "秒杀会场回源失败，沿用旧会场", "err", err, "age", time.Since(stale.at))
		return stale, nil
	}
	if err != nil {
		return nil, err
	}
	return v.(*flashBoard), nil
}

// loadFlashBoard 取未结束的场次、每场的活动商品与商品快照；已下架的商品不进会场。
func (a *appState) loadFlashBoard(ctx context.Context) (*flashBoard, error) {
	sessions, err := a.promos.ListFlashSessions(ctx, &marketing.Empty{})
	if err != nil {
		return nil, err
	}
	activities := make([][]*marketing.FlashActivity, len(sessions.GetItems()))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(cartFanout)
	for i, s := range sessions.GetItems() {
		group.Go(func() error {
			resp, err := a.promos.ListFlashActivities(groupCtx, &marketing.ByIdReq{Id: s.GetId()})
			if err != nil {
				return err
			}
			activities[i] = resp.Items
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	skuIDs := map[int64]bool{}
	for _, list := range activities {
		for _, act := range list {
			skuIDs[act.GetInput().GetSkuId()] = true
		}
	}
	snapshots := map[int64]*product.SkuSnapshot{}
	ids := make([]int64, 0, len(skuIDs))
	for id := range skuIDs {
		ids = append(ids, id)
	}
	for start := 0; start < len(ids); start += 100 {
		resp, err := a.products.GetSkus(ctx, &product.GetSkusReq{SkuIds: ids[start:min(start+100, len(ids))]})
		if err != nil {
			return nil, err
		}
		for _, sk := range resp.GetItems() {
			snapshots[sk.GetSkuId()] = sk
		}
	}
	board := &flashBoard{at: time.Now()}
	for i, s := range sessions.GetItems() {
		bs := flashBoardSession{id: s.GetId(), startMs: s.GetInput().GetStartAtMs(), endMs: s.GetInput().GetEndAtMs()}
		for _, act := range activities[i] {
			sk := snapshots[act.GetInput().GetSkuId()]
			if sk == nil {
				continue
			}
			sold := 0.0
			if act.GetBudget() > 0 {
				sold = 1 - float64(max(act.GetRemaining(), 0))/float64(act.GetBudget())
			}
			bs.items = append(bs.items, flashBoardItem{activityID: act.GetId(), skuID: sk.GetSkuId(), view: flashItemView{
				ActivitySkuID: idString(act.GetId()), ProductID: idString(sk.GetSpuId()), Title: sk.GetTitle(), Image: sk.GetImage(),
				FlashPriceCents: act.GetInput().GetFlashPriceCents(), PriceCents: sk.GetPriceCents(), Total: act.GetInput().GetTotal(),
				SoldRatio: float64(int(sold*100)) / 100, PerUserLimit: act.GetInput().GetPerUserLimit(),
				SoldOut: act.GetRemaining() <= 0,
			}})
		}
		board.sessions = append(board.sessions, bs)
	}
	return board, nil
}

func flashStatus(startMs, endMs, now int64) string {
	switch {
	case now < startMs:
		return "upcoming"
	case now < endMs:
		return "live"
	}
	return "ended"
}

// toFlashReservation 对外只有 queued / created / failed：已付款仍是抢到了，关单与回补中的都算失败（名额已退回）。
func toFlashReservation(activityID int64, r *marketing.FlashReservation) *flashReservationView {
	view := &flashReservationView{ReservationID: idString(activityID) + "-" + r.GetReservationId()}
	switch r.GetStatus() {
	case "queued":
		view.Status = "queued"
	case "created", "paid":
		trade := r.GetTradeNo()
		view.Status, view.TradeNo = "created", &trade
	case "closed":
		reason := "超时未付款，订单已关闭"
		view.Status, view.Reason = "failed", &reason
	default:
		reason := flashReasons[r.GetReason()]
		if reason == "" {
			reason = "没有抢到，名额已退回"
		}
		view.Status, view.Reason = "failed", &reason
	}
	return view
}

// flashSessionViews 会场公共部分加上当前买家的预约，按服务器时间算场次状态。
func flashSessionViews(board *flashBoard, mine map[int64]*flashReservationView, now int64) []flashSessionView {
	serverTime := isoTime(now)
	sessions := make([]flashSessionView, 0, len(board.sessions))
	for _, s := range board.sessions {
		view := flashSessionView{
			ID: idString(s.id), Title: time.UnixMilli(s.startMs).In(flashSessionZone).Format("15:04") + " 场",
			StartsAt: isoTime(s.startMs), EndsAt: isoTime(s.endMs), Status: flashStatus(s.startMs, s.endMs, now),
			Items: make([]flashItemView, 0, len(s.items)), ServerTime: serverTime,
		}
		for _, it := range s.items {
			item := it.view
			item.MyReservation = mine[it.activityID]
			view.Items = append(view.Items, item)
		}
		sessions = append(sessions, view)
	}
	return sessions
}

// myFlashReservations 当前买家在会场各活动商品上最近一次已落库的预约。
func (a *appState) myFlashReservations(ctx context.Context, uid int64, board *flashBoard) (map[int64]*flashReservationView, error) {
	mine := map[int64]*flashReservationView{}
	var ids []int64
	for _, s := range board.sessions {
		for _, it := range s.items {
			ids = append(ids, it.activityID)
		}
	}
	for start := 0; start < len(ids); start += 100 {
		resp, err := a.promos.ListMyFlashReservations(ctx, &marketing.MyFlashReservationsReq{UserId: uid, ActivitySkuIds: ids[start:min(start+100, len(ids))]})
		if err != nil {
			return nil, err
		}
		for _, r := range resp.GetItems() {
			mine[r.GetActivitySkuId()] = toFlashReservation(r.GetActivitySkuId(), r.GetReservation())
		}
	}
	return mine, nil
}

// listFlashSales B-FS-01：会场公共部分走 5 秒缓存；登录时补上自己在各活动商品上最近的预约。
func (a *appState) listFlashSales(ctx context.Context, c *app.RequestContext) {
	board, err := a.flashBoard(ctx)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	mine := map[int64]*flashReservationView{}
	if uid := viewer(c); uid != 0 {
		if mine, err = a.myFlashReservations(ctx, uid, board); err != nil {
			a.fail(ctx, c, err)
			return
		}
	}
	now := time.Now().UnixMilli()
	c.JSON(http.StatusOK, map[string]any{"sessions": flashSessionViews(board, mine, now), "server_time": isoTime(now)})
}

// flashActivity 解析路径里的活动商品 ID；活动是否存在、处于什么状态由营销服务按活动编号判定，不看会场缓存。
func flashActivity(c *app.RequestContext) (int64, error) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, errs.NotFound
	}
	return id, nil
}

// flashError 营销服务的业务拒绝换成前端合同；未开始带上营销服务给出的开抢时间。
func flashError(err error) error {
	e, ok := errs.As(err)
	if !ok {
		return err
	}
	if e.Code == "SESSION_NOT_STARTED" {
		return errs.Business("FLASH_NOT_STARTED", "还没开抢，请稍候").With("starts_at", e.Details["starts_at"])
	}
	if mapped := flashErrors[e.Code]; mapped != nil {
		return mapped
	}
	return err
}

// flashLimit 秒杀热点限流：先按用户令牌桶，再按活动商品全网令牌桶。
func (a *appState) flashLimit(ctx context.Context, uid, activityID int64) error {
	for _, rule := range []struct {
		subject string
		rate    float64
		burst   int
	}{
		{"flash:user:" + strconv.FormatInt(uid, 10), flashUserRate, flashUserBurst},
		{"flash:hot:" + strconv.FormatInt(activityID, 10), flashHotRate, flashHotBurst},
	} {
		d, err := a.limits.TokenBucket(ctx, rule.subject, rule.rate, rule.burst)
		if err != nil {
			return err
		}
		if !d.Allowed {
			return errs.RateLimited
		}
	}
	return nil
}

// flashAddress 抢购的收货地址在取资格时就确定（防止脚本抢到后批量改地址）；没有地址时先去添加。
func (a *appState) flashAddress(ctx context.Context, uid int64, raw string) (int64, error) {
	resp, err := a.users.ListAddresses(ctx, &user.UserRef{UserId: uid})
	if err != nil {
		return 0, err
	}
	for _, addr := range resp.GetItems() {
		if (raw == "" && addr.GetIsDefault()) || (raw != "" && idString(addr.GetId()) == raw) {
			return addr.GetId(), nil
		}
	}
	if raw != "" {
		return 0, errs.InvalidField("address_id", "收货地址不存在")
	}
	return 0, errs.Business("ADDRESS_REQUIRED", "请先添加收货地址")
}

// issueFlashToken B-FS-02：限流 → 定地址（可选 address_id，缺省用默认地址）→ 营销服务校验场次、风控与限购后签发 30 秒一次性资格。
func (a *appState) issueFlashToken(ctx context.Context, c *app.RequestContext) {
	id, err := flashActivity(c)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	var input struct {
		AddressID string `json:"address_id"`
	}
	if len(c.Request.Body()) > 0 && !decode(c, &input) {
		a.fail(ctx, c, errs.Invalid("请求体不是合法 JSON"))
		return
	}
	who := current(c)
	if err := a.flashLimit(ctx, who.uid, id); err != nil {
		a.fail(ctx, c, err)
		return
	}
	addressID, err := a.flashAddress(ctx, who.uid, input.AddressID)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	device := string(c.GetHeader("X-Device-Id"))
	if device == "" || len(device) > 128 {
		device = "sid:" + who.sid
	}
	token, err := a.promos.IssueFlashToken(ctx, &marketing.FlashTokenReq{ActivitySkuId: id, UserId: who.uid, AddressId: addressID, DeviceId: device, Ip: ipOf(c)})
	if err != nil {
		a.fail(ctx, c, flashError(err))
		return
	}
	c.JSON(http.StatusCreated, map[string]any{"token": token.GetToken(), "expires_at": isoTime(token.GetExpiresAtMs())})
}

// submitFlash B-FS-03：凭资格原子扣减并进入排队，返回预约号供轮询；收货地址用取资格时绑定的地址。
func (a *appState) submitFlash(ctx context.Context, c *app.RequestContext) {
	id, err := flashActivity(c)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	var input struct {
		Token string `json:"token"`
	}
	if err := c.BindJSON(&input); err != nil || input.Token == "" {
		a.fail(ctx, c, errs.InvalidField("token", "缺少抢购资格"))
		return
	}
	uid := current(c).uid
	if err := a.flashLimit(ctx, uid, id); err != nil {
		a.fail(ctx, c, err)
		return
	}
	r, err := a.promos.ReserveFlash(ctx, &marketing.FlashReserveReq{ActivitySkuId: id, UserId: uid, Token: input.Token, Qty: flashReserveQty})
	if e, ok := errs.As(err); ok && e.Code == "INVALID_ARGUMENT" {
		err = flashErrors["INVALID_TOKEN"]
	}
	if err != nil {
		a.fail(ctx, c, flashError(err))
		return
	}
	c.JSON(http.StatusAccepted, toFlashReservation(id, r))
}

// flashReservation B-FS-04：预约号为“活动商品ID-资格令牌”，只能查自己的。
func (a *appState) flashReservation(ctx context.Context, c *app.RequestContext) {
	rawID, token, ok := strings.Cut(c.Param("id"), "-")
	id, err := strconv.ParseInt(rawID, 10, 64)
	if !ok || err != nil || id <= 0 {
		a.fail(ctx, c, errs.NotFound)
		return
	}
	r, err := a.promos.GetFlashReservation(ctx, &marketing.FlashReservationReq{ActivitySkuId: id, UserId: current(c).uid, ReservationId: token})
	if e, ok := errs.As(err); ok && e.Code == "INVALID_ARGUMENT" {
		err = errs.NotFound
	}
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, toFlashReservation(id, r))
}
