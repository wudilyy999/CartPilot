package service

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestShopPaidTodayAcrossShardsAndBeijingMidnight(t *testing.T) {
	s, _, router := newService(t, nil)
	ctx := context.Background()
	// UTC 日期仍是 18 日，北京已是 19 日 00:30。
	now := time.Date(2026, 11, 18, 16, 30, 0, 0, time.UTC)
	midnight := now.Add(-30 * time.Minute)
	yesterday := midnight.Add(-24 * time.Hour)
	oldest := midnight.Add(-13 * 24 * time.Hour)
	const shopID = int64(101)
	for i, row := range []struct {
		shard  int
		shop   int64
		status string
		cents  int64
		paid   any
		hidden any
	}{
		{0, shopID, statusPaid, 9999, oldest.Add(-time.Millisecond), nil},
		{63, shopID, statusPaid, 30, oldest, nil},
		{63, shopID, statusPaid, 20, yesterday.Add(-time.Millisecond), nil},
		{0, shopID, statusPaid, 40, yesterday, nil},
		{63, shopID, statusShipped, 50, now.Add(-24*time.Hour - time.Millisecond), nil},
		{0, shopID, statusDone, 60, now.Add(-24 * time.Hour), nil},
		{63, shopID, statusPaid, 70, midnight.Add(-time.Millisecond), nil},
		{0, shopID, statusPaid, 120, midnight, nil},
		{63, shopID, statusDone, 80, now.Add(-time.Millisecond), now},
		{8, shopID, statusShipped, 0, midnight, nil},
		{0, shopID, statusPaid, 9999, now, nil},
		{0, shopID, statusPending, 9999, midnight, nil},
		{0, shopID, statusClosed, 9999, midnight, nil},
		{0, shopID, statusPaid, 9999, nil, nil},
		{63, 102, statusPaid, 9999, midnight, nil},
	} {
		shard := router.ByShard(row.shard)
		_, err := shard.DB.ExecContext(ctx, shard.SQL(`INSERT INTO {shop_order}
(order_no, trade_no, buyer_id, shop_id, status, item_cents, pay_cents, receiver, created_at, paid_at, deleted_at)
VALUES (?, 'test', ?, ?, ?, ?, ?, '{}', ?, ?, ?)`, "shop_order"),
			fmt.Sprintf("test-%d", i), row.shard+64, row.shop, row.status, row.cents, row.cents, oldest.Add(-time.Hour), row.paid, row.hidden)
		if err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.shopPaidToday(ctx, shopID, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Trend) != 14 || got.ReadAtMs != now.UnixMilli() {
		t.Fatalf("趋势点数或查询时刻错误：%+v", got)
	}
	want := map[string][2]int64{
		"2026-11-06": {30, 1}, "2026-11-17": {20, 1},
		"2026-11-18": {220, 4}, "2026-11-19": {200, 3},
	}
	for i, day := range got.Trend {
		date := fmt.Sprintf("2026-11-%02d", 6+i)
		if day.Date != date || [2]int64{day.PayCents, day.Orders} != want[date] {
			t.Fatalf("趋势第 %d 天：%+v，预期 %s %v", i, day, date, want[date])
		}
	}
	if prev := got.YesterdaySamePeriod; prev.Date != "2026-11-18" || prev.PayCents != 90 || prev.Orders != 2 {
		t.Fatalf("昨日 00:00–00:30 聚合错误：%+v", prev)
	}

	atMidnight, err := s.shopPaidToday(ctx, shopID, midnight)
	if err != nil {
		t.Fatal(err)
	}
	if today, prev := atMidnight.Trend[13], atMidnight.YesterdaySamePeriod; today.Date != "2026-11-19" ||
		today.PayCents != 0 || today.Orders != 0 || prev.PayCents != 0 || prev.Orders != 0 {
		t.Fatalf("零点应重置今日和昨日同时段：%+v，%+v", today, prev)
	}
}
