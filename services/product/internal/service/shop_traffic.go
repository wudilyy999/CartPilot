package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/shopmetrics"
)

func (s *Service) RecordProductVisit(ctx context.Context, req *shopstats.Visit) (*product.Empty, error) {
	if req.SpuId <= 0 || len(req.VisitorHash) != 32 || shopmetrics.SourceLabel(req.Source) == "" {
		return nil, errs.Invalid("商品访问标记无效")
	}
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		var shop int64
		err := tx.QueryRowContext(ctx, `SELECT p.shop_id FROM spu p JOIN shop sh ON sh.id=p.shop_id WHERE p.id=? AND p.status='on_sale' AND sh.status='active' FOR SHARE`, req.SpuId).Scan(&shop)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO shop_product_visit(shop_id,visit_day,visitor_hash,spu_id,first_seen_at,source)
 VALUES (?,DATE(UTC_TIMESTAMP(6)+INTERVAL 8 HOUR),UNHEX(SHA2(CONCAT(DATE(UTC_TIMESTAMP(6)+INTERVAL 8 HOUR),?),256)),?,UTC_TIMESTAMP(6),?) ON DUPLICATE KEY UPDATE spu_id=shop_product_visit.spu_id`, shop, req.VisitorHash, req.SpuId, req.Source)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &product.Empty{}, nil
}

func (s *Service) GetShopTraffic(ctx context.Context, w *shopstats.Window) (*shopstats.Traffic, error) {
	from, end, err := shopmetrics.Bounds(w)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DATE_FORMAT(visit_day,'%Y-%m-%d'),source,COUNT(*) FROM
 (SELECT visit_day,source,ROW_NUMBER() OVER(PARTITION BY visit_day,visitor_hash ORDER BY first_seen_at,id) AS pos
 FROM shop_product_visit WHERE shop_id=? AND visit_day BETWEEN ? AND ? AND first_seen_at>=? AND first_seen_at<?) visits
 WHERE pos=1 GROUP BY visit_day,source ORDER BY visit_day,source`, w.ShopId, from.In(shopmetrics.Shanghai).Format(time.DateOnly), end.In(shopmetrics.Shanghai).Format(time.DateOnly), from, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &shopstats.Traffic{Items: []*shopstats.TrafficCount{}}
	for rows.Next() {
		v := new(shopstats.TrafficCount)
		if err := rows.Scan(&v.Date, &v.Source, &v.Visitors); err != nil {
			return nil, err
		}
		out.Items = append(out.Items, v)
	}
	return out, rows.Err()
}
