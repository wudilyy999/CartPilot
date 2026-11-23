package main

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"
	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement/settlementservice"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
)

type dashboardSessionRedis struct{ redis.Cmdable }

func (dashboardSessionRedis) Exists(_ context.Context, keys ...string) *redis.IntCmd {
	if slices.Equal(keys, []string{"ss:{m70}:dashboard-session"}) {
		return redis.NewIntResult(1, nil)
	}
	return redis.NewIntResult(0, nil)
}

type dashboardClients interface {
	merchantservice.Client
	orderservice.Client
	aftersaleservice.Client
	inventoryservice.Client
	productmanageservice.Client
	settlementservice.Client
}

type dashboardRPC struct {
	dashboardClients
	t       *testing.T
	perms   []string
	calls   []string
	down    string
	now     time.Time
	dueSoon int64
}

func (r *dashboardRPC) GetStaffAccess(_ context.Context, req *merchant.StaffShopReq, _ ...callopt.Option) (*merchant.StaffAccess, error) {
	if req.GetAccountId() != 70 || req.GetShopId() != 101 {
		r.t.Fatalf("验权未绑定会话：%v", req)
	}
	// 固定角色，验证网关只信任每次读取的权限。
	return &merchant.StaffAccess{
		Role: "owner", Shop: &merchant.StaffShop{ShopId: req.GetShopId(), Status: "active"}, Permissions: r.perms,
	}, nil
}

func (r *dashboardRPC) read(domain string, shop int64, page, size int32) error {
	r.t.Helper()
	r.calls = append(r.calls, domain)
	if shop != 101 || page != 1 || size != 1 {
		r.t.Fatalf("%s 未使用当前店铺或最小页：shop=%d page=%d size=%d", domain, shop, page, size)
	}
	if domain == r.down {
		return errors.New("仅测试使用的下游错误")
	}
	return nil
}

func (r *dashboardRPC) ListShopOrders(_ context.Context, req *order.ShopOrdersReq, _ ...callopt.Option) (*order.ShopOrdersPage, error) {
	if req.GetStatus() != "paid" || req.GetOverdue() || req.GetQuery() != "" || req.GetFromMs() != 0 || req.GetToMs() != 0 {
		r.t.Fatalf("应汇总全店待发货订单：%v", req)
	}
	return &order.ShopOrdersPage{Counts: map[string]int64{"paid": 20, "shipped": 3}, Total: 20, OverdueCount: 7, PastDueCount: new(int64(2))},
		r.read("orders", req.GetShopId(), req.GetPage(), req.GetPageSize())
}

func (r *dashboardRPC) ListByShop(_ context.Context, req *aftersale.ListByShopReq, _ ...callopt.Option) (*aftersale.ShopPage, error) {
	cutoff := req.GetDeadlineBeforeMs()
	if !slices.Equal(req.GetStatuses(), []string{"requested", "returned"}) ||
		cutoff < r.now.Add(12*time.Hour).UnixMilli()-1 || cutoff >= time.Now().Add(12*time.Hour).UnixMilli() {
		r.t.Fatalf("待处理售后的截止时间可触发紧急提示：%v", req)
	}
	return &aftersale.ShopPage{Counts: map[string]int64{"requested": 8, "returned": 3, "returning": 14}, Total: r.dueSoon},
		r.read("aftersale", req.GetShopId(), req.GetPage(), req.GetPageSize())
}

func (r *dashboardRPC) ListShopStock(_ context.Context, req *inventory.ShopStockReq, _ ...callopt.Option) (*inventory.ShopStockResp, error) {
	if !req.GetLowOnly() || req.IsSetSkuIds() {
		r.t.Fatalf("应查询全店库存预警：%v", req)
	}
	return &inventory.ShopStockResp{Total: 9, LowCount: 9}, r.read("inventory", req.GetShopId(), req.GetPage(), req.GetPageSize())
}

func (r *dashboardRPC) ListMerchantProducts(_ context.Context, req *product.MerchantProductsReq, _ ...callopt.Option) (*product.MerchantProductsResp, error) {
	if req.GetStatus() != "rejected" || req.GetQ() != "" {
		r.t.Fatalf("应只查询本店驳回商品：%v", req)
	}
	return &product.MerchantProductsResp{Total: 5, Counts: map[string]int32{"rejected": 5, "auditing": 6}},
		r.read("products", req.GetShopId(), req.GetPage(), req.GetPageSize())
}

