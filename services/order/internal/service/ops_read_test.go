package service

import (
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
)

func TestOpsReadSearchAndDashboard(t *testing.T) {
	f := newCheckout(t)
	trade := f.place(t, "ops-list")
	first := trade.Orders[0]
	ctx := t.Context()
	now := time.Now().UTC()
	shard := f.s.router.ByBuyer(buyer)
	if _, err := shard.DB.ExecContext(ctx, shard.SQL(`UPDATE {shop_order} SET status='paid',paid_at=? WHERE order_no=?`, "shop_order"), now.Add(-time.Second), first.OrderNo); err != nil {
		t.Fatal(err)
	}
	page, err := f.s.ListOpsOrders(ctx, &order.OpsOrdersReq{FromMs: now.Add(-time.Hour).UnixMilli(), ToMs: now.Add(time.Hour).UnixMilli(),
		Page: 1, PageSize: 1, BuyerId: new(int64(buyer)), ShopId: &first.ShopId})
	if err != nil || page.GetTotal() != 1 || len(page.GetItems()) != 1 || page.Items[0].OrderNo != first.OrderNo || page.Items[0].BuyerMasked != "138****5678" {
		t.Fatalf("运营订单范围或脱敏错误 %+v %v", page, err)
	}
	dash, err := f.s.GetOpsOrderDashboard(ctx, &order.OpsDashboardReq{ReadAtMs: now.UnixMilli()})
	if err != nil || len(dash.GetMinutes()) != 60 || dash.GmvTodayCents != first.PayCents || dash.OrdersToday != int64(len(trade.Orders)) ||
		dash.CreatedTradesToday != 1 || dash.PaidTradesToday != 0 {
		t.Fatalf("看板未使用订单和交易实值 %+v %v", dash, err)
	}
}
