package service

import (
	"context"
	"strconv"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func TestOpsMerchantPagesAndResubmittedVersion(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	create := func(staff int64, code string, submitted bool) *merchant.Application {
		t.Helper()
		app, err := f.s.CreateApplication(ctx, appInput(staff, code))
		if err == nil && submitted {
			app, err = submit(ctx, f, app)
		}
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	draft := create(80, "OPS-DRAFT", false)
	first := create(81, "OPS-APP-1", true)
	second := create(82, "OPS-APP-2", true)
	if _, err := f.s.GetOpsApplication(ctx, &merchant.ByIdReq{Id: draft.Id}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("草稿详情 = %v", err)
	}
	page := &merchant.OpsPageReq{Page: 1, PageSize: 1, Status: ptr("pending_review"), Q: ptr("OPS-APP")}
	window, err := f.s.ListOpsApplications(ctx, page)
	if err != nil || window.Total != 2 || len(window.Items) != 1 || window.Items[0].Id != second.Id {
		t.Fatalf("申请第 1 页 = %v, %v", window, err)
	}
	page.Page = 2
	window, err = f.s.ListOpsApplications(ctx, page)
	if err != nil || window.Total != 2 || len(window.Items) != 1 || window.Items[0].Id != first.Id {
		t.Fatalf("申请第 2 页 = %v, %v", window, err)
	}
	view, err := f.s.GetOpsApplication(ctx, &merchant.ByIdReq{Id: first.Id})
	if err != nil || view.Version != first.Version || view.GetInput().GetShopName() != first.GetInput().GetShopName() {
		t.Fatalf("运营详情 = %v, %v", view, err)
	}
	decision := &merchant.DecideApplicationReq{ApplicationId: first.Id, Version: view.Version, RejectReason: ptr("请补充营业执照")}
	rejected, err := f.s.DecideApplication(ctx, decision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := submit(ctx, f, rejected); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DecideApplication(ctx, decision); !errs.Is(err, errs.VersionMismatch) {
		t.Fatalf("旧审核决定 = %v", err)
	}
	newView, err := f.s.GetOpsApplication(ctx, &merchant.ByIdReq{Id: first.Id})
	if err != nil || newView.Status != "pending_review" || newView.Version <= view.Version {
		t.Fatalf("重提详情 = %v, %v", newView, err)
	}

	firstShop := f.approvedShop(t, "OPS-SHOP-1", "OPS-SHOP-1")
	secondShop := f.approvedShop(t, "OPS-SHOP-2", "OPS-SHOP-2")
	if _, err := f.s.SetShopStatus(ctx, &merchant.SetShopStatusReq{Id: secondShop, Status: "frozen"}); err != nil {
		t.Fatal(err)
	}
	shops, err := f.s.ListOpsShops(ctx, &merchant.OpsPageReq{Page: 2, PageSize: 1, Q: ptr("OPS-SHOP")})
	if err != nil || shops.Total != 2 || len(shops.Items) != 1 || shops.Items[0].Id != firstShop {
		t.Fatalf("店铺第 2 页 = %v, %v", shops, err)
	}
	shops, err = f.s.ListOpsShops(ctx, &merchant.OpsPageReq{Page: 1, PageSize: 1, Q: ptr(strconv.FormatInt(secondShop, 10)), Status: ptr("frozen")})
	if err != nil || shops.Total != 1 || len(shops.Items) != 1 || shops.Items[0].Id != secondShop {
		t.Fatalf("店铺编号与状态筛选 = %v, %v", shops, err)
	}
}
