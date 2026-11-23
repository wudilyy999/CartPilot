package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (s *Service) GetSku(ctx context.Context, req *product.GetReq) (*product.SkuSnapshot, error) {
	if req.GetId() <= 0 {
		return nil, errs.InvalidField("sku_id", "商品规格不合法")
	}
	result := &product.SkuSnapshot{}
	var available int32
	err := s.db.QueryRowContext(ctx, `SELECT sk.id, sk.spu_id, p.shop_id, p.title, p.main_image, sk.spec, sk.price_cents, sk.available
FROM sku sk JOIN spu p ON p.id=sk.spu_id JOIN shop sh ON sh.id=p.shop_id
WHERE sk.id=? AND sk.status='active' AND p.status='on_sale' AND sh.status='active'`, req.GetId()).
		Scan(&result.SkuId, &result.SpuId, &result.ShopId, &result.Title, &result.Image, &result.Spec, &result.PriceCents, &available)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("product: 查询规格快照: %w", err)
	}
	result.Image = imageURL(result.Image)
	// 与商品详情 listSkus 一致：限购取 [1, 10]，无库存由调用方按库存服务判定，不用 0 表示缺货。
	result.PurchaseLimit = min(max(available, 1), 10)
	return result, nil
}

// GetSkus 结算用批量快照：一次查询带出价格、可售状态、店铺名、重量与类目佣金费率。
// 下架、店铺冻结或不存在的规格不返回，由调用方按缺失判定“商品已失效”。
func (s *Service) GetSkus(ctx context.Context, req *product.GetSkusReq) (*product.SkuSnapshots, error) {
	ids := req.GetSkuIds()
	if len(ids) == 0 || len(ids) > 100 {
		return nil, errs.InvalidField("sku_ids", "规格数须在 1–100")
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sk.id, sk.spu_id, sk.shop_id, p.title, p.main_image, sk.spec, COALESCE(d.spec_dims, '[]'),
  sk.price_cents, sk.available, sk.weight_g, sh.name, c.commission_rate_bp, p.shipping_template_id
FROM sku sk JOIN spu p ON p.id=sk.spu_id JOIN shop sh ON sh.id=p.shop_id JOIN category c ON c.id=p.category_id
LEFT JOIN spu_detail d ON d.spu_id=p.id
WHERE sk.id IN (?`+strings.Repeat(",?", len(ids)-1)+`) AND sk.status='active' AND p.status='on_sale' AND sh.status='active'
ORDER BY sk.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("product: 批量查询规格快照: %w", err)
	}
	defer rows.Close()
	out := &product.SkuSnapshots{Items: []*product.SkuSnapshot{}}
	for rows.Next() {
		var sk product.SkuSnapshot
		var dims []byte
		var available, weight, commission int32
		var template int64
		var shopName string
		if err := rows.Scan(&sk.SkuId, &sk.SpuId, &sk.ShopId, &sk.Title, &sk.Image, &sk.Spec, &dims,
			&sk.PriceCents, &available, &weight, &shopName, &commission, &template); err != nil {
			return nil, err
		}
		label, err := specLabel(sk.Spec, dims)
		if err != nil {
			return nil, err
		}
		state := "in_stock"
		switch {
		case available <= 0:
			state = "out"
		case available <= 10:
			state = "low"
		}
		sk.Image = imageURL(sk.Image)
		sk.PurchaseLimit = min(max(available, 1), 10)
		sk.SpecLabel, sk.StockState, sk.ShopName, sk.WeightG, sk.CommissionRateBp = &label, &state, &shopName, &weight, &commission
		sk.ShippingTemplateId = &template
		out.Items = append(out.Items, &sk)
	}
	return out, rows.Err()
}

// specLabel 按商品规格维度的顺序拼接规格值，如“黑 · 256G”。
func specLabel(spec string, dims []byte) (string, error) {
	var values map[string]string
	if err := json.Unmarshal([]byte(spec), &values); err != nil {
		return "", fmt.Errorf("product: 解析规格: %w", err)
	}
	var order []*product.SpecDim
	if err := json.Unmarshal(dims, &order); err != nil {
		return "", fmt.Errorf("product: 解析规格维度: %w", err)
	}
	parts := make([]string, 0, len(values))
	for _, dim := range order {
		if v, ok := values[dim.Name]; ok {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, " · "), nil
}
