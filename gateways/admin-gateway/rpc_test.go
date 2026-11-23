package main

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/marketingservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/cloudwego/kitex/server"
	"github.com/google/uuid"
)

func TestBusinessInputBoundary(t *testing.T) {
	const no = "O202611181102034560007000219"
	if err := businessNo(no, "order_no", 'O'); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"", no + "0", strings.Replace(no, "0007", "0abc", 1), "P" + no[1:]} {
		if err := businessNo(v, "order_no", 'O'); err == nil {
			t.Errorf("接受无效单号 %q", v)
		}
	}
	if got, err := parseID("9007199254740993", "id"); err != nil || got != 9007199254740993 {
		t.Fatalf("雪花 ID 精度丢失：%v %v", got, err)
	}
}

type merchantProbe struct {
	merchant.MerchantService
	freezeCalls atomic.Int32
}

func (*merchantProbe) GetShop(_ context.Context, q *merchant.ByIdReq) (*merchant.Shop, error) {
	return &merchant.Shop{Id: q.Id, Status: "active"}, nil
}
func (m *merchantProbe) SetShopStatus(_ context.Context, q *merchant.SetShopStatusReq) (*merchant.Empty, error) {
	m.freezeCalls.Add(1)
	if q.Id == 987 {
		return nil, errors.New("测试：远端结果未知")
	}
	if q.Status != "frozen" {
		return nil, errs.Invalid("未收到冻结状态")
	}
	return &merchant.Empty{}, nil
}
func (*merchantProbe) DecideApplication(_ context.Context, q *merchant.DecideApplicationReq) (*merchant.Application, error) {
	if q.Version != 3 {
		return nil, errs.VersionMismatch
	}
	if !q.Approve || q.GetCommissionPlanId() != 11 || len(q.CategoryIds) != 1 || q.CategoryIds[0] != 42 {
		return nil, errs.Invalid("审核请求转换错误")
	}
	return &merchant.Application{Id: q.ApplicationId, Input: &merchant.ApplicationInput{}, Status: "approved", Version: 4, ShopId: 9007199254740993}, nil
}

type productProbe struct{ product.ProductManageService }

func (*productProbe) AuditProducts(_ context.Context, q *product.AuditProductsReq) (*product.BatchResults, error) {
	if len(q.SpuIds) != 2 || q.SpuIds[1] != 9007199254740993 || q.RevisionSubmittedAtMs[q.SpuIds[1]] != 1730000000000 || q.Versions[q.SpuIds[0]] != 9007199254740993 {
		return nil, errs.Invalid("未保留审核 ID 或版本")
	}
	code := "REVISION_CHANGED"
	return &product.BatchResults{Results: []*product.BatchItem{{Id: q.SpuIds[0], Ok: true}, {Id: q.SpuIds[1], Code: &code}}}, nil
}

type marketingProbe struct {
	marketing.MarketingService
	warmed atomic.Int64
	checks atomic.Int64
}

