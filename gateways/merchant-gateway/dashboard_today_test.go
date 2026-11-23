package main

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
)

type dashboardTodayRPC struct {
	dashboardRPC
	stats *order.ShopPaidToday
}

func (r *dashboardTodayRPC) GetShopPaidToday(_ context.Context, req *order.ShopPaidTodayReq, _ ...callopt.Option) (*order.ShopPaidToday, error) {
	r.calls = append(r.calls, "paid-today")
	if req.GetShopId() != 101 {
		r.t.Fatalf("统计未绑定会话店铺：%v", req)
	}
	if r.stats == nil {
		return nil, errors.New("仅测试使用的下游错误")
	}
	return r.stats, nil
}

type dashboardTrafficRPC struct {
	productmanageservice.Client
	windows []shopstats.Window
}

func (r *dashboardTrafficRPC) GetShopTraffic(_ context.Context, w *shopstats.Window, _ ...callopt.Option) (*shopstats.Traffic, error) {
	r.windows = append(r.windows, *w)
	return &shopstats.Traffic{Items: []*shopstats.TrafficCount{{Visitors: int64(2 * len(r.windows))}}}, nil
}

func TestDashboardTodayContractAndScope(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	privDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := auth.ParsePrivateKey(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER}), "test")
	if err != nil {
		t.Fatal(err)
	}
	verify, err := auth.ParsePublicKeys(auth.Merchant, map[string][]byte{"test": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})})
	if err != nil {
		t.Fatal(err)
	}
	r := &dashboardTodayRPC{dashboardRPC: dashboardRPC{t: t}}
	g := &gateway{
		merchant: r, orders: r, signer: signer, verify: verify,
		sessions: auth.NewSessions(dashboardSessionRedis{}, "", auth.Merchant),
		log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	h := server.New()
	g.register(h)
	session, err := g.sign(identity{staff: 70, shop: 101, sid: "dashboard-session"}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	token := session["access_token"].(string)
	const path = "/dashboard/today?shop_id=102&from=2020-01-01"
	request(t, h, "GET", path, "", "", "", 401)
	if body := request(t, h, "GET", path, token, "", "", 403); !strings.Contains(body, `"permission":"dashboard.view"`) || len(r.calls) != 0 {
		t.Fatalf("没有工作台权限不得读订单：%s，调用 %v", body, r.calls)
	}

	r.perms = []string{"dashboard.view"}
	trend := make([]*order.ShopPaidDay, 14)
	for i := range trend {
		trend[i] = &order.ShopPaidDay{Date: fmt.Sprintf("2026-11-%02d", 6+i)}
	}
	trend[12].PayCents, trend[12].Orders = 1000, 10
	r.stats = &order.ShopPaidToday{
		Trend: trend, ReadAtMs: time.Date(2026, 11, 18, 16, 30, 0, 0, time.UTC).UnixMilli(),
		YesterdaySamePeriod: &order.ShopPaidDay{Date: "2026-11-18"},
	}
	for _, tc := range []struct {
		cents, orders         int64
		baseCents, baseOrders int64
		wantCompare           string
	}{
		{200, 2, 100, 4, `{"pay_cents":1,"orders":-0.5,"visitors":null,"conversion":null}`},
		{200, 2, 0, 2, `{"pay_cents":null,"orders":0,"visitors":null,"conversion":null}`},
		{0, 0, 0, 0, `{"pay_cents":null,"orders":null,"visitors":null,"conversion":null}`},
	} {
		trend[13].PayCents, trend[13].Orders = tc.cents, tc.orders
		r.stats.YesterdaySamePeriod.PayCents, r.stats.YesterdaySamePeriod.Orders = tc.baseCents, tc.baseOrders
		r.calls = nil
		body := request(t, h, "GET", path, token, "", "", 200)
		var result struct {
			Today     map[string]json.RawMessage `json:"today"`
			Trend     []*order.ShopPaidDay       `json:"trend"`
			UpdatedAt string                     `json:"updated_at"`
		}
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			t.Fatal(err)
		}
		if !slices.EqualFunc(result.Trend, trend, func(a, b *order.ShopPaidDay) bool { return *a == *b }) ||
			result.UpdatedAt != "2026-11-18T16:30:00.000Z" ||
			string(result.Today["pay_cents"]) != fmt.Sprint(tc.cents) || string(result.Today["orders"]) != fmt.Sprint(tc.orders) ||
			string(result.Today["visitors"]) != "null" || string(result.Today["conversion"]) != "null" ||
			strings.Contains(body, `"notices"`) || !slices.Equal(r.calls, []string{"paid-today"}) {
			t.Fatalf("工作台响应错误：%s，调用 %v", body, r.calls)
		}
		var want, got map[string]*float64
		if err := json.Unmarshal([]byte(tc.wantCompare), &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(result.Today["compare"], &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(want, got) {
			t.Fatalf("昨日同时段对比错误：%s，预期 %s", result.Today["compare"], tc.wantCompare)
		}
	}

	r.perms = []string{"dashboard.view", "data.view"}
	traffic := &dashboardTrafficRPC{}
	g.products = traffic
	trend[13].Orders, r.stats.YesterdaySamePeriod.Orders = 2, 1
	body := request(t, h, "GET", path, token, "", "", 200)
	var actual struct {
		Today struct {
			Visitors   int
			Conversion float64
			Compare    map[string]*float64
		}
	}
	if err := json.Unmarshal([]byte(body), &actual); err != nil {
		t.Fatal(err)
	}
	if actual.Today.Visitors != 2 || actual.Today.Conversion != 1 || *actual.Today.Compare["visitors"] != -0.5 || *actual.Today.Compare["conversion"] != 3 {
		t.Fatal(body)
	}
	if len(traffic.windows) != 2 {
		t.Fatal(traffic.windows)
	}
	for i, w := range traffic.windows {
		end := r.stats.ReadAtMs - int64(i)*24*time.Hour.Milliseconds()
		if w.ShopId != 101 || w.UntilMs != end || w.FromMs != end-(30*time.Minute).Milliseconds() {
			t.Fatalf("昨日同时段窗口 %v", w)
		}
	}

	r.stats = nil
	if body := request(t, h, "GET", path, token, "", "", 500); !strings.Contains(body, `"code":"INTERNAL"`) || strings.Contains(body, `"today"`) {
		t.Fatalf("下游失败不得返回统计：%s", body)
	}
}
