package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// ListShopStockInsights 按库存归属翻页，每页只为本店未退役的规格汇总近 30 天已确认销量。
func (s *Service) ListShopStockInsights(ctx context.Context, req *inventory.ShopStockInsightReq) (*inventory.ShopStockInsightResp, error) {
	limit := int(req.GetLimit())
	if req.GetShopId() <= 0 || req.GetAsOfMs() <= 0 || req.GetAfterSkuId() < 0 || limit < 1 || limit > 500 {
		return nil, errs.Invalid("店铺、核对时间、规格游标或每页条数不合法")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sku_id, available, alert_threshold
FROM sku_stock WHERE shop_id=? AND sku_id>? AND NOT retired ORDER BY sku_id LIMIT ?`, req.GetShopId(), req.GetAfterSkuId(), limit+1)
	if err != nil {
		return nil, fmt.Errorf("inventory: 查询店铺库存提醒: %w", err)
	}
	defer rows.Close()
	resp := &inventory.ShopStockInsightResp{Items: []*inventory.ShopStockInsightRow{}}
	for rows.Next() {
		var row inventory.ShopStockInsightRow
		if err := rows.Scan(&row.SkuId, &row.Available, &row.AlertThreshold); err != nil {
			return nil, err
		}
		resp.Items = append(resp.Items, &row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(resp.Items) == 0 {
		return resp, nil
	}
	if len(resp.Items) > limit {
		resp.Items, resp.HasMore = resp.Items[:limit], true
	}

	// 先确定这批规格再查台账，让索引按 SKU、确认类型和时间做范围查询。
	// 秒杀确认不写此台账，退款也不冲减，因此这里是普通订单的毛确认件数。
	at := time.UnixMilli(req.GetAsOfMs()).UTC()
	bySKU := make(map[int64]*inventory.ShopStockInsightRow, len(resp.Items))
	args := make([]any, 0, len(resp.Items)+2)
	for _, row := range resp.Items {
		bySKU[row.SkuId] = row
		args = append(args, row.SkuId)
	}
	args = append(args, at.Add(-30*24*time.Hour), at)
	sales, err := s.db.QueryContext(ctx, `SELECT sku_id, SUM(delta_sold)
FROM stock_ledger WHERE sku_id IN (`+placeholders(len(resp.Items))+`) AND biz_type='confirm' AND created_at>=? AND created_at<?
GROUP BY sku_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("inventory: 汇总近 30 天确认销量: %w", err)
	}
	defer sales.Close()
	for sales.Next() {
		var sku, qty int64
		if err := sales.Scan(&sku, &qty); err != nil {
			return nil, err
		}
		bySKU[sku].ConfirmedUnits = qty
	}
	return resp, sales.Err()
}
