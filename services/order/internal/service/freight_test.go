package service

import (
	"context"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
)

type freightFixture map[int64]*merchant.ShippingTemplateInput

func (f freightFixture) GetShippingTemplate(_ context.Context, req *merchant.ByIdReq) (*merchant.ShippingTemplate, error) {
	return &merchant.ShippingTemplate{Id: req.Id, Input: f[req.Id]}, nil
}

func TestCheckoutQuotesEachShippingTemplate(t *testing.T) {
	quantity := &merchant.ShippingTemplateInput{ShopId: 10, ChargeBy: "quantity",
		ExcludedRegions: `["杭州市","港澳台"]`, FreeThresholdCents: 9000,
		Rules: `{"first_unit":1,"first_cents":500,"extra_unit":2,"extra_cents":100}`}
	weight := &merchant.ShippingTemplateInput{ShopId: 10, ChargeBy: "weight",
		ExcludedRegions: `[]`, Rules: `{"first_unit":1,"first_cents":800,"extra_unit":0.5,"extra_cents":300}`}
	p := &stubProducts{items: map[int64]*product.SkuSnapshot{
		1: snap(1, 1, 10, "甲", 1000, "in_stock", 0),
		2: snap(2, 2, 10, "甲", 2000, "in_stock", 0),
		3: snap(3, 3, 10, "甲", 1000, "in_stock", 0),
		4: snap(4, 4, 20, "乙", 9900, "in_stock", 0),
	}}
	p.items[1].ShippingTemplateId = new(int64(11))
	p.items[2].ShippingTemplateId = new(int64(12))
	p.items[2].WeightG = new(int32(650))
	p.items[3].ShippingTemplateId = new(int64(11))
	box, err := pii.New(map[uint16][]byte{1: make([]byte, 32)}, 1, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := Service{Checkout: &Checkout{Products: p, Coupons: &stubCoupons{}, Addresses: stubAddresses{}, PII: box,
		Freight: freightFixture{11: quantity, 12: weight}}}
	state := &session{BuyerID: buyer, Items: []sessionItem{{1, 2}, {2, 3}, {3, 2}, {4, 1}}}
	if err := s.price(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	// 同模板合并 4 件，首件 500 + 续件 200；1.95kg 首重 800 + 两个续重 600。
	if fee := state.View.GetPrice().GetShippingCents(); fee != 2100 || state.Plan.Shops[0].ShippingCents != fee || state.Plan.Shops[1].ShippingCents != 0 {
		t.Fatalf("结算页和建单计划的运费不符: %d, %+v", fee, state.Plan.Shops)
	}
	initialVersion := state.View.GetVersion()
	quantity.FreeThresholdCents = 4000
	if err := s.price(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	if fee := state.View.GetPrice().GetShippingCents(); fee != 1400 || state.View.GetVersion() == initialVersion {
		t.Fatalf("包邮变更须更新运费和结算版本: %d", fee)
	}
	state.AddressID = 2
	if err := s.price(t.Context(), state); err != nil || state.View.Address != nil || len(state.View.Warnings) == 0 {
		t.Fatalf("不配送地址仍须允许进入结算并选择其他地址: %v", err)
	}
	if _, err := (freightGroup{itemCents: 4000}).calculate(quantity, "香港特别行政区 九龙"); err == nil {
		t.Fatal("排除港澳台必须覆盖具体区域")
	}
}
