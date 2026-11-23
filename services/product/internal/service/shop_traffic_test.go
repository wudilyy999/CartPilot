package service

import (
	"bytes"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/shopmetrics"
	"golang.org/x/sync/errgroup"
)

func TestShopVisitsConcurrencySourceAndScope(t *testing.T) {
	s := newService(t)
	today := time.Now().In(shopmetrics.Shanghai)
	day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, shopmetrics.Shanghai)
	w := &shopstats.Window{ShopId: 10, FromMs: day.UnixMilli(), UntilMs: day.AddDate(0, 0, 1).UnixMilli()}
	record := func(id int64, visitor byte, source string) error {
		_, err := s.RecordProductVisit(t.Context(), &shopstats.Visit{SpuId: id, VisitorHash: bytes.Repeat([]byte{visitor}, 32), Source: source})
		return err
	}
	if err := record(101, 1, "search"); err != nil {
		t.Fatal(err)
	}
	var g errgroup.Group
	for i := range 8 {
		g.Go(func() error { return record(int64(100+i%2), 1, "feed") })
	}
	if err := g.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := record(100, 2, "shop"); err != nil {
		t.Fatal(err)
	}
	if err := record(102, 1, "direct"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM shop_product_visit").Scan(&n); err != nil || n != 4 {
		t.Fatalf("商品每日去重 %d %v", n, err)
	}
	assertCounts := func(shop int64, want map[string]int64) {
		t.Helper()
		w.ShopId = shop
		out, err := s.GetShopTraffic(t.Context(), w)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Items) != len(want) {
			t.Fatalf("店 %d 访客 %v", shop, out)
		}
		for _, v := range out.Items {
			if v.Date != day.Format(time.DateOnly) || want[v.Source] != v.Visitors {
				t.Fatalf("归属或首次来源错误 %v", v)
			}
		}
	}
	assertCounts(10, map[string]int64{"search": 1, "shop": 1})
	assertCounts(20, map[string]int64{"direct": 1})
	w.UntilMs = w.FromMs
	assertCounts(10, nil)
	if _, err := s.db.Exec("UPDATE shop SET status='frozen' WHERE id=20"); err != nil {
		t.Fatal(err)
	}
	if record(102, 3, "direct") == nil || record(999, 1, "direct") == nil || record(100, 1, "unknown") == nil {
		t.Fatal("无效商品、店铺或来源应被拒绝")
	}
}
