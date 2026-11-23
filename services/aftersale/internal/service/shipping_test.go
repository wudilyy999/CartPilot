package service

import (
	"errors"
	"sync"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
)

func TestShippingRefundByShopAcrossTrade(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	if _, err := f.s.db.Exec(`UPDATE shop_order_07 SET pay_cents=1100,shipping_cents=100 WHERE order_no='O1';
 UPDATE shop_order_07 SET shop_id=8,pay_cents=540,shipping_cents=40 WHERE order_no='O0';
 INSERT INTO shop_order_07 VALUES ('shipped','T2',7,5,'shipped',UTC_TIMESTAMP(3),550,50)`); err != nil {
		t.Fatal(err)
	}
	create := func(item, amount int64, no, trade string, shop int64) *aftersale.Aftersale {
		r := createReq(typeRefundOnly, item)
		r.OrderNo = no
		r.TradeNo = trade
		r.ShopId = shop
		r.AmountCents = amount
		r.Line.PayCents = amount
		a, err := f.s.Create(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	approve := func(a *aftersale.Aftersale) *aftersale.Aftersale {
		v, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: a.AsNo, ShopId: a.ShopId})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	total := func(trade string, want int64) {
		var got int64
		if err := f.s.db.QueryRow("SELECT refunded_cents FROM trade_refund_total WHERE trade_no=?", trade).Scan(&got); err != nil || got != want {
			t.Fatalf("交易 %s 累计 %d want %d: %v", trade, got, want, err)
		}
	}
	a := create(1, 400, "O1", "T1", 5)
	b := create(2, 600, "O1", "T1", 5)
	other := create(3, 500, "O0", "T1", 8)
	f.r.setFailAs(a.AsNo, errors.New("资金超时"))
	if row := approve(a); row.Status != stRefunding || row.AmountCents != 400 {
		t.Fatal(row)
	}
	if row := approve(b); row.Status != stRefunding || row.AmountCents != 700 {
		t.Fatal(row)
	}
	if f.r.count("refund") != 0 {
		t.Fatal("前一笔失败时提前支付运费")
	}
	if row := approve(other); row.AmountCents != 540 || row.Status != stRefunded {
		t.Fatal(row)
	}
	total("T1", 540)
	f.r.setFailAs(a.AsNo, nil)
	for _, sale := range []*aftersale.Aftersale{a, b, b} {
		if _, err := f.s.ResumeRefund(ctx, &aftersale.SystemReq{AsNo: sale.AsNo}); err != nil {
			t.Fatal(err)
		}
	}
	total("T1", 1640)
	if f.r.count("refund") != 3 || f.r.last.AsNo != b.AsNo || f.r.last.AmountCents != 700 {
		t.Fatalf("实际资金调用 %d %v", f.r.count("refund"), f.r.last)
	}
	var line, shipping int
	if err := f.s.db.QueryRow(`SELECT payload->>'$.data.amount_cents',payload->>'$.data.shipping_refund_cents' FROM outbox WHERE tag='refunded' AND payload->>'$.data.as_no'=?`, b.AsNo).Scan(&line, &shipping); err != nil || line != 600 || shipping != 100 {
		t.Fatalf("商品/运费 %d/%d %v", line, shipping, err)
	}
	row := approve(create(4, 500, "shipped", "T2", 5))
	if row.AmountCents != 500 || row.GetShippingRefundCents() != 0 {
		t.Fatal(row)
	}
	total("T2", 500)
}

func TestConcurrentLastRefundsAllocateFreightOnce(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	if _, err := f.s.db.Exec("UPDATE shop_order_07 SET pay_cents=1050,shipping_cents=50 WHERE order_no='O1'"); err != nil {
		t.Fatal(err)
	}
	var nos []string
	for i := range 2 {
		r := createReq(typeRefundOnly, int64(i+1))
		r.AmountCents = 500
		r.Line.PayCents = 500
		a, err := f.s.Create(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		nos = append(nos, a.AsNo)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	ch := make(chan error, len(nos))
	for _, no := range nos {
		wg.Go(func() { <-start; _, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: no, ShopId: shopID}); ch <- err })
	}
	close(start)
	wg.Wait()
	close(ch)
	for err := range ch {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, no := range nos {
		if _, err := f.s.ResumeRefund(ctx, &aftersale.SystemReq{AsNo: no}); err != nil {
			t.Fatal(err)
		}
	}
	var n, shipping, amount int
	if err := f.s.db.QueryRow("SELECT COUNT(*),SUM(shipping_refund_cents),SUM(amount_cents) FROM aftersale WHERE status='refunded'").Scan(&n, &shipping, &amount); err != nil || n != 2 || shipping != 50 || amount != 1050 {
		t.Fatalf("完成 %d 运费 %d 共 %d %v", n, shipping, amount, err)
	}
}
