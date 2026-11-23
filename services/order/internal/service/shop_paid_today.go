package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/sharding"
)

const shopPaidDays = 14

var beijing = time.FixedZone("UTC+08:00", 8*60*60)

func (s *Service) GetShopPaidToday(ctx context.Context, req *order.ShopPaidTodayReq) (*order.ShopPaidToday, error) {
	if req.GetShopId() <= 0 {
		return nil, errs.InvalidField("shop_id", "店铺 ID 不合法")
	}
	return s.shopPaidToday(ctx, req.GetShopId(), time.Now())
}

func (s *Service) shopPaidToday(ctx context.Context, shopID int64, now time.Time) (*order.ShopPaidToday, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	asOf := now.In(beijing).Truncate(time.Millisecond)
	today := time.Date(asOf.Year(), asOf.Month(), asOf.Day(), 0, 0, 0, 0, beijing)
	oldest := today.AddDate(0, 0, 1-shopPaidDays)
	yesterday := today.AddDate(0, 0, -1)
	result := &order.ShopPaidToday{
		Trend:               make([]*order.ShopPaidDay, shopPaidDays),
		YesterdaySamePeriod: &order.ShopPaidDay{Date: yesterday.Format(time.DateOnly)},
		ReadAtMs:            asOf.UnixMilli(),
	}
	for i := range result.Trend {
		result.Trend[i] = &order.ShopPaidDay{Date: oldest.AddDate(0, 0, i).Format(time.DateOnly)}
	}

	// DATETIME 存 UTC。以北京时间首日零点对应的 UTC 时刻为原点，满 24 小时进一格。
	const aggregate = `SELECT TIMESTAMPDIFF(DAY, ?, paid_at) AS day_index,
paid_at >= ? AND paid_at < ? AS is_previous, SUM(pay_cents), COUNT(*)
FROM {shop_order}
WHERE shop_id = ? AND paid_at >= ? AND paid_at < ? AND status IN (?, ?, ?)
GROUP BY day_index, is_previous`
	argsPerShard := []any{oldest.UTC(), yesterday.UTC(), asOf.AddDate(0, 0, -1).UTC(),
		shopID, oldest.UTC(), asOf.UTC(), statusPaid, statusShipped, statusDone}
	byDB := map[*sql.DB][]sharding.Shard{}
	for _, shard := range s.router.All() {
		byDB[shard.DB] = append(byDB[shard.DB], shard)
	}
	for db, shards := range byDB {
		parts := make([]string, 0, len(shards))
		args := make([]any, 0, len(shards)*len(argsPerShard))
		for _, shard := range shards {
			parts = append(parts, shard.SQL(aggregate, "shop_order"))
			args = append(args, argsPerShard...)
		}
		rows, err := db.QueryContext(ctx, strings.Join(parts, " UNION ALL "), args...)
		if err != nil {
			return nil, fmt.Errorf("order: 统计店铺支付: %w", err)
		}
		for rows.Next() {
			var day int
			var previous bool
			var cents, orders int64
			if err := rows.Scan(&day, &previous, &cents, &orders); err != nil {
				return nil, errors.Join(err, rows.Close())
			}
			result.Trend[day].PayCents += cents
			result.Trend[day].Orders += orders
			if previous {
				result.YesterdaySamePeriod.PayCents += cents
				result.YesterdaySamePeriod.Orders += orders
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	return result, nil
}
