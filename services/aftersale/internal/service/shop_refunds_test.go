package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/shopmetrics"
)

func TestRefundDaysUseTerminalTimeAndShop(t *testing.T) {
	s := newFixture(t).s
	start := time.Date(2026, 11, 2, 0, 0, 0, 0, shopmetrics.Shanghai).UTC()
	end := start.Add(24 * time.Hour)
	for i, row := range []struct {
		shop, amount int
		status       string
		at           time.Time
	}{
		{10, 80, "refunded", start}, {10, 20, "refunded", end.Add(-time.Millisecond)}, {10, 500, "refunding", start},
		{20, 500, "refunded", start}, {10, 500, "refunded", end}, {10, 500, "refunded", start.Add(-time.Millisecond)},
	} {
		_, err := s.db.Exec("INSERT INTO aftersale(as_no,order_no,order_item_id,buyer_id,shop_id,type,status,quantity,amount_cents,deadline_at,created_at,updated_at) VALUES (?,'test',?,1,?,'refund_only',?,1,?,?,?,?)", fmt.Sprintf("stats%d", i), i+1, row.shop, row.status, row.amount, end, start.Add(-24*time.Hour), row.at)
		if err != nil {
			t.Fatal(err)
		}
	}
	out, err := s.GetShopRefundDays(t.Context(), &shopstats.Window{ShopId: 10, FromMs: start.UnixMilli(), UntilMs: end.UnixMilli()})
	if err != nil || len(out.Items) != 1 || out.Items[0].Date != "2026-11-02" || out.Items[0].Cents != 100 {
		t.Fatalf("退款日汇总 %v %v", out, err)
	}
}
