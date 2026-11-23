package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/cloudwego/kitex/client/callopt"
)

const opsSnowflake = int64(9007199254740993)

type opsMerchantClient struct {
	merchantservice.Client
	t *testing.T
}

func (c opsMerchantClient) ListOpsApplications(_ context.Context, req *merchant.OpsPageReq, _ ...callopt.Option) (*merchant.OpsApplicationsResp, error) {
	if req.Page != 2 || req.PageSize != 1 || req.GetStatus() != "" || req.GetQ() != "主体" {
		c.t.Fatalf("申请分页请求 = %v", req)
	}
	return &merchant.OpsApplicationsResp{Total: 3, Items: []*merchant.ApplicationSummary{{
		Id: opsSnowflake, Version: 7, EntityType: "enterprise", CategoryIds: []int64{opsSnowflake},
	}}}, nil
}

func (c opsMerchantClient) GetOpsApplication(_ context.Context, req *merchant.ByIdReq, _ ...callopt.Option) (*merchant.Application, error) {
	if req.Id != opsSnowflake {
		c.t.Fatalf("申请编号 = %d", req.Id)
	}
	return &merchant.Application{Id: req.Id, Version: 7, Status: "pending_review", Input: &merchant.ApplicationInput{
		Contact: "运营测试联系人", LegalPerson: "运营测试法人",
	}}, nil
}

func (c opsMerchantClient) ListOpsShops(_ context.Context, req *merchant.OpsPageReq, _ ...callopt.Option) (*merchant.OpsShopsResp, error) {
	if req.Page != 2 || req.PageSize != 1 || req.GetStatus() != "frozen" || req.GetQ() != "测试店铺" {
		c.t.Fatalf("店铺分页请求 = %v", req)
	}
	return &merchant.OpsShopsResp{Total: 2, Items: []*merchant.Shop{{Id: opsSnowflake, Status: "frozen"}}}, nil
}

func TestOpsMerchantReads(t *testing.T) {
	a := &app{merchant: opsMerchantClient{t: t}}
	check := func(fn action, path string) object {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		r.SetPathValue("id", "9007199254740993")
		out, err := fn(&request{Request: r})
		if err != nil {
			t.Fatal(err)
		}
		return out.(object)
	}
	list := check(a.applications, "/merchants/applications?status=all&q=主体&page=2&page_size=1")
	item := list["items"].([]object)[0]
	if list["total"] != int64(3) || item["version"] != int32(7) || item["entity_type"] != "company" ||
		item["id"] != "9007199254740993" || !reflect.DeepEqual(item["categories"], []string{"9007199254740993"}) {
		t.Fatalf("申请列表 = %#v", list)
	}
	detail := check(a.application, "/merchants/applications/9007199254740993")
	if detail["contact_name"] != "运营测试联系人" || detail["version"] != int32(7) ||
		!reflect.DeepEqual(detail["license_images"], []string{}) {
		t.Fatalf("申请详情 = %#v", detail)
	}
	shops := check(a.merchants, "/merchants?status=frozen&q=测试店铺&page=2&page_size=1")
	if shops["total"] != int64(2) || shops["items"].([]object)[0]["shop_id"] != "9007199254740993" {
		t.Fatalf("平台店铺 = %#v", shops)
	}
}

type opsProductClient struct {
	productmanageservice.Client
	t *testing.T
}

func (c opsProductClient) ListOpsProducts(_ context.Context, req *product.OpsProductsReq, _ ...callopt.Option) (*product.OpsProductsResp, error) {
	if req.Page != 2 || req.PageSize != 10 || req.GetQ() != "测试" {
		c.t.Fatalf("商品分页请求 = %v", req)
	}
	switch req.GetAuditKind() {
	case "":
		if req.GetShopId() != opsSnowflake || req.GetStatus() != "on_sale" {
			c.t.Fatalf("平台商品筛选 = %v", req)
		}
	case "revision":
		if req.IsSetShopId() {
			c.t.Fatalf("跨店审核队列不应指定店铺：%v", req)
		}
	default:
		c.t.Fatalf("审核队列筛选 = %v", req)
	}
	kind, reason, price := req.GetAuditKind(), "审核测试", int64(100)
	row := &product.OpsProductRow{Id: opsSnowflake, ShopId: opsSnowflake, Brand: "测试品牌", RejectReason: &reason,
		MinPriceCents: &price, MaxPriceCents: &price}
	if kind != "" {
		row.AuditKind = &kind
		row.PendingReview = true
	}
	return &product.OpsProductsResp{Total: 27, Items: []*product.OpsProductRow{row}}, nil
}

