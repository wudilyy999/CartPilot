package service

import (
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func TestGetOrderByItemFindsOlderOrderOnBuyerShard(t *testing.T) {
	s, db, router := newService(t, nil)
	ctx := t.Context()
	shard := router.ByBuyer(buyer)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, shard.SQL(q, "shop_order", "order_item"), args...); err != nil {
			t.Fatal(err)
		}
	}
	created := time.Now().UTC().Truncate(time.Millisecond).Add(-2 * time.Hour)
	completed := created.Add(time.Hour)
	exec(`INSERT INTO {shop_order} (order_no, trade_no, buyer_id, shop_id, shop_name, status, item_cents, pay_cents, receiver, created_at, completed_at)
VALUES ('older', 'older-trade', ?, 10, '测试店铺', 'completed', 1000, 900, 'sealed', ?, ?)`, buyer, created, completed)
	exec(`INSERT INTO {order_item} (id,order_no,buyer_id,sku_id,spu_id,title,spec,image,price_cents,quantity,pay_cents,refunded_cents)
VALUES (801,'older',?,9,31,'测试商品','黑色','item.png',500,2,900,100),
       (802,'older',?,8,32,'同单另一行','白色','',200,1,200,0)`, buyer, buyer)
	// 1000 笔更新的订单会占满旧的 20 页，每页 50 条。目标行仍在完成后的评价窗口。
	exec(`INSERT INTO {shop_order} (order_no,trade_no,buyer_id,shop_id,status,item_cents,pay_cents,receiver,created_at,completed_at)
WITH RECURSIVE newer(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM newer WHERE n<1000)
SELECT CONCAT('newer-',n),CONCAT('trade-',n),?,10,'completed',1,1,'sealed',?,? FROM newer`,
		buyer, created.Add(time.Minute), completed.Add(time.Minute))

	req := &order.OrderItemRef{BuyerId: buyer, OrderItemId: 801}
	got, err := s.GetOrderByItem(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if got.OrderNo != "older" || got.TradeNo != "older-trade" || got.ShopId != 10 || got.ShopName != "测试店铺" ||
		got.Status != statusDone || got.GetCompletedAtMs() != completed.UnixMilli() || len(got.Lines) != 1 {
		t.Fatalf("应返回目标订单摘要及唯一指定行：%+v", got)
	}
	want := order.OrderLine{Id: 801, SkuId: 9, SpuId: 31, Title: "测试商品", SpecLabel: "黑色",
		Image: "item.png", PriceCents: 500, Quantity: 2, PayCents: 900, RefundedCents: 100}
	if *got.Lines[0] != want {
		t.Fatalf("订单行字段不符：%+v", got.Lines[0])
	}
	exec(`UPDATE {order_item} SET reviewed_at=? WHERE id=801`, completed)
	if got, err := s.GetOrderByItem(ctx, req); err != nil || !got.Lines[0].Reviewed {
		t.Fatalf("已评价状态应来自订单行：%+v，%v", got, err)
	}

	for _, q := range []*order.OrderItemRef{
		{BuyerId: buyer + 1, OrderItemId: req.OrderItemId},
		{BuyerId: buyer + 64, OrderItemId: req.OrderItemId},
		{BuyerId: buyer, OrderItemId: 803},
	} {
		if _, err := s.GetOrderByItem(ctx, q); !errs.Is(err, errs.NotFound) {
			t.Fatalf("别人的订单行和不存在的行应返回同一错误：%+v，%v", q, err)
		}
	}
	exec(`UPDATE {shop_order} SET buyer_id=? WHERE order_no='older'`, buyer+64)
	if _, err := s.GetOrderByItem(ctx, req); !errs.Is(err, errs.NotFound) {
		t.Fatalf("订单和订单行归属不一致应返回不存在：%v", err)
	}
	exec(`UPDATE {shop_order} SET buyer_id=?, deleted_at=? WHERE order_no='older'`, buyer, completed)
	if _, err := s.GetOrderByItem(ctx, req); !errs.Is(err, errs.NotFound) {
		t.Fatalf("软删订单不得用于评价：%v", err)
	}
}
