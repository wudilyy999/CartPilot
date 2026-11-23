package service

import (
	"context"

	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/shopmetrics"
)

func (s *Service) GetShopRefundDays(ctx context.Context, req *shopstats.Window) (*shopstats.RefundDays, error) {
	start, end, err := shopmetrics.Bounds(req)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DATE_FORMAT(updated_at+INTERVAL 8 HOUR,'%Y-%m-%d'),SUM(amount_cents) FROM aftersale
 WHERE shop_id=? AND status='refunded' AND updated_at>=? AND updated_at<? GROUP BY 1`, req.ShopId, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := &shopstats.RefundDays{Items: []*shopstats.RefundDay{}}
	for rows.Next() {
		day := new(shopstats.RefundDay)
		if err := rows.Scan(&day.Date, &day.Cents); err != nil {
			return nil, err
		}
		result.Items = append(result.Items, day)
	}
	return result, rows.Err()
}