func (*marketingProbe) GetFlashSession(_ context.Context, req *marketing.ByIdReq) (*marketing.FlashSession, error) {
	if req.Id != 20 {
		return nil, errs.NotFound
	}
	title := "真实场次"
	return &marketing.FlashSession{Id: 20, Input: &marketing.FlashSessionInput{CampaignTitle: &title}}, nil
}
func (*marketingProbe) ListSessionRegistrations(_ context.Context, q *marketing.SessionRegistrationPage) (*marketing.FlashRegistrationRows, error) {
	if q.SessionId != 20 || q.Offset != 0 {
		return nil, errs.Invalid("场次报名查询范围错误")
	}
	return &marketing.FlashRegistrationRows{Items: []*marketing.FlashRegistrationRow{{Id: 555, Input: &marketing.FlashRegistration{SessionId: q.SessionId}, Session: &marketing.FlashSession{Id: q.SessionId, Input: &marketing.FlashSessionInput{}}, Status: "pending"}}, Total: 1}, nil
}
func (*marketingProbe) ListAdminFlashActivities(_ context.Context, q *marketing.FlashActivityPage) (*marketing.FlashActivities, error) {
	if q.SessionId != 20 {
		return nil, errs.NotFound
	}
	if q.AfterId == 112 {
		return &marketing.FlashActivities{Items: []*marketing.FlashActivity{
			{Id: 9007199254740993, Status: "approved", Input: &marketing.FlashRegistration{SessionId: 20}},
		}}, nil
	}
	if q.AfterId != 0 {
		return nil, errs.Invalid("测试：活动起点不正确")
	}
	return &marketing.FlashActivities{Items: []*marketing.FlashActivity{
		{Id: 111, Status: "approved", Budget: 99, Remaining: 90, Input: &marketing.FlashRegistration{SessionId: 20, SkuId: 22, ShopId: 33}},
		{Id: 112, Status: "frozen", Input: &marketing.FlashRegistration{SessionId: 20}},
	}, NextAfterId: new(int64(112))}, nil
}
func (m *marketingProbe) WarmupFlash(_ context.Context, q *marketing.ByIdReq) (*marketing.Empty, error) {
	if q.Id == 112 {
		return nil, errs.Conflict("frozen")
	}
	m.warmed.Store(q.Id)
	return &marketing.Empty{}, nil
}
func (m *marketingProbe) GetFlashWarmupStatus(_ context.Context, q *marketing.ByIdReq) (*marketing.FlashWarmupStatus, error) {
	m.checks.Add(1)
	if q.Id != 111 {
		return nil, errs.NotFound
	}
	return &marketing.FlashWarmupStatus{Status: "frozen"}, nil
}

func localKitex(t *testing.T, register func(net.Listener) server.Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := register(ln)
	done := make(chan error, 1)
	go func() { done <- srv.Run() }()
	t.Cleanup(func() {
		if err := errors.Join(srv.Stop(), <-done); err != nil {
			t.Error(err)
		}
	})
	return ln.Addr().String()
}

