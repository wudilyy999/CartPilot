package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/sharding"
	"github.com/Zesadv7/voyacart-agent/pkg/shopmetrics"
)

// 同物理库的各分表合并查询，再跨物理库归并；榜单须在全店汇总后截取前十。
func (s *Service) queryShopPaid(ctx context.Context, w *shopstats.Window, selectSQL string, consume func(*sql.Rows) error) error {
	start, end, err := shopmetrics.Bounds(w)
	if err != nil {
		return err
	}
	byDB := map[*sql.DB][]sharding.Shard{}
	for _, shard := range s.ReadRouter.All() {
		byDB[shard.DB] = append(byDB[shard.DB], shard)
	}
	for db, shards := range byDB {
		parts := make([]string, 0, len(shards))
		var args []any
		for _, shard := range shards {
			parts = append(parts, shard.SQL(selectSQL, "shop_order", "order_item"))
			args = append(args, w.ShopId, start, end, statusPaid, statusShipped, statusDone)
		}
		rows, err := db.QueryContext(ctx, strings.Join(parts, " UNION ALL "), args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			if err := consume(rows); err != nil {
				return errors.Join(err, rows.Close())
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
	}
	return nil
}

const paidScope = " WHERE o.shop_id=? AND o.paid_at>=? AND o.paid_at<? AND o.status IN (?,?,?) "

func (s *Service) GetShopPaidDays(ctx context.Context, w *shopstats.Window) (*shopstats.PaidDays, error) {
	totals := map[string]*shopstats.PaidDay{}
	err := s.queryShopPaid(ctx, w, `SELECT DATE_FORMAT(o.paid_at+INTERVAL 8 HOUR,'%Y-%m-%d') AS day,SUM(o.pay_cents),COUNT(*) FROM {shop_order} o`+paidScope+"GROUP BY day", func(rows *sql.Rows) error {
		var d string
		var cents, count int64
		if err := rows.Scan(&d, &cents, &count); err != nil {
			return err
		}
		if totals[d] == nil {
			totals[d] = &shopstats.PaidDay{Date: d}
		}
		totals[d].PayCents += cents
		totals[d].Orders += count
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := &shopstats.PaidDays{Items: make([]*shopstats.PaidDay, 0, len(totals))}
	for _, v := range totals {
		out.Items = append(out.Items, v)
	}
	slices.SortFunc(out.Items, func(a, b *shopstats.PaidDay) int { return cmp.Compare(a.Date, b.Date) })
	return out, nil
}

func (s *Service) GetShopProductRanking(ctx context.Context, req *shopstats.RankQuery) (*shopstats.Ranking, error) {
	if req.By != "sales" && req.By != "pay_cents" {
		return nil, errs.InvalidField("by", "排序字段无效")
	}
	totals := map[int64]*shopstats.RankedProduct{}
	newest := map[int64]int64{}
	err := s.queryShopPaid(ctx, req.Window, `SELECT i.spu_id,i.title,i.image,MAX(i.id),SUM(i.quantity),SUM(i.pay_cents)
 FROM {shop_order} o JOIN {order_item} i ON i.order_no=o.order_no`+paidScope+"GROUP BY i.spu_id,i.title,i.image", func(rows *sql.Rows) error {
		var row shopstats.RankedProduct
		var latest int64
		if err := rows.Scan(&row.SpuId, &row.Title, &row.Image, &latest, &row.Sales, &row.PayCents); err != nil {
			return err
		}
		total := totals[row.SpuId]
		if total == nil {
			total = &shopstats.RankedProduct{SpuId: row.SpuId}
			totals[row.SpuId] = total
		}
		if latest > newest[row.SpuId] {
			total.Title, total.Image = row.Title, row.Image
			newest[row.SpuId] = latest
		}
		total.PayCents += row.PayCents
		total.Sales += row.Sales
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := &shopstats.Ranking{Items: make([]*shopstats.RankedProduct, 0, len(totals))}
	for _, v := range totals {
		out.Items = append(out.Items, v)
	}
	slices.SortFunc(out.Items, func(a, b *shopstats.RankedProduct) int {
		av, bv := a.PayCents, b.PayCents
		if req.By == "sales" {
			av, bv = a.Sales, b.Sales
		}
		return cmp.Or(cmp.Compare(bv, av), cmp.Compare(a.SpuId, b.SpuId))
	})
	out.Items = out.Items[:min(10, len(out.Items))]
	return out, nil
}
