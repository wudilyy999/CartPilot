package service

import (
	"context"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"testing"
	"time"
)

func TestShopFlashRegistrationLifecycle(t *testing.T) {
	f := newFlashFixture(t)
	ctx := t.Context()
	now := time.Now()
	session, err := f.s.CreateFlashSession(ctx, &marketing.FlashSessionInput{StartAtMs: now.Add(2 * time.Hour).UnixMilli(), EndAtMs: now.Add(3 * time.Hour).UnixMilli(), RegisterDeadlineMs: now.Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	f.s.GetSkus = func(context.Context, *product.GetSkusReq) (*product.SkuSnapshots, error) {
		return &product.SkuSnapshots{Items: []*product.SkuSnapshot{{SkuId: 12, ShopId: 9, PriceCents: 1000, Title: "测试规格"}}}, nil
	}
	reg := marketing.FlashRegistration{SessionId: session, SkuId: 12, ShopId: 99, FlashPriceCents: 500, Total: 10, PerUserLimit: 2}
	req := &marketing.ShopFlashInput{Registration: &reg, RequestId: "req1"}
	if _, err := f.s.SubmitShopFlash(ctx, req); !errs.Is(err, errs.NotFound) {
		t.Fatal(err)
	}
	reg.ShopId = 9
	reg.FlashPriceCents = 1000
	if _, err := f.s.SubmitShopFlash(ctx, req); err == nil {
		t.Fatal("日常价报名成功")
	}
	reg.FlashPriceCents = 500
	type result struct {
		row *marketing.FlashRegistrationRow
		err error
	}
	results := make(chan result, 8)
	for range 8 {
		go func() { v, err := f.s.SubmitShopFlash(ctx, req); results <- result{v, err} }()
	}
	var id int64
	for range 8 {
		r := <-results
		if r.err != nil || (id != 0 && r.row.Id != id) || r.row.Status != "pending" {
			t.Fatalf("并发报名 %+v %v", r.row, r.err)
		}
		id = r.row.Id
	}
	if f.inventory.normal != 990 {
		t.Fatal(f.inventory.normal)
	}
	reg.Total = 11
	if _, err := f.s.SubmitShopFlash(ctx, req); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatal(err)
	}
	reg.Total = 10
	req.RequestId = "req2"
	if _, err := f.s.SubmitShopFlash(ctx, req); !errs.Is(err, errs.Conflict("")) {
		t.Fatal(err)
	}
	decision := &marketing.FlashDecision{Id: id, Reason: new("价格不合适")}
	for range 2 {
		if _, err := f.s.DecideFlash(ctx, decision); err != nil {
			t.Fatal(err)
		}
	}
	if f.inventory.normal != 1000 {
		t.Fatal(f.inventory.normal)
	}
	v, err := f.s.SubmitShopFlash(ctx, req)
	if err != nil || v.Id == id || v.Status != "pending" {
		t.Fatalf("重新报名 %+v %v", v, err)
	}
	if _, err := f.s.DecideFlash(ctx, &marketing.FlashDecision{Id: v.Id, Approve: true}); err != nil {
		t.Fatal(err)
	}
	page := &marketing.ShopTemplatePage{ShopId: 9, Limit: 1, Offset: 1}
	rows, err := f.s.ListShopFlashRegistrations(ctx, page)
	if err != nil || rows.Total != 2 || len(rows.Items) != 1 || rows.Items[0].RejectReason != "价格不合适" || rows.Items[0].Status != "rejected" {
		t.Fatalf("历史报名 %+v %v", rows, err)
	}
	page.Offset = 0
	ss, err := f.s.ListShopFlashSessions(ctx, page)
	if err != nil || ss.Items[0].GetRegistered() != 2 {
		t.Fatalf("场次 %+v %v", ss, err)
	}
	page.ShopId = 20
	rows, err = f.s.ListShopFlashRegistrations(ctx, page)
	if err != nil || rows.Total != 0 {
		t.Fatalf("跨店 %+v %v", rows, err)
	}
	ops, err := f.s.ListSessionRegistrations(ctx, &marketing.SessionRegistrationPage{SessionId: session, Limit: 1})
	if err != nil || len(ops.Items) != 1 || ops.Items[0].Status != "approved" {
		t.Fatalf("运营报名 %+v %v", ops, err)
	}
}

func TestAllocatingRegistrationIsNotAuditable(t *testing.T) {
	f := newFlashFixture(t)
	ctx := t.Context()
	id, in := f.register(t, 3, 1)
	if _, err := f.s.db.Exec("UPDATE flash_activity_sku SET status='allocating' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	page, err := f.s.ListSessionRegistrations(ctx, &marketing.SessionRegistrationPage{SessionId: in.SessionId, Limit: 1})
	if err != nil || page.Items[0].Status != "allocating" {
		t.Fatalf("%+v %v", page, err)
	}
	if _, err := f.s.DecideFlash(ctx, &marketing.FlashDecision{Id: id, Approve: true}); !errs.Is(err, errs.Conflict("")) {
		t.Fatal(err)
	}
}