func TestAdminWritesOverKitexMySQL(t *testing.T) {
	a := sqlApp(t)
	m := &merchantProbe{}
	merchantAddr := localKitex(t, func(ln net.Listener) server.Server { return merchantservice.NewServer(m, rpc.ServerOptions(ln)...) })
	a.merchant = merchantservice.MustNewClient("merchant", rpc.ClientOptions(merchantAddr, time.Second)...)
	productAddr := localKitex(t, func(ln net.Listener) server.Server {
		p := productservice.NewServer(&nilProductPublic{}, rpc.ServerOptions(ln)...)
		if err := productmanageservice.RegisterService(p, &productProbe{}); err != nil {
			t.Fatal(err)
		}
		return p
	})
	a.product = productmanageservice.MustNewClient("product", rpc.ClientOptions(productAddr, time.Second)...)
	a.flashOpsKey = "flash-ops-unit"
	marketingProbe := &marketingProbe{}
	marketingAddr := localKitex(t, func(ln net.Listener) server.Server {
		return marketingservice.NewServer(marketingProbe, append(rpc.ServerOptions(ln), rpc.FlashOperationsAccess(a.flashOpsKey))...)
	})
	a.marketing = marketingservice.MustNewClient("marketing", rpc.ClientOptions(marketingAddr, time.Second)...)

	c := webTest{t, a.handler()}
	token := c.session("/auth/sessions", makeEnrollment(t, a, "chief", true)).Access
	decision := `{"decision":"approve","version":3,"commission_plan_id":"11","category_ids":["42"]}`
	out := c.post("/merchants/applications/1/decision", decision, token, 200)
	if out["shop_id"] != "9007199254740993" || out["status"] != "approved" {
		t.Fatalf("审核响应异常：%v", out)
	}
	c.post("/merchants/applications/1/decision", strings.Replace(decision, `"version":3`, `"version":2`, 1), token, 412)

	freezeKey := uuid.NewString()
	c.request("POST", "/merchants/%39%38/freeze", `{"reason":"核实违规"}`, token, freezeKey, 200)
	c.request("POST", "/merchants/%39%39/freeze", `{"reason":"核实违规"}`, token, freezeKey, 409)
	key := uuid.NewString()
	c.request("POST", "/merchants/987/freeze", `{"reason":"核实违规"}`, token, key, 504)
	c.request("POST", "/merchants/987/freeze", `{"reason":"核实违规"}`, token, key, 504)
	if calls := m.freezeCalls.Load(); calls != 2 {
		t.Fatalf("RPC 结果未知时被重复冻结：%d", calls)
	}

	batch := `{"decision":"approve","spu_ids":["88","9007199254740993"],"versions":{"88":"9007199254740993"},"revision_submitted_at_ms":{"9007199254740993":1730000000000}}`
	out = c.post("/products/audit", batch, token, 200)
	results := out["results"].([]any)
	if results[1].(map[string]any)["code"] != "REVISION_CHANGED" {
		t.Fatalf("未保留下游审核结果：%v", out)
	}
	audit := c.request("GET", "/system/audit-logs?action=product%3Aaudit", "", token, "", 200)["items"].([]any)[0].(map[string]any)
	if audit["code"] != "PARTIAL_FAILURE" || audit["target_refs"].([]any)[1] != "9007199254740993" {
		t.Fatalf("批量结果未进入审计：%v", audit)
	}

	detail := c.request("GET", "/flash-sales/sessions/20", "", token, "", 200)
	if detail["next_after_id"] != "112" {
		t.Fatalf("详情未返回下一页起点：%v", detail)
	}
	item := detail["items"].([]any)[0].(map[string]any)
	if item["activity_sku_id"] != "111" || item["sku_id"] != "22" || item["remaining"] != float64(90) || detail["registrations"].([]any)[0].(map[string]any)["id"] != "555" {
		t.Fatalf("详情没有返回真实活动及报名：%v", detail)
	}
	status := c.request("GET", "/flash-sales/sessions/20/warmup-status", "", token, "", 200)
	if status["reconciled"] != false {
		t.Fatalf("纯查询误报为已核对：%v", status)
	}
	if checks := marketingProbe.checks.Load(); checks != 0 {
		t.Fatal("查询调用了可能冻结活动的对账")
	}
	warmed := c.post("/flash-sales/sessions/20/warmup", "", token, 200)["results"].([]any)
	if bad := warmed[1].(map[string]any); warmed[0].(map[string]any)["ok"] != true || bad["activity_sku_id"] != "112" || bad["ok"] != false || bad["code"] != "CONFLICT" {
		t.Fatalf("预热没有保留逐项结果：%v", warmed)
	}
	if got := marketingProbe.warmed.Load(); got != 111 {
		t.Fatalf("预热必须使用活动 SKU ID，收到 %d", got)
	}
	later := c.request("GET", "/flash-sales/sessions/20?after_id=112", "", token, "", 200)
	if items := later["items"].([]any); len(items) != 1 || items[0].(map[string]any)["activity_sku_id"] != "9007199254740993" || later["next_after_id"] != "" {
		t.Fatalf("未得到正确的后续活动：%v", later)
	}
	pageKey := uuid.NewString()
	path := "/flash-sales/sessions/20/warmup?after_id=112"
	c.request("POST", path+"&after_id=111", "", token, uuid.NewString(), 400)
	c.request("POST", "/flash-sales/sessions/20/warmup?after_id=", "", token, uuid.NewString(), 400)
	if got := marketingProbe.warmed.Load(); got != 111 {
		t.Fatalf("歧义起点触发了预热：%d", got)
	}
	warmLater := c.request("POST", path, "", token, pageKey, 200)["results"].([]any)
	if len(warmLater) != 1 || warmLater[0].(map[string]any)["activity_sku_id"] != "9007199254740993" || marketingProbe.warmed.Load() != 9007199254740993 {
		t.Fatalf("本页预热目标错误：%v", warmLater)
	}
	c.request("POST", "/flash-sales/sessions/20/warmup", "", token, pageKey, 409)
	c.post("/flash-sales/activities/111/reconcile", "", token, 200)
	if checks := marketingProbe.checks.Load(); checks != 1 {
		t.Fatal("有权限的对账请求未进入 RPC")
	}
}

