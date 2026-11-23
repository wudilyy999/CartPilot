package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

type FreightTemplates interface {
	GetShippingTemplate(context.Context, *merchant.ByIdReq) (*merchant.ShippingTemplate, error)
}

type freightGroup struct {
	shopID, templateID int64
	itemCents          int64
	quantity, weightG  int64
	missingWeight      bool
}

func (f freightGroup) calculate(template *merchant.ShippingTemplateInput, region string) (int64, error) {
	var excluded []string
	if err := json.Unmarshal([]byte(template.GetExcludedRegions()), &excluded); err != nil {
		return 0, fmt.Errorf("order: 读取不配送地区: %w", err)
	}
	for _, name := range excluded {
		name = strings.TrimSpace(name)
		blocked := name != "" && strings.HasPrefix(region, name)
		if name == "港澳台" {
			for _, part := range []string{"香港", "澳门", "澳門", "台湾", "臺灣", "台灣"} {
				blocked = blocked || strings.HasPrefix(region, part)
			}
		}
		if blocked {
			return 0, errs.Business("REGION_UNDELIVERABLE", "有商品无法配送到当前收货地区").With("shop_id", fmt.Sprint(f.shopID))
		}
	}
	if threshold := template.GetFreeThresholdCents(); threshold > 0 && f.itemCents >= threshold {
		return 0, nil
	}
	var rules struct {
		FirstUnit  float64 `json:"first_unit"`
		ExtraUnit  float64 `json:"extra_unit"`
		FirstCents int64   `json:"first_cents"`
		ExtraCents int64   `json:"extra_cents"`
	}
	if err := json.Unmarshal([]byte(template.GetRules()), &rules); err != nil {
		return 0, fmt.Errorf("order: 读取运费规则: %w", err)
	}
	multiplier, quantity := float64(1), f.quantity
	switch template.GetChargeBy() {
	case "weight":
		if f.missingWeight {
			return 0, errs.Business("SHIPPING_WEIGHT_REQUIRED", "有商品缺少运费所需的重量，请联系商家")
		}
		multiplier, quantity = 1000, f.weightG
	case "quantity":
	default:
		return 0, fmt.Errorf("order: 无法识别计费方式 %q", template.GetChargeBy())
	}
	first, extra := rules.FirstUnit*multiplier, rules.ExtraUnit*multiplier
	if first < 1 || extra < 1 || first > math.MaxInt32 || extra > math.MaxInt32 ||
		math.Abs(first-math.Round(first)) > 1e-7 || math.Abs(extra-math.Round(extra)) > 1e-7 ||
		rules.FirstCents < 0 || rules.ExtraCents < 0 {
		return 0, fmt.Errorf("order: 运费模板 %d 的首续规则非法", f.templateID)
	}
	remaining := max(0, quantity-int64(math.Round(first)))
	unit := int64(math.Round(extra))
	steps := (remaining + unit - 1) / unit
	const maxFeeCents = 100_000_000
	if rules.FirstCents > maxFeeCents || steps > 0 && rules.ExtraCents > (maxFeeCents-rules.FirstCents)/steps {
		return 0, errs.Business("SHIPPING_FEE_LIMIT", "计算出的运费超过平台限额，请联系商家")
	}
	return rules.FirstCents + rules.ExtraCents*steps, nil
}

func (f freightGroup) quote(ctx context.Context, templates FreightTemplates, region string) (int64, error) {
	// 平台早期精选商品没有模板，继续采用上线时展示的包邮规则。
	if f.templateID == 0 {
		if f.itemCents >= freeShippingCents {
			return 0, nil
		}
		return shippingCents, nil
	}
	if templates == nil {
		return 0, errs.Degraded("shipping_templates")
	}
	template, err := templates.GetShippingTemplate(ctx, &merchant.ByIdReq{Id: f.templateID})
	if err != nil {
		return 0, err
	}
	if template.GetInput().GetShopId() != f.shopID {
		return 0, fmt.Errorf("order: 运费模板 %d 不属于店铺 %d", f.templateID, f.shopID)
	}
	return f.calculate(template.GetInput(), region)
}
