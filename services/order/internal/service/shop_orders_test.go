package service

import (
	"context"
	"crypto/rand"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
)

func TestShopOrderReceiverIsMasked(t *testing.T) {
	key, mac := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(mac)
	box, err := pii.New(map[uint16][]byte{1: key}, 1, mac)
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{Checkout: &Checkout{PII: box}}
	cipher := box.Seal(`{"receiver":"林雾","phone":"13812345678","region":"上海市","detail":"世纪大道1号"}`, receiverAAD(buyer))
	row, err := s.shopReceiver(cipher, buyer)
	if err != nil || row.GetReceiver() != "林**" || row.GetPhoneMasked() != "138****5678" || row.GetRegion() != "" || row.GetDetail() != "" {
		t.Fatalf("收货快照未正确脱敏：%v", err)
	}
	if _, err := s.shopReceiver(cipher, buyer+1); err == nil {
		t.Fatal("密文不得从另一买家上下文解密")
	}
}

func TestShopOrdersScopeSearchAndPrimaryDetail(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	trade := f.place(t, "merchant-read")
	first, second := trade.GetOrders()[0], trade.GetOrders()[1]
	if _, err := f.s.GetShopOrder(ctx, &order.ShopOrderRef{ShopId: second.GetShopId(), OrderNo: first.GetOrderNo()}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("详情越权：%v", err)
	}
	db := f.s.router.ByBuyer(buyer)
	paid := time.Now().UTC().Add(-40 * time.Hour)
	if _, err := db.DB.ExecContext(ctx, db.SQL(`UPDATE {shop_order} SET status='paid', paid_at=?, deleted_at=UTC_TIMESTAMP(3) WHERE order_no=?`,
		"shop_order"), paid, first.GetOrderNo()); err != nil {
		t.Fatal(err)
	}
	list, err := f.s.ListShopOrders(ctx, &order.ShopOrdersReq{ShopId: first.GetShopId(), Page: 1, PageSize: 20, Status: "paid", Query: "耳机", Overdue: true,
		FromMs: paid.Add(-time.Hour).UnixMilli(), ToMs: paid.Add(time.Hour).UnixMilli()})
	if err != nil || list.GetTotal() != 1 || list.GetCounts()["paid"] != 1 || list.GetOverdueCount() != 1 || len(list.GetItems()) != 1 {
		t.Fatalf("付款日期、商品名、状态与临期筛选结果异常：%+v, %v", list, err)
	}
	row := list.GetItems()[0]
	if row.GetSummary().GetOrderNo() != first.GetOrderNo() || row.GetBuyerMasked() != "林**" || len(row.GetSummary().GetLines()) != 1 {
		t.Fatal("列表没有按店铺返回订单、脱敏名称和订单行")
	}
	detail, err := f.s.GetShopOrder(ctx, &order.ShopOrderRef{ShopId: first.GetShopId(), OrderNo: first.GetOrderNo()})
	if err != nil || detail.GetRow().GetSummary().GetStatus() != "paid" || detail.GetReceiverMasked().GetPhoneMasked() != "138****5678" {
		t.Fatalf("商家主表详情应保留买家侧隐藏的订单：%v", err)
	}
	ops, err := f.s.GetOpsOrder(ctx, &order.OpsOrderRef{OrderNo: first.GetOrderNo()})
	if err != nil || ops.GetRow().GetSummary().GetShopId() != first.GetShopId() || ops.GetRow().GetBuyerMasked() != "138****5678" ||
		ops.GetReceiverMasked().GetReceiver() != "" || ops.GetReceiverMasked().GetDetail() != "" || ops.GetRemark() != "" {
		t.Fatalf("运营详情应直查主库并只返回脱敏字段：%v", err)
	}
	if _, err := f.s.GetOpsOrder(ctx, &order.OpsOrderRef{OrderNo: first.GetOrderNo(), BuyerId: new(int64(buyer + 1))}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("旧调用指定买家时仍须匹配归属：%v", err)
	}

	// 后创建的订单先完成付款，临期队列仍应把真实截止更早的排在前面。
	late := f.place(t, "merchant-read-late").GetOrders()[0]
	if _, err := db.DB.ExecContext(ctx, db.SQL(`UPDATE {shop_order} SET status='paid', paid_at=? WHERE order_no=?`,
		"shop_order"), paid.Add(-12*time.Hour), late.GetOrderNo()); err != nil {
		t.Fatal(err)
	}
	urgent, err := f.s.ListShopOrders(ctx, &order.ShopOrdersReq{ShopId: first.GetShopId(), Page: 1, PageSize: 1, Status: "paid", Overdue: true})
	if err != nil || urgent.GetOverdueCount() != 2 || !urgent.IsSetPastDueCount() || urgent.GetPastDueCount() != 1 ||
		len(urgent.GetItems()) != 1 || urgent.GetItems()[0].GetSummary().GetOrderNo() != late.GetOrderNo() {
		t.Fatalf("发货临期排序或已超时统计异常：%+v, %v", urgent, err)
	}
}
