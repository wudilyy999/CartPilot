package service

import (
	"fmt"
	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"testing"
	"time"
)

func TestReturnStockChoiceAndTradeRefundTotal(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	for i, restock := range []bool{true, false} {
		r := createReq(typeReturn, int64(i+1))
		r.Quantity = 2
		r.AmountCents = 3000
		r.OrderNo = fmt.Sprintf("O%d", i)
		a, err := f.s.Create(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		shop := &aftersale.ShopReq{AsNo: a.AsNo, ShopId: shopID, ReturnAddress: ptr("地址"), Restock: &restock}
		if _, err := f.s.Approve(ctx, shop); err != nil {
			t.Fatal(err)
		}
		bill := fmt.Sprintf("SF1234567%d", i)
		if _, err := f.s.SubmitReturn(ctx, &aftersale.ReturnShipmentReq{AsNo: a.AsNo, BuyerId: buyerID, Carrier: "sf", WaybillNo: bill}); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			row, err := f.s.ConfirmReturn(ctx, shop)
			if err != nil || row.GetStatus() != stRefunded {
				t.Fatalf("重复手动确认 %v, %v", row, err)
			}
		}
		if err := deliverForTest(t, f, a.AsNo, "sf", bill, time.Now()); err != nil {
			t.Fatal(err)
		}
		other := !restock
		shop.Restock = &other
		if _, err := f.s.ConfirmReturn(ctx, shop); !errs.Is(err, errs.IdempotencyReused) {
			t.Fatalf("重放改变入库决定 %v", err)
		}
		latest, err := f.s.LatestByItems(ctx, &aftersale.LatestByItemsReq{BuyerId: buyerID, OrderItemIds: []int64{r.OrderItemId}})
		if err != nil || len(latest.Items) != 1 || latest.Items[0].GetReceivedQuantity() != 2 {
			t.Fatalf("累计实物件数 %v %v", latest, err)
		}
		if _, err := f.s.Create(ctx, r); !isCode(err, "QUANTITY_EXCEEDED") {
			t.Fatalf("剩余实付可退、实物已全部退回: %v", err)
		}
	}
	var n, q int
	var sku, shop, trade string
	if err := f.s.db.QueryRow(`SELECT COUNT(*),MAX(payload->>'$.data.sku_id'),MAX(payload->>'$.data.shop_id'),MAX(payload->>'$.data.trade_no'),MAX(payload->>'$.data.quantity') FROM outbox WHERE tag='return_received'`).Scan(&n, &sku, &shop, &trade, &q); err != nil || n != 1 || q != 2 || sku != "9" || shop != "5" || trade != "T1" {
		t.Fatalf("入库事件 %d/%d %s %s %s %v", n, q, sku, shop, trade, err)
	}
	var maxRefund int
	if err := f.s.db.QueryRow(`SELECT COUNT(*), MAX(CAST(payload->>'$.data.refunded_cents' AS UNSIGNED)) FROM outbox WHERE tag='refund_total' AND sharding_key='T1'`).Scan(&n, &maxRefund); err != nil || n != 2 || maxRefund != 6000 {
		t.Fatalf("分单退款累计 %d/%d %v", n, maxRefund, err)
	}
}
