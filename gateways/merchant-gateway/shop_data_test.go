package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/shopmetrics"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"
)

type statsRPC struct {
	dashboardRPC
	window shopstats.Window
}

func (s *statsRPC) GetShopPaidDays(_ context.Context, w *shopstats.Window, _ ...callopt.Option) (*shopstats.PaidDays, error) {
	if *w != s.window {
		return nil, errors.New("错误的店铺或支付窗口")
	}
	return &shopstats.PaidDays{Items: []*shopstats.PaidDay{{Date: "2025-11-01", PayCents: 101, Orders: 2}}}, nil
}
func (s *statsRPC) GetShopRefundDays(_ context.Context, w *shopstats.Window, _ ...callopt.Option) (*shopstats.RefundDays, error) {
	if *w != s.window || s.down == "refund" {
		return nil, errors.New("退款下游不可用")
	}
	return &shopstats.RefundDays{Items: []*shopstats.RefundDay{{Date: "2025-11-01", Cents: 25}}}, nil
}
func (s *statsRPC) GetShopTraffic(_ context.Context, w *shopstats.Window, _ ...callopt.Option) (*shopstats.Traffic, error) {
	if *w != s.window {
		return nil, errors.New("错误的店铺或流量窗口")
	}
	return &shopstats.Traffic{Items: []*shopstats.TrafficCount{{Date: "2025-11-01", Source: "shop", Visitors: 4}}}, nil
}
func (s *statsRPC) GetShopProductRanking(_ context.Context, q *shopstats.RankQuery, _ ...callopt.Option) (*shopstats.Ranking, error) {
	if *q.Window != s.window || q.By != "sales" {
		return nil, errors.New("错误的排行请求")
	}
	return &shopstats.Ranking{Items: []*shopstats.RankedProduct{{SpuId: 9007199254740993, Sales: 2, PayCents: 101}}}, nil
}
func TestShopDataHTTPContractAndPermissions(t *testing.T) {
	start := time.Date(2025, 11, 1, 0, 0, 0, 0, shopmetrics.Shanghai)
	r := &statsRPC{dashboardRPC: dashboardRPC{t: t}, window: shopstats.Window{ShopId: 101, FromMs: start.UnixMilli(), UntilMs: start.AddDate(0, 0, 2).UnixMilli()}}
	g := testGateway(t, r)
	g.orders, g.products, g.aftersale = r, r, r
	h := server.New()
	g.register(h)
	token := testToken(t, g, 70, 101)
	const scope = "?from=2025-11-01&to=2025-11-02&shop_id=102"
	for _, path := range []string{"/data/trends", "/data/product-ranking"} {
		request(t, h, "GET", path+scope, "", "", "", 401)
		request(t, h, "GET", path+scope, token, "", "", 403)
	}
	r.perms = []string{"data.view"}
	for _, invalid := range []string{"?from=2025-11-31", "?from=2025-11-01&to=2025-01-01", "?from=2025-01-01&to=2025-04-03", "?to=2099-12-31"} {
		request(t, h, "GET", "/data/trends"+invalid, token, "", "", 400)
	}
	body := request(t, h, "GET", "/data/trends"+scope, token, "", "", 200)
	var got struct {
		Items   []shopDataDay
		Summary map[string]float64
		Sources []struct {
			Source   string
			Visitors int
		}
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 2 || got.Items[1] != (shopDataDay{Date: "2025-11-02"}) || got.Summary["avg_order_cents"] != 51 || got.Summary["conversion"] != 0.5 || got.Summary["refund_rate"] != 25.0/101 || len(got.Sources) != 1 || got.Sources[0].Source != "店铺页" || got.Sources[0].Visitors != 4 {
		t.Fatal(body)
	}
	if body := request(t, h, "GET", "/data/product-ranking"+scope+"&by=sales", token, "", "", 200); !strings.Contains(body, `"product_id":"9007199254740993"`) {
		t.Fatal(body)
	}
	r.down = "refund"
	request(t, h, "GET", "/data/trends"+scope, token, "", "", 500)
}
func TestShopWindowBeijingAsOf(t *testing.T) {
	now := time.Date(2026, 11, 3, 16, 0, 0, 0, time.UTC)
	w, from, to, err := shopWindow(10, "", "", now)
	if err != nil || to.Format(time.DateOnly) != "2026-11-04" || from.Format(time.DateOnly) != "2026-10-06" || w.UntilMs != now.UnixMilli() {
		t.Fatal(w, from, to, err)
	}
	w, _, _, err = shopWindow(10, "2026-08-05", "2026-11-04", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := shopmetrics.Bounds(w); err != nil {
		t.Fatal(err)
	}
}
