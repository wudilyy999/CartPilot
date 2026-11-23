package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/kitex/client/callopt"
	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/marketingservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/api/gen/notify/notifyservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment/paymentservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/buyerevents"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestBuyerNotificationsResumeIsolationReset(t *testing.T) {
	h := newCartHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	rdb, prefix := testkit.Redis(t)
	h.state.rdb, h.state.prefix = rdb, prefix
	streamReader := redis.NewClient(rdb.Options())
	h.state.eventsRDB, h.state.eventLimit, h.state.streamCtx = streamReader, 10, ctx
	base := startBuyerHTTP(t, func(hz *server.Hertz) { registerRoutes(hz, h.state) })
	t.Cleanup(func() {
		cancel()
		if err := streamReader.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, e := range []struct {
		uid     int64
		id, typ string
	}{{42, "a", "message.created"}, {42, "b", "message.read"}, {42, "b", "message.read"}, {43, "c", "proposal.updated"}} {
		if err := buyerevents.Publish(ctx, rdb, prefix, e.uid, e.id, e.typ); err != nil {
			t.Fatal(err)
		}
	}
	events, err := rdb.XRange(ctx, buyerevents.Key(prefix, 42), "-", "+").Result()
	if err != nil || len(events) != 2 {
		t.Fatalf("通知重复或丢失：%+v %v", events, err)
	}
	client := &http.Client{Timeout: 4 * time.Second}
	read := func(cursor string, status int) string {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, base+routePrefix+"/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", h.header.Value)
		req.Header.Set("Last-Event-ID", cursor)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("通知流状态：%d，期望 %d", res.StatusCode, status)
		}
		if status != 200 {
			return ""
		}
		if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatal("通知流 Content-Type 错误")
		}
		var frame strings.Builder
		scan := bufio.NewScanner(res.Body)
		for scan.Scan() {
			line := scan.Text()
			if strings.HasPrefix(line, ":") {
				continue
			}
			if line == "" {
				return frame.String()
			}
			frame.WriteString(line + "\n")
		}
		t.Fatalf("通知流没有读到事件：%v", scan.Err())
		return ""
	}
	if frame := read(events[0].ID, 200); !strings.Contains(frame, "id: "+events[1].ID) || !strings.Contains(frame, "event: message.read") {
		t.Fatalf("续传没有从游标之后开始：%s", frame)
	}
	if frame := read("1-0", 200); !strings.Contains(frame, "event: reset") || !strings.Contains(frame, "id: "+events[1].ID) {
		t.Fatalf("过期游标没有要求全量刷新：%s", frame)
	}
	read("malformed", 400)
	h.as(43)
	if frame := read("0-0", 200); !strings.Contains(frame, "event: proposal.updated") {
		t.Fatalf("用户 43 收到了其它用户的事件：%s", frame)
	}
}

type profileUsers struct{ mockUsers }

func (profileUsers) GetProfile(_ context.Context, q *user.UserRef, _ ...callopt.Option) (*user.Profile, error) {
	return &user.Profile{Id: q.UserId, Nickname: "测试买家", PhoneMasked: "138****1111"}, nil
}

type overviewOrders struct{ orderservice.Client }

func (overviewOrders) ListOrders(_ context.Context, q *order.ListOrdersReq, _ ...callopt.Option) (*order.ListOrdersResp, error) {
	if q.BuyerId != 42 {
		return nil, errs.NotFound
	}
	switch q.GetStatus() {
	case "pending_payment":
		return &order.ListOrdersResp{Items: []*order.OrderEntry{{Merged: true, Orders: []*order.OrderSummary{{}, {}}}}}, nil
	case "paid":
		if q.Cursor == nil {
			return &order.ListOrdersResp{Items: []*order.OrderEntry{{}}, HasMore: true, NextCursor: optional("second")}, nil
		}
		return &order.ListOrdersResp{Items: []*order.OrderEntry{{}, {}}}, nil
	case "shipped":
		return nil, errs.Degraded("order")
	default:
		return &order.ListOrdersResp{}, nil
	}
}

type overviewCoupons struct{ marketingservice.Client }

func (overviewCoupons) ListMine(context.Context, *marketing.ListMineReq, ...callopt.Option) (*marketing.ListMineResp, error) {
	return &marketing.ListMineResp{Counts: &marketing.CouponCounts{Unused: 2}}, nil
}

type overviewAftersales struct{ aftersaleservice.Client }

func (overviewAftersales) ListByBuyer(context.Context, *aftersale.ListByBuyerReq, ...callopt.Option) (*aftersale.BuyerPage, error) {
	return &aftersale.BuyerPage{Items: []*aftersale.Aftersale{{}}}, nil
}

type overviewNotices struct{ notifyservice.Client }

func (overviewNotices) UnreadCount(context.Context, *notify.CountReq, ...callopt.Option) (*notify.CountResp, error) {
	return nil, errs.Degraded("notify")
}

