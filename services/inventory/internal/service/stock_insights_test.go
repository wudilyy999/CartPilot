package service

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

func TestListShopStockInsightsUsesRecentConfirmLedger(t *testing.T) {
	s, db := newService(t, nil)
	ctx := t.Context()
	at := time.Now().UTC().Truncate(time.Millisecond).Add(time.Minute)
	from := at.Add(-30 * 24 * time.Hour)
	if _, err := db.ExecContext(ctx, `INSERT INTO sku_stock (sku_id, shop_id, available, retired) VALUES (4,10,5,TRUE),(5,10,8,FALSE)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sku_stock SET available=1 WHERE sku_id=3`); err != nil {
		t.Fatal(err)
	}

	// 普通支付确认写台账且重试不会重复计入；预占后释放、秒杀池已售都不计。
	normal := req(trade, at, item(1, 3), item(2, 1), item(3, 1))
	if got, err := s.Reserve(ctx, normal); err != nil || !got.GetOk() {
		t.Fatalf("普通预占: %v, %v", got, err)
	}
	for range 2 {
		if got, err := s.Confirm(ctx, normal); err != nil || !got.GetOk() {
			t.Fatalf("普通确认: %v, %v", got, err)
		}
	}
	closed := req("closed", at, item(1, 2))
	if got, err := s.Reserve(ctx, closed); err != nil || !got.GetOk() {
		t.Fatalf("关单前预占: %v, %v", got, err)
	}
	if got, err := s.Release(ctx, closed); err != nil || !got.GetOk() {
		t.Fatalf("关单释放: %v, %v", got, err)
	}
	if _, err := s.AllocateFlash(ctx, &inventory.FlashAllocateReq{ActSkuId: 500, SkuId: 1, ShopId: 10, Total: 5}); err != nil {
		t.Fatal(err)
	}
	flash := req("flash", at, flashItem(1, 4, 500))
	if got, err := s.Reserve(ctx, flash); err != nil || !got.GetOk() {
		t.Fatalf("秒杀预占: %v, %v", got, err)
	}
	if got, err := s.Confirm(ctx, flash); err != nil || !got.GetOk() {
		t.Fatalf("秒杀确认: %v, %v", got, err)
	}

	// 固定台账边界，另放入明显不同的历史累计和退役 SKU 销量。
	if _, err := db.ExecContext(ctx, `UPDATE sku_stock SET sold=400 WHERE sku_id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO stock_ledger
(id, sku_id, biz_type, biz_no, delta_available, delta_reserved, delta_sold, created_at) VALUES
(1,1,'confirm','窗口前',0,-200,200,?), (2,1,'confirm','窗口起点',0,-7,7,?),
(3,1,'confirm','窗口终点',0,-50,50,?), (4,4,'confirm','已退役',0,-9,9,?)`, from.Add(-time.Millisecond), from, at, from); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	svr := inventoryservice.NewServer(s, rpc.ServerOptions(ln)...)
	ran := make(chan error, 1)
	go func() { ran <- svr.Run() }()
	t.Cleanup(func() {
		if err := errors.Join(svr.Stop(), <-ran); err != nil {
			t.Error(err)
		}
	})
	client := inventoryservice.MustNewClient("inventory", rpc.ClientOptions(ln.Addr().String(), 3*time.Second)...)
	query := &inventory.ShopStockInsightReq{ShopId: 10, AsOfMs: at.UnixMilli(), Limit: 2}
	first, err := client.ListShopStockInsights(ctx, query)
	if err != nil || !first.GetHasMore() || len(first.GetItems()) != 2 {
		t.Fatalf("第一页: %v, %v", first, err)
	}
	if want := (inventory.ShopStockInsightRow{SkuId: 1, Available: 92, AlertThreshold: 10, ConfirmedUnits: 10}); *first.Items[0] != want {
		t.Fatalf("规格 1: %v，预期 %v", first.Items[0], want)
	}
	if row := first.Items[1]; row.SkuId != 2 || row.ConfirmedUnits != 1 {
		t.Fatalf("规格 2: %v", row)
	}
	query.AfterSkuId = first.Items[1].GetSkuId()
	last, err := client.ListShopStockInsights(ctx, query)
	if err != nil || last.GetHasMore() || len(last.GetItems()) != 1 || last.Items[0].GetSkuId() != 5 || last.Items[0].GetConfirmedUnits() != 0 {
		t.Fatalf("末页应跳过他店和退役规格: %v, %v", last, err)
	}
	query.Limit = 501
	if _, err := client.ListShopStockInsights(ctx, query); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("超出页上限: %v", err)
	}

	var plan string
	if err := db.QueryRowContext(ctx, `EXPLAIN ANALYZE SELECT sku_id, SUM(delta_sold) FROM stock_ledger
WHERE sku_id IN (1,2) AND biz_type='confirm' AND created_at>=? AND created_at<? GROUP BY sku_id`, from, at).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	t.Logf("销量查询计划：\n%s", plan)
}
