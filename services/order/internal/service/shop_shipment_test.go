package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func TestShipmentOutboxRetriesLogisticsUsingSameWaybill(t *testing.T) {
	calls := 0
	s := &Service{CreateLogisticsShipment: func(_ context.Context, req *logistics.CreateShipmentReq) (*logistics.Shipment, error) {
		calls++
		if req.GetOrderNo() != "O-test" || req.GetCarrier() != "sf" || req.GetWaybillNo() != "SF12345678" {
			t.Fatalf("物流请求没有保留原单和运单：%+v", req)
		}
		if calls == 1 {
			return nil, context.DeadlineExceeded
		}
		return &logistics.Shipment{}, nil
	}}
	ctx := context.Background()
	event := mq.Envelope{EventType: "order.shipped", Data: json.RawMessage(`{"order_no":"O-test","carrier":"sf","waybill_no":"SF12345678"}`)}
	if err := s.HandleEvent(ctx, event); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, mq.ErrPermanent) {
		t.Fatalf("传输失败必须可重投：%v", err)
	}
	if err := s.HandleEvent(ctx, event); err != nil || calls != 2 {
		t.Fatalf("第二次物流调用：次数 %d，错误 %v", calls, err)
	}
	event.Data = json.RawMessage(`{"order_no":"O-legacy"}`)
	if err := s.HandleEvent(ctx, event); err != nil || calls != 2 {
		t.Fatalf("历史空运单事件不得调用物流：次数 %d，错误 %v", calls, err)
	}
}

func TestShopShipmentScopesLocksAndRecordsOnce(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	trade := f.place(t, "ship-shop-1")
	ord := trade.GetOrders()[0]
	ref := &order.ShipShopOrderReq{ShopId: ord.GetShopId(), OrderNo: ord.GetOrderNo(), Carrier: "sf", WaybillNo: "SF12345678"}
	if _, err := f.s.ShipShopOrder(ctx, ref); !errs.Is(err, errs.Conflict("pending_payment")) {
		t.Fatalf("未付款订单发货：%v", err)
	}
	if err := f.s.markPaid(ctx, trade.GetTradeNo(), "payment-shop-ship-1", trade.GetPayCents(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	wrong := *ref
	wrong.ShopId = trade.GetOrders()[1].GetShopId()
	if _, err := f.s.ShipShopOrder(ctx, &wrong); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店发货：%v", err)
	}
	blocked := true
	reads := 0
	f.s.LatestShipmentAftersales = func(_ context.Context, req *aftersale.LatestByItemsReq) (*aftersale.AftersaleList, error) {
		reads++
		if req.GetBuyerId() != buyer || len(req.GetOrderItemIds()) != 1 {
			t.Fatal("售后检查未绑定订单实际买家和订单行")
		}
		if blocked {
			return &aftersale.AftersaleList{Items: []*aftersale.Aftersale{{Type: "refund_only", Status: "requested"}}}, nil
		}
		return &aftersale.AftersaleList{}, nil
	}
	if _, err := f.s.ShipShopOrder(ctx, ref); !errs.Is(err, shipmentAftersaleBlock) {
		t.Fatalf("售后未投影也必须拦截发货：%v", err)
	}
	blocked = false
	for range 2 {
		if resp, err := f.s.ShipShopOrder(ctx, ref); err != nil || !resp.GetOk() {
			t.Fatalf("发货和原运单重放：%v", err)
		}
	}
	if reads != 2 {
		t.Fatalf("已发运单重放不应重新检查售后，实际共 %d 次", reads)
	}
	changed := *ref
	changed.WaybillNo = "SF00000001"
	if _, err := f.s.ShipShopOrder(ctx, &changed); !errs.Is(err, errs.Business("SHIPMENT_ORDER_CONFLICT", "")) {
		t.Fatalf("同单改运单应拒绝：%v", err)
	}
	trade2 := f.place(t, "ship-shop-2")
	if err := f.s.markPaid(ctx, trade2.GetTradeNo(), "payment-shop-ship-2", trade2.GetPayCents(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	duplicate := *ref
	duplicate.OrderNo = trade2.GetOrders()[0].GetOrderNo()
	if _, err := f.s.ShipShopOrder(ctx, &duplicate); !errs.Is(err, errs.Business("WAYBILL_EXISTS", "")) {
		t.Fatalf("同承运商运单不得被另一单占用：%v", err)
	}
	detail, err := f.s.GetShopOrder(ctx, &order.ShopOrderRef{ShopId: ref.GetShopId(), OrderNo: ref.GetOrderNo()})
	if err != nil || detail.GetRow().GetSummary().GetStatus() != "shipped" || detail.GetShipmentWaybillNo() != ref.GetWaybillNo() {
		t.Fatalf("主表详情未返回已发货的原单：%v", err)
	}
	var count int
	shard := f.s.router.ByBuyer(buyer)
	if err := shard.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox WHERE topic='vc_order' AND tag='shipped' AND sharding_key=?`, trade.GetTradeNo()).Scan(&count); err != nil || count != 1 {
		t.Fatalf("发货事件应只产生一次，实际 %d：%v", count, err)
	}
}