func TestBuyerOverviewUsesRealCountsAndLeavesFailedPartsNull(t *testing.T) {
	h := newCartHarness(t)
	h.state.users, h.state.orders = &profileUsers{}, overviewOrders{}
	h.state.promos, h.state.aftersales, h.state.notices = overviewCoupons{}, overviewAftersales{}, overviewNotices{}
	if err := h.state.rdb.ZAdd(context.Background(), h.state.favKey(42), redis.Z{Member: "7"}).Err(); err != nil {
		t.Fatal(err)
	}
	p := h.do("GET", "/me/profile?user_id=999", "", nil)
	if p.Code != 200 || !strings.Contains(p.Body.String(), `"id":"42"`) || !strings.Contains(p.Body.String(), "138****1111") {
		t.Fatalf("资料未使用当前账号或未脱敏：%d %s", p.Code, p.Body)
	}
	w := h.do("GET", "/me/overview", "", nil)
	var out struct {
		OrderCounts map[string]any `json:"order_counts"`
		Unread      *int64         `json:"unread_messages"`
		Favorites   int64          `json:"favorite_count"`
		Coupons     int64          `json:"coupon_count"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Unread != nil || out.Coupons != 2 || out.Favorites != 1 ||
		out.OrderCounts["pending_payment"] != float64(1) || out.OrderCounts["paid"] != float64(3) || out.OrderCounts["shipped"] != nil ||
		out.OrderCounts["to_review"] != float64(0) || out.OrderCounts["aftersale"] != float64(1) {
		t.Fatalf("个人中心不符合真实计数与单路降级：%d %s", w.Code, w.Body)
	}
}

func TestBuyerReviewEligibilityChecksCompletionWindowAndOwner(t *testing.T) {
	h, orders, _ := newTradeHarness(t)
	completed := time.Now().Add(-time.Hour).UnixMilli()
	line := &order.OrderLine{Id: 7, Title: "商品"}
	sum := &order.OrderSummary{Status: "completed", CompletedAtMs: &completed, OrderNo: "O1", Lines: []*order.OrderLine{line}}
	orders.itemOrder = sum
	path := "/reviews/eligibility?order_item_id=7"
	if w := h.do("GET", path, "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"allowed":true`) || !strings.Contains(w.Body.String(), `"submission_available":true`) {
		t.Fatalf("完成订单应允许提交评价：%d %s", w.Code, w.Body)
	}
	if req := orders.itemReq; req.GetBuyerId() != 42 || req.GetOrderItemId() != line.Id || orders.listReq != nil {
		t.Fatalf("评价资格应按会话买家和订单行直查：%+v，分页请求 %+v", req, orders.listReq)
	}
	if !slices.Contains(orderActions(sum), "review") {
		t.Fatal("可评价订单应给出评价操作")
	}
	h.products.reviewSubmitted = true
	if w := h.do("GET", path, "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"reviewed":true`) || !strings.Contains(w.Body.String(), `"allowed":false`) {
		t.Fatalf("订单投影尚未更新时，商品库已受理也应禁用提交：%d %s", w.Code, w.Body)
	}
	h.products.reviewSubmitted = false
	line.Reviewed = true
	if w := h.do("GET", path, "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"allowed":false`) {
		t.Fatalf("已评价不应再有资格：%d %s", w.Code, w.Body)
	}
	line.Reviewed = false
	completed = time.Now().Add(-16 * 24 * time.Hour).UnixMilli()
	if w := h.do("GET", path, "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"allowed":false`) {
		t.Fatalf("已过期不应再有资格：%d %s", w.Code, w.Body)
	}
	h.as(43)
	if w := h.do("GET", path, "", nil); w.Code != 404 {
		t.Fatalf("读到其它买家的订单行：%d %s", w.Code, w.Body)
	}
}

type callbackPayments struct {
	paymentservice.Client
	req      *payment.NotifyReq
	accepted bool
}

func (p *callbackPayments) Notify(_ context.Context, q *payment.NotifyReq, _ ...callopt.Option) (*payment.NotifyResult_, error) {
	p.req = q
	return &payment.NotifyResult_{Accepted: p.accepted}, nil
}

func TestPaymentCallbackOnlyOnInternalMockpayRoute(t *testing.T) {
	pay := &callbackPayments{accepted: true}
	a := &appState{payments: pay, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	hz := server.New()
	registerInternalRoutes(hz, a)
	input := map[string]any{"payment_no": "P22", "amount_cents": 501, "channel_txn_no": "tx1",
		"timestamp_ms": int64(17800000), "signature": strings.Repeat("f", 128)}
	const path = "/internal/payments/notify/"
	send := func(h *server.Hertz, channel string) *ut.ResponseRecorder {
		return ut.PerformRequest(h.Engine, "POST", path+channel, jsonBody(t, input), ut.Header{Key: "Content-Type", Value: "application/json"})
	}
	if w := send(newTestApp(a), "mockpay"); w.Code != 404 || pay.req != nil {
		t.Fatalf("公网暴露了回调：%d %s", w.Code, w.Body)
	}
	if w := send(hz, "bank"); w.Code != 404 || pay.req != nil {
		t.Fatalf("不能假装接入真实通道：%d %s", w.Code, w.Body)
	}
	if w := send(hz, "mockpay"); w.Code != 200 || !strings.Contains(w.Body.String(), `"simulated":true`) ||
		pay.req == nil || pay.req.Signature != input["signature"] || pay.req.AmountCents != 501 {
		t.Fatalf("回调未把签名和金额交给 payment：%d %s", w.Code, w.Body)
	}
	pay.accepted = false
	if w := send(hz, "mockpay"); w.Code != 400 || !strings.Contains(w.Body.String(), "PAYMOCK_CALLBACK_REJECTED") {
		t.Fatalf("下游拒绝却认可回调：%d %s", w.Code, w.Body)
	}
}