type nilProductPublic struct{ product.ProductService }

func (*productProbe) ListShopReviews(context.Context, *product.ShopReviewsReq) (*product.ShopReviews, error) {
	return &product.ShopReviews{Items: []*product.ShopReview{}, Counts: &product.ReviewCounts{}}, nil
}
func (*productProbe) WriteShopReview(context.Context, *product.ShopReviewWrite) (*product.ShopReview, error) {
	return &product.ShopReview{}, nil
}
func (*marketingProbe) DecideFlash(context.Context, *marketing.FlashDecision) (*marketing.FlashActivity, error) {
	return &marketing.FlashActivity{Input: &marketing.FlashRegistration{}}, nil
}

func TestMerchantAndFlashRoleBoundaries(t *testing.T) {
	const shop = "merchant-product-unit"
	const ops = "flash-ops-unit"
	prod := productmanageservice.MustNewClient("product", rpc.ClientOptions(localKitex(t, func(l net.Listener) server.Server {
		return productmanageservice.NewServer(&productProbe{}, append(rpc.ServerOptions(l), rpc.MerchantProductAccess(shop))...)
	}), time.Second)...)
	marketingClient := marketingservice.MustNewClient("marketing", rpc.ClientOptions(localKitex(t, func(l net.Listener) server.Server {
		return marketingservice.NewServer(&marketingProbe{}, append(rpc.ServerOptions(l), rpc.FlashOperationsAccess(ops))...)
	}), time.Second)...)
	ctx := t.Context()
	for _, tc := range []struct {
		name    string
		call    func(context.Context) error
		allowed context.Context
		denied  []context.Context
		want    *errs.Error
	}{
		{"shop-list", func(c context.Context) error {
			_, err := prod.ListShopReviews(c, &product.ShopReviewsReq{})
			return err
		}, rpc.WithMerchantKey(ctx, shop), []context.Context{ctx, rpc.WithOperationsKey(ctx, ops), rpc.WithBuyerKey(ctx, shop), rpc.WithMerchantKey(ctx, ops)}, rpc.ErrMerchantKey},
		{"shop-write", func(c context.Context) error {
			_, err := prod.WriteShopReview(c, &product.ShopReviewWrite{})
			return err
		}, rpc.WithMerchantKey(ctx, shop), []context.Context{ctx, rpc.WithOperationsKey(ctx, shop), rpc.WithMerchantKey(ctx, ops)}, rpc.ErrMerchantKey},
		{"ops-list", func(c context.Context) error {
			_, err := marketingClient.ListSessionRegistrations(c, &marketing.SessionRegistrationPage{SessionId: 20})
			return err
		}, rpc.WithOperationsKey(ctx, ops), []context.Context{ctx, rpc.WithMerchantKey(ctx, ops), rpc.WithOperationsKey(ctx, shop)}, rpc.ErrOperationsKey},
		{"ops-decision", func(c context.Context) error {
			_, err := marketingClient.DecideFlash(c, &marketing.FlashDecision{})
			return err
		}, rpc.WithOperationsKey(ctx, ops), []context.Context{ctx, rpc.WithMerchantKey(ctx, shop), rpc.WithOperationsKey(ctx, shop)}, rpc.ErrOperationsKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, c := range tc.denied {
				if err := tc.call(c); !errs.Is(err, tc.want) {
					t.Fatalf("角色隔离: %v", err)
				}
			}
			if err := tc.call(tc.allowed); err != nil {
				t.Fatal(err)
			}
		})
	}
}