func (c opsProductClient) GetOpsAuditProduct(_ context.Context, req *product.GetReq, _ ...callopt.Option) (*product.ProductEdit, error) {
	if req.Id != opsSnowflake {
		c.t.Fatalf("审核详情请求 = %v", req)
	}
	return &product.ProductEdit{Id: req.Id, ShopId: 42, Version: opsSnowflake, Status: "on_sale",
		Input:         &product.ProductInput{Title: "现行标题", CategoryId: opsSnowflake},
		PendingReview: &product.PendingRevision{Title: "修改稿", CategoryId: opsSnowflake, SubmittedAtMs: 1730000000000}}, nil
}

func (c opsProductClient) AuditProducts(_ context.Context, req *product.AuditProductsReq, _ ...callopt.Option) (*product.BatchResults, error) {
	if !req.Approve || !reflect.DeepEqual(req.SpuIds, []int64{88, opsSnowflake}) ||
		req.Versions[88] != opsSnowflake || req.RevisionSubmittedAtMs[opsSnowflake] != 1730000000000 {
		c.t.Fatalf("批量审核版本或 ID 传递失败：%v", req)
	}
	return &product.BatchResults{Results: []*product.BatchItem{{Id: 88, Ok: true}, {Id: opsSnowflake, Ok: true}}}, nil
}

func TestOpsProductReads(t *testing.T) {
	a := &app{product: opsProductClient{t: t}}
	check := func(fn action, path string) object {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		r.SetPathValue("id", "9007199254740993")
		out, err := fn(&request{Request: r})
		if err != nil {
			t.Fatal(err)
		}
		return out.(object)
	}
	products := check(a.products(false), "/products?shop_id=9007199254740993&status=on_sale&q=测试&page=2&page_size=10")
	row := products["items"].([]object)[0]
	if products["total"] != int64(27) || row["spu_id"] != "9007199254740993" ||
		row["brand"] != "测试品牌" || row["min_price_cents"] != int64(100) || row["reason"] != "审核测试" {
		t.Fatalf("平台商品 = %#v", products)
	}
	queue := check(a.products(true), "/products/audit-queue?kind=revision&q=测试&page=2&page_size=10")
	if !reflect.DeepEqual(queue["degraded"], []string{"product_ai_review"}) || queue["items"].([]object)[0]["audit_kind"] != "revision" {
		t.Fatalf("待审队列 = %#v", queue)
	}
	r := httptest.NewRequest("GET", "/products/audit-queue?risk=low", nil)
	if _, err := (&app{}).products(true)(&request{Request: r}); err == nil {
		t.Fatal("没有 AI 结果时不应返回低风险筛选结果")
	} else if e, ok := errs.As(err); !ok || e.Code != "DEGRADED" || e.Details["feature"] != "product_ai_review" {
		t.Fatalf("风险筛选应明确降级：%v", err)
	}
	detail := check(a.productRevision, "/products/9007199254740993/audit")
	if detail["version"] != "9007199254740993" || detail["title"] != "现行标题" ||
		detail["revision"].(object)["submitted_at_ms"] != int64(1730000000000) ||
		detail["revision"].(object)["category_id"] != "9007199254740993" {
		t.Fatalf("待审详情 = %#v", detail)
	}
}

type auditIntentStore struct {
	store.Querier
	t       *testing.T
	targets string
}

func (s *auditIntentStore) ExecContext(_ context.Context, _ string, args ...any) (sql.Result, error) {
	s.t.Helper()
	if !reflect.DeepEqual(args, []any{"", []byte(`["88","9007199254740993"]`), int64(1), int64(1)}) {
		s.t.Fatalf("审计写入参数 = %v", args)
	}
	s.targets = string(args[1].([]byte))
	return driver.RowsAffected(1), nil
}

func TestOpsProductVersionRequest(t *testing.T) {
	a := &app{product: opsProductClient{t: t}}
	audit := &auditIntentStore{t: t}
	post := func(payload string) (*request, error) {
		t.Helper()
		r := &request{Request: httptest.NewRequest("POST", "/products/audit", strings.NewReader(payload)), body: []byte(payload), q: audit, auditID: 1, auditAttempt: 1}
		_, err := a.auditProducts(r)
		return r, err
	}
	r, err := post(`{"decision":"approve","spu_ids":["88","9007199254740993"],"versions":{"88":"9007199254740993"},"revision_submitted_at_ms":{"9007199254740993":1730000000000}}`)
	if err != nil || !reflect.DeepEqual(r.refs, []string{"88", "9007199254740993"}) {
		t.Fatalf("批审请求 = %v, %v", r.refs, err)
	}
	if audit.targets != `["88","9007199254740993"]` {
		t.Fatal("须保存所有批审目标")
	}
	for _, body := range []string{
		`{"decision":"approve","spu_ids":["88"],"versions":{"89":"2"}}`,
		`{"decision":"approve","spu_ids":["88"],"versions":{"88":"0"}}`,
		`{"decision":"approve","spu_ids":["88"],"versions":{"88":2}}`,
	} {
		if _, err := post(body); err == nil {
			t.Errorf("接受了无效版本：%s", body)
		}
	}
}
