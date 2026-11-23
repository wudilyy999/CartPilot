package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/shopcouponservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"
)

type couponStaffRPC struct{ accountRPC }

func (m *couponStaffRPC) GetStaffAccess(ctx context.Context, req *merchant.StaffShopReq, opts ...callopt.Option) (*merchant.StaffAccess, error) {
	a, err := m.accountRPC.GetStaffAccess(ctx, req, opts...)
	if err == nil && a.GetRole() == "owner" {
		a.Permissions = append(a.Permissions, "marketing.edit", "marketing.view")
	}
	return a, err
}

type shopCouponRPC struct {
	shopcouponservice.Client
	input *marketing.TemplateInput
}

func (m *shopCouponRPC) CreateShopTemplate(_ context.Context, in *marketing.TemplateInput, _ ...callopt.Option) (*marketing.ShopTemplateRow, error) {
	m.input = in
	return &marketing.ShopTemplateRow{Template: &marketing.Template{Id: 15, Input: in, Status: "active"}}, nil
}

func TestShopCouponScopedCreateGateway(t *testing.T) {
	g := testGateway(t, &couponStaffRPC{})
	m := &shopCouponRPC{}
	g.shopCoupons = m
	hz := server.New()
	g.register(hz)
	token := testToken(t, g, 70, 101)
	body := `{"title":"专项券","kind":"discount","threshold_cents":100,"value":85,"total":10,"per_user_limit":1,"valid_from":"2026-11-19T00:00:00Z","valid_to":"2026-12-19T00:00:00Z","product_ids":["101","9007199254740993"]}`
	out := request(t, hz, "POST", "/coupons/templates", token, "scope-create", body, 201)
	if m.input.GetShopId() != 101 || m.input.GetValue() != 850 || len(m.input.GetOperationId()) != 32 ||
		!slices.Equal(m.input.GetProductIds(), []int64{101, 9007199254740993}) || !strings.Contains(out, `"product_ids":["101","9007199254740993"]`) {
		t.Fatalf("指定商品券出入参：%+v %s", m.input, out)
	}
	request(t, hz, "POST", "/coupons/templates", token, "scope-invalid", strings.Replace(body, "9007199254740993", "bad", 1), 400)
}

func TestShopCouponRowProductIDs(t *testing.T) {
	in := &marketing.TemplateInput{Issuer: "shop", ProductIds: []int64{101, 9007199254740993}}
	row := &marketing.ShopTemplateRow{Template: &marketing.Template{Input: in}}
	if got := shopCouponRow(row, 0)["product_ids"].([]string); !slices.Equal(got, []string{"101", "9007199254740993"}) {
		t.Fatalf("指定商品券范围：%v", got)
	}
	in.ProductIds = nil
	if got := shopCouponRow(row, 0)["product_ids"].([]string); got == nil || len(got) != 0 {
		t.Fatalf("旧券应返回空数组：%v", got)
	}
}