func (r *dashboardRPC) ListShopWithdrawals(_ context.Context, req *settlement.ShopWithdrawalsReq, _ ...callopt.Option) (*settlement.ShopWithdrawals, error) {
	return &settlement.ShopWithdrawals{Total: 12, PendingReviewCount: new(int64(3))},
		r.read("settlement", req.GetShopId(), req.GetPage(), req.GetPageSize())
}

func TestDashboardTodos(t *testing.T) {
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
	r := &dashboardRPC{t: t, dueSoon: 2}
	g := &gateway{
		merchant: r, orders: r, aftersale: r, inventory: r, products: r, settlement: r,
		signer: signer, verify: verify, sessions: auth.NewSessions(dashboardSessionRedis{}, "", auth.Merchant),
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	h := server.New()
	g.register(h)
	session, err := g.sign(identity{staff: 70, shop: 101, sid: "dashboard-session"}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	token := session["access_token"].(string)
	const path = "/dashboard/todos?shop_id=102&staff_id=71&page=9&page_size=100&q=ignored"
	request(t, h, "GET", path, "", "", "", 401)

	const (
		paid     = `{"key":"to_ship","label":"待发货","count":20,"link":"/orders?status=paid","urgent":false}`
		deadline = `{"key":"ship_overdue","label":"发货临期或超时","count":7,"link":"/orders?status=paid&overdue=1","urgent":true}`
		sale     = `{"key":"aftersale","label":"待处理售后","count":11,"link":"/aftersale","urgent":true}`
		stock    = `{"key":"stock_low","label":"库存预警","count":9,"link":"/inventory?low_only=1","urgent":false}`
		rejected = `{"key":"rejected","label":"审核驳回","count":5,"link":"/products?status=rejected","urgent":false}`
		withdraw = `{"key":"withdraw_review","label":"提现审核中","count":3,"link":"/finance?tab=withdrawals","urgent":false}`
	)
	allPerms := []string{"dashboard.view", "orders.view", "aftersale.view", "inventory.view", "products.view", "finance.view"}
	for _, tc := range []struct {
		name    string
		perms   []string
		calls   []string
		items   []string
		dueSoon int64
	}{
		{"all", allPerms, []string{"orders", "aftersale", "inventory", "products", "settlement"}, []string{paid, deadline, sale, stock, rejected, withdraw}, 2},
		{"order-view", []string{"dashboard.view", "orders.view", "aftersale.decide"}, []string{"orders"}, []string{paid, deadline}, 0},
		{"aftersale-view", []string{"dashboard.view", "aftersale.view", "orders.ship"}, []string{"aftersale"}, []string{strings.Replace(sale, "true", "false", 1)}, 0},
		{"inventory-view", []string{"dashboard.view", "inventory.view", "products.edit"}, []string{"inventory"}, []string{stock}, 0},
		{"products-view", []string{"dashboard.view", "products.view", "inventory.adjust"}, []string{"products"}, []string{rejected}, 0},
		{"finance-view", []string{"dashboard.view", "finance.view"}, []string{"settlement"}, []string{withdraw}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.t, r.perms, r.calls, r.now, r.dueSoon = t, tc.perms, nil, time.Now(), tc.dueSoon
			body := request(t, h, "GET", path, token, "", "", 200)
			want := `{"todos":[` + strings.Join(tc.items, ",") + `]}`
			var got, expected any
			if err := json.Unmarshal([]byte(body), &got); err != nil {
				t.Fatalf("无效响应 %s：%v", body, err)
			}
			if err := json.Unmarshal([]byte(want), &expected); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, expected) || !slices.Equal(r.calls, tc.calls) {
				t.Fatalf("收到 %s，调用 %v；预期 %s，调用 %v", body, r.calls, want, tc.calls)
			}
		})
	}

	r.t, r.perms, r.calls = t, allPerms[1:], nil
	if body := request(t, h, "GET", path, token, "", "", 403); !strings.Contains(body, `"permission":"dashboard.view"`) || len(r.calls) != 0 {
		t.Fatalf("没有工作台权限不得读取数据：%s，调用 %v", body, r.calls)
	}

	r.perms = allPerms
	for _, domain := range []string{"orders", "aftersale", "inventory", "products", "settlement"} {
		t.Run(domain+"-unavailable", func(t *testing.T) {
			r.t, r.down, r.now = t, domain, time.Now()
			body := request(t, h, "GET", path, token, "", "", 500)
			if !strings.Contains(body, `"code":"INTERNAL"`) || strings.Contains(body, `"todos"`) || strings.Contains(body, "仅测试使用的下游错误") {
				t.Fatalf("服务失败必须返回错误，不能输出计数：%s", body)
			}
		})
	}
}
