package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/shopmetrics"
)

func TestShopStatisticsAcrossShards(t *testing.T) {
	s, _, router := newService(t, nil)
	start := time.Date(2026, 11, 2, 0, 0, 0, 0, shopmetrics.Shanghai).UTC()
	end := start.Add(24 * time.Hour)
	w := &shopstats.Window{ShopId: 10, FromMs: start.UnixMilli(), UntilMs: end.UnixMilli()}
	for i, row := range []struct {
		shard                   int
		shop, spu, units, price int
		state                   string
		at                      time.Time
	}{
		{1, 10, 100, 2, 300, statusPaid, start}, {63, 10, 100, 2, 100, statusDone, end.Add(-time.Millisecond)},
		{1, 10, 200, 1, 500, statusShipped, start}, {1, 20, 200, 1, 900, statusPaid, start},
		{0, 10, 100, 1, 900, statusPending, start}, {0, 10, 100, 1, 900, statusPaid, end},
		{0, 10, 100, 1, 900, statusPaid, start.Add(-time.Millisecond)},
	} {
		shard := router.ByShard(row.shard)
		no := fmt.Sprintf("stats-%d", i)
		_, err := shard.DB.Exec(shard.SQL("INSERT INTO {shop_order}(order_no,trade_no,buyer_id,shop_id,status,item_cents,pay_cents,receiver,created_at,paid_at) VALUES (?,'T',?,?,?,?,?,'{}',?,?)", "shop_order"), no, row.shard+64, row.shop, row.state, row.price, row.price+20, row.at, row.at)
		if err != nil {
			t.Fatal(err)
		}
		_, err = shard.DB.Exec(shard.SQL("INSERT INTO {order_item}(id,order_no,buyer_id,sku_id,spu_id,title,image,price_cents,quantity,pay_cents) VALUES(?,?,?,?,?,?,?,100,?,?)", "order_item"), i+1, no, row.shard+64, row.spu, row.spu, no, no, row.units, row.price)
		if err != nil {
			t.Fatal(err)
		}
	}
	paid, err := s.GetShopPaidDays(t.Context(), w)
	if err != nil || len(paid.Items) != 1 || paid.Items[0].Date != "2026-11-02" || paid.Items[0].Orders != 3 || paid.Items[0].PayCents != 960 {
		t.Fatalf("分片支付日汇总 %v %v", paid, err)
	}
	for by, first := range map[string]int64{"sales": 100, "pay_cents": 200} {
		rank, err := s.GetShopProductRanking(t.Context(), &shopstats.RankQuery{Window: w, By: by})
		if err != nil || len(rank.Items) != 2 || rank.Items[0].SpuId != first {
			t.Fatalf("%s 排行 %v %v", by, rank, err)
		}
		for _, item := range rank.Items {
			if item.SpuId == 100 && (item.Sales != 4 || item.PayCents != 400 || item.Title != "stats-1" || item.Image != "stats-1") {
				t.Fatalf("跨分片商品快照 %v", item)
			}
		}
	}
	if _, err := s.GetShopProductRanking(t.Context(), &shopstats.RankQuery{Window: w, By: "total"}); err == nil {
		t.Fatal("接受了无效排序")
	}
}
