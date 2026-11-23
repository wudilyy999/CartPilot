package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func TestDeliverySchedulesAutoReceiptAndDefersActiveAftersale(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	trade := f.place(t, "auto-receipt")
	if err := f.s.markPaid(ctx, trade.GetTradeNo(), "payment-auto-receipt", trade.GetPayCents(), time.Now()); err != nil {
		t.Fatal(err)
	}
	no := trade.GetOrders()[0].GetOrderNo()
	other := trade.GetOrders()[1].GetOrderNo()
	var live []*aftersale.Aftersale
	checkingReceipt := false
	f.s.LatestShipmentAftersales = func(_ context.Context, req *aftersale.LatestByItemsReq) (*aftersale.AftersaleList, error) {
		if req.GetBuyerId() != buyer || len(req.GetOrderItemIds()) == 0 || (checkingReceipt && len(req.GetOrderItemIds()) != 1) {
			t.Errorf("核对售后未绑定订单买家和订单行: %+v", req)
		}
		return &aftersale.AftersaleList{Items: live}, nil
	}
	for i, ord := range trade.GetOrders() {
		if _, err := f.s.ShipShopOrder(ctx, &order.ShipShopOrderReq{ShopId: ord.GetShopId(), OrderNo: ord.GetOrderNo(),
			Carrier: "sf", WaybillNo: fmt.Sprintf("SF1234567%d", i)}); err != nil {
			t.Fatal(err)
		}
	}

	checkingReceipt = true
	signedAt := time.Now().UTC().Add(-8 * 24 * time.Hour).Truncate(time.Millisecond)
	delivery := func(no, waybill string, at time.Time) mq.Envelope {
		return mq.Envelope{EventType: "logistics.delivered", Data: json.RawMessage(fmt.Sprintf(
			`{"order_no":%q,"carrier":"sf","waybill_no":%q,"event_time_ms":%d}`, no, waybill, at.UnixMilli()))}
	}
	if err := f.s.HandleEvent(ctx, delivery(no, "SF12345671", signedAt)); !errors.Is(err, mq.ErrPermanent) {
		t.Fatalf("不同运单的签收必须拒绝: %v", err)
	}
	shard := f.s.router.ByBuyer(buyer)
	state := func(no string) (string, sql.NullTime) {
		t.Helper()
		var status string
		var at sql.NullTime
		if err := shard.DB.QueryRow(shard.SQL(`SELECT status, auto_confirm_at FROM {shop_order} WHERE order_no=?`, "shop_order"), no).Scan(&status, &at); err != nil {
			t.Fatal(err)
		}
		return status, at
	}
	if status, at := state(no); status != "shipped" || at.Valid {
		t.Fatalf("运单校验失败不应改订单: %q %v", status, at)
	}
	event := delivery(no, "SF12345670", signedAt)
	if err := f.s.HandleEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	if err := f.s.HandleEvent(ctx, delivery(other, "SF12345671", time.Now())); err != nil {
		t.Fatal(err)
	}
	if status, at := state(no); status != "shipped" || !at.Time.Equal(signedAt.Add(7*24*time.Hour)) {
		t.Fatalf("应按原签收发生时间加七天: %q %v", status, at)
	}
	due := func(active int) {
		t.Helper()
		if _, err := shard.DB.Exec(shard.SQL(`UPDATE {shop_order} SET aftersale_active=?, auto_confirm_at=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE order_no=?`, "shop_order"), active, no); err != nil {
			t.Fatal(err)
		}
	}
	// 先模拟售后投影已到，再模拟真实售后先到、opened 尚未投影。
	for _, projected := range []int{1, 0} {
		due(projected)
		if projected == 0 {
			live = []*aftersale.Aftersale{{Type: "return_refund", Status: "returning"}}
		}
		if n, err := f.s.ConfirmDueReceipts(ctx, 2); err != nil || n != 0 {
			t.Fatalf("有售后必须顺延: %d, %v", n, err)
		}
		status, deferred := state(no)
		if status != "shipped" || !deferred.Time.After(time.Now().Add(59*time.Minute)) {
			t.Fatalf("售后阶段应顺延一小时: %q %v", status, deferred)
		}
		if err := f.s.HandleEvent(ctx, event); err != nil {
			t.Fatal(err)
		}
		if _, after := state(no); after != deferred {
			t.Fatalf("签收重放不能覆盖顺延: %v, %v", deferred, after)
		}
	}

	live = nil
	due(0)
	var executions sync.WaitGroup
	for range 2 {
		executions.Go(func() {
			if _, err := f.s.ConfirmDueReceipts(ctx, 2); err != nil {
				t.Errorf("并发自动确认: %v", err)
			}
		})
	}
	executions.Wait()
	if status, at := state(other); status != "shipped" || !at.Valid {
		t.Fatalf("未到期订单不得自动确认: %q %v", status, at)
	}
	if _, err := f.s.ConfirmReceipt(ctx, &order.OrderRef{OrderNo: no, BuyerId: buyer}); err != nil {
		t.Fatalf("自动确认后手动重试应幂等: %v", err)
	}
	if err := f.s.HandleEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	if status, at := state(no); status != "completed" || at.Valid {
		t.Fatalf("签收重放不能改回已完成订单: %q %v", status, at)
	}
	var count int
	if err := shard.DB.QueryRow(`SELECT COUNT(*) FROM outbox WHERE tag='completed' AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.data.order_no'))=?`, no).Scan(&count); err != nil || count != 1 {
		t.Fatalf("完成事件应只有一条: %d, %v", count, err)
	}
	if err := shard.DB.QueryRow(shard.SQL(`SELECT COUNT(*) FROM {order_status_log} WHERE order_no=? AND to_status='completed' AND actor='system'`, "order_status_log"), no).Scan(&count); err != nil || count != 1 {
		t.Fatalf("应只留一条系统确认履约记录: %d, %v", count, err)
	}
}
