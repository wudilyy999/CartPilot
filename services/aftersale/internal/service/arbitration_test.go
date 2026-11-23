package service

import (
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/google/uuid"
)

func TestPlatformRulingAndRefundReplay(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	input := createReq(typeRefundOnly, 700)
	input.AmountCents = 700
	v, err := f.s.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Reject(ctx, &aftersale.ShopReq{AsNo: v.AsNo, ShopId: shopID, Reason: ptr("商家说明")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Escalate(ctx, &aftersale.BuyerReq{AsNo: v.AsNo, BuyerId: buyerID, Note: ptr("申请平台介入")}); err != nil {
		t.Fatal(err)
	}
	list, err := f.s.ListArbitrations(ctx, &aftersale.ArbitrationReq{Status: "pending", Page: 1, PageSize: 20})
	if err != nil || list.Total != 1 || list.Items[0].MerchantClaim != "商家说明" || list.Items[0].IsSetRuling() {
		t.Fatalf("待仲裁列表 %v %v", list, err)
	}
	req := &aftersale.RulingReq{AsNo: v.AsNo, Decision: "buyer_partial", AmountCents: 700, Reason: "按证据裁决", OperationId: uuid.NewString()}
	if _, err := f.s.Rule(ctx, req); !isCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("部分退款不得等于或超过申请金额: %v", err)
	}
	req.AmountCents = 350
	for range 2 {
		out, err := f.s.Rule(ctx, req)
		if err != nil || out.Status != stRefunded || out.AmountCents != 350 {
			t.Fatalf("仲裁退款 %v %v", out, err)
		}
	}
	if f.r.count("refund") != 1 {
		t.Fatal("同一裁决重放不能重复退款")
	}
	list, err = f.s.ListArbitrations(ctx, &aftersale.ArbitrationReq{Status: "ruled", Page: 1, PageSize: 20})
	if err != nil || list.Total != 1 || list.Items[0].GetRequestedCents() != 700 || list.Items[0].GetRuledCents() != 350 {
		t.Fatalf("已裁决列表 %v %v", list, err)
	}
	req.OperationId = uuid.NewString()
	if _, err := f.s.Rule(ctx, req); !isCode(err, "CONFLICT") {
		t.Fatalf("已裁决不能另写一次裁决: %v", err)
	}
}
