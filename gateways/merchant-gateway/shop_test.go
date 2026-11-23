package main

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

type shopRPC struct {
	accountRPC
	row     *merchant.Application
	deletes int
}

func (m *shopRPC) GetStaffAccess(ctx context.Context, req *merchant.StaffShopReq, opts ...callopt.Option) (*merchant.StaffAccess, error) {
	a, err := m.accountRPC.GetStaffAccess(ctx, req, opts...)
	if err == nil && a.GetRole() == "owner" && a.GetShop().GetStatus() == "active" {
		a.Permissions = append(a.Permissions, "shop.manage", "inventory.adjust")
	}
	return a, err
}

func (m *shopRPC) GetCurrentApplication(_ context.Context, req *merchant.ByStaffReq, _ ...callopt.Option) (*merchant.Application, error) {
	if m.row == nil || req.GetApplicantStaffId() != m.row.GetInput().GetApplicantStaffId() {
		return nil, errs.NotFound
	}
	return m.row, nil
}

func (m *shopRPC) CreateApplication(_ context.Context, in *merchant.ApplicationInput, _ ...callopt.Option) (*merchant.Application, error) {
	m.row = &merchant.Application{Id: 105, Input: in, Version: 0, Status: "draft"}
	return m.row, nil
}

func (m *shopRPC) SaveApplication(_ context.Context, in *merchant.SaveApplicationReq, _ ...callopt.Option) (*merchant.Application, error) {
	if in.GetVersion() != m.row.GetVersion() {
		return nil, errs.VersionMismatch.With("current_version", m.row.GetVersion())
	}
	m.row.Input = in.GetInput()
	m.row.Version++
	return m.row, nil
}

func (m *shopRPC) GetShippingTemplate(_ context.Context, req *merchant.ByIdReq, _ ...callopt.Option) (*merchant.ShippingTemplate, error) {
	return &merchant.ShippingTemplate{Id: req.GetId(), Input: &merchant.ShippingTemplateInput{ShopId: req.GetId()}}, nil
}

func (m *shopRPC) DeleteShippingTemplate(_ context.Context, req *merchant.ShopItemReq, _ ...callopt.Option) (*merchant.Empty, error) {
	if req.GetShopId() != 101 || req.GetId() != 101 {
		return nil, errs.NotFound
	}
	m.deletes++
	return &merchant.Empty{}, nil
}

type templateRPC struct {
	productmanageservice.Client
	used  bool
	calls int
}

func (p *templateRPC) RetireShippingTemplate(_ context.Context, req *product.TemplateReq, _ ...callopt.Option) (*product.Empty, error) {
	p.calls++
	if req.GetShopId() != 101 || req.GetId() != 101 {
		return nil, errs.NotFound
	}
	if p.used {
		return nil, errs.New(http.StatusConflict, "TEMPLATE_IN_USE", "模板仍有引用").With("used_by", 2)
	}
	return &product.Empty{}, nil
}

func testToken(t *testing.T, g *gateway, staff, shop int64) string {
	t.Helper()
	sid, _, err := g.sessions.Create(context.Background(), staff, "", "")
	if err != nil {
		t.Fatal(err)
	}
	session, err := g.sign(identity{staff: staff, shop: shop, sid: sid}, "")
	if err != nil {
		t.Fatal(err)
	}
	return session["access_token"].(string)
}

func TestOnboardingMergesStepsAndBindsApplicant(t *testing.T) {
	m := &shopRPC{}
	g := testGateway(t, m)
	hz := server.New()
	g.register(hz)
	token := testToken(t, g, 70, 0)
	other := testToken(t, g, 71, 0)
	if out := request(t, hz, "GET", "/onboarding/applications/current", token, "", "", 200); out != `{"application":null}` {
		t.Fatal(out)
	}
	first := `{"entity_type":"company","entity_name":"测试企业","credit_code":"91110101MA0000000A","legal_person":"测试人","contact_name":"测试联系人","contact_phone":"13800000001","applicant_staff_id":"71"}`
	request(t, hz, "POST", "/onboarding/applications", token, "same", first, 201)
	request(t, hz, "PUT", "/onboarding/applications/105", other, "same", `{"version":0,"shop_name":"他人店铺"}`, 404)
	out := request(t, hz, "PUT", "/onboarding/applications/105", token, "step-2", `{"version":0,"shop_name":"测试店铺"}`, 200)
	if !strings.Contains(out, `"entity_type":"company"`) || !strings.Contains(out, "测试企业") || m.row.GetInput().GetApplicantStaffId() != 70 || m.row.GetInput().GetEntityType() != "enterprise" {
		t.Fatal(out)
	}
	request(t, hz, "PUT", "/onboarding/applications/105", token, "step-3", `{"version":0,"categories":["1"]}`, 412)
}

func TestShippingTemplateDeletionVerifiesOwnerAndRetiresFirst(t *testing.T) {
	m := &shopRPC{}
	p := &templateRPC{used: true}
	g := testGateway(t, m)
	g.products = p
	hz := server.New()
	g.register(hz)
	owner := testToken(t, g, 70, 101)
	other := testToken(t, g, 70, 102)
	path := "/shop/shipping-templates/"
	request(t, hz, "DELETE", path+"101", other, "delete", "", 403)
	request(t, hz, "DELETE", path+"102", owner, "other-template", "", 404)
	if p.calls != 0 || m.deletes != 0 {
		t.Fatal("越权请求触发了退役或删除")
	}
	out := request(t, hz, "DELETE", path+"101", owner, "used", "", 409)
	if !strings.Contains(out, "TEMPLATE_IN_USE") || !strings.Contains(out, `"used_by":2`) || m.deletes != 0 {
		t.Fatal(out)
	}
	p.used = false
	request(t, hz, "DELETE", path+"101", owner, "delete", "", 204)
	request(t, hz, "DELETE", path+"101", owner, "delete", "", 204)
	if p.calls != 2 || m.deletes != 1 {
		t.Fatalf("退役 %d 次，删除 %d 次", p.calls, m.deletes)
	}
}
