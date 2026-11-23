package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	inventory "github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func TestConcurrentOrderEventDoesNotDoubleCount(t *testing.T) {
	svc, db := newService(t, nil)
	ctx := context.Background()
	if _, err := svc.Reserve(ctx, req(trade, time.Now().Add(time.Hour), item(1, 3), item(2, 2))); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	failures := make(chan error, 8)
	event := mq.Envelope{EventType: "order.paid", Data: json.RawMessage(`{"trade_no":"` + trade + `"}`)}
	for range 8 {
		group.Go(func() { failures <- svc.HandleEvent(ctx, event) })
	}
	group.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	available, reserved, sold := stock(db, ctx, 1)
	if available != 97 || reserved != 0 || sold != 3 {
		t.Fatalf("重复扣库存: %d/%d/%d", available, reserved, sold)
	}
	available, reserved, sold = stock(db, ctx, 2)
	if available != 3 || reserved != 0 || sold != 2 {
		t.Fatalf("漏处理第二个SKU: %d/%d/%d", available, reserved, sold)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM stock_ledger WHERE biz_type='confirm' AND biz_no=?`, trade).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("流水数=%d", count)
	}
}

// 预占已因关单释放后又收到支付：不能静默确认（会超卖），必须转死信人工核对；反向同理。
func TestContradictingOrderEventGoesToDeadLetter(t *testing.T) {
	svc, db := newService(t, nil)
	ctx := context.Background()
	expires := time.Now().Add(time.Hour)
	if _, err := svc.Reserve(ctx, req(trade, expires, item(1, 3))); err != nil {
		t.Fatal(err)
	}
	closed := mq.Envelope{EventType: "order.closed", Data: json.RawMessage(`{"trade_no":"` + trade + `"}`)}
	paid := mq.Envelope{EventType: "order.paid", Data: json.RawMessage(`{"trade_no":"` + trade + `"}`)}
	if err := svc.HandleEvent(ctx, closed); err != nil {
		t.Fatal(err)
	}
	if err := svc.HandleEvent(ctx, paid); !errs.Is(err, errs.Conflict("")) {
		t.Fatalf("已释放的预占收到支付应报冲突: %v", err)
	}
	available, reserved, sold := stock(db, ctx, 1)
	if available != 100 || reserved != 0 || sold != 0 {
		t.Fatalf("矛盾事件不能改库存: %d/%d/%d", available, reserved, sold)
	}
	trade2 := "T2026010100000000000000000002"
	if _, err := svc.Reserve(ctx, req(trade2, expires, item(1, 2))); err != nil {
		t.Fatal(err)
	}
	if err := svc.HandleEvent(ctx, mq.Envelope{EventType: "order.paid", Data: json.RawMessage(`{"trade_no":"` + trade2 + `"}`)}); err != nil {
		t.Fatal(err)
	}
	if err := svc.HandleEvent(ctx, mq.Envelope{EventType: "order.closed", Data: json.RawMessage(`{"trade_no":"` + trade2 + `"}`)}); !errs.Is(err, errs.Conflict("")) {
		t.Fatalf("已确认的预占收到关单应报冲突: %v", err)
	}
	available, reserved, sold = stock(db, ctx, 1)
	if available != 98 || reserved != 0 || sold != 2 {
		t.Fatalf("已售库存不能被释放: %d/%d/%d", available, reserved, sold)
	}
}

// skusChanged 构造 product 保存商品时发布的规格快照事件（载荷格式与 product 服务 TestSaveProductPublishesSkusChanged 一致）。
func skusChanged(eventID, spuID string, version int64, items, retired string) mq.Envelope {
	return mq.Envelope{EventID: eventID, EventType: "product.skus_changed", SchemaVersion: 1, OccurredAt: time.Now(),
		Data: json.RawMessage(fmt.Sprintf(`{"shop_id":"10","spu_id":%q,"version":%d,"items":%s,"retired_sku_ids":%s}`, spuID, version, items, retired))}
}

// 消费 product.skus_changed：新规格建库存行、已有的不覆盖、删除的规格标记 retired；重复消费幂等；
// 按商品记录已应用的最大版本，乱序到达的旧快照不会复活已删除的规格，跳过中间版本也不漏掉删除。
func TestSkusChangedEvent(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	retired := func(sku int64) bool {
		t.Helper()
		var r bool
		if err := db.QueryRow(`SELECT retired FROM sku_stock WHERE sku_id=?`, sku).Scan(&r); err != nil {
			t.Fatalf("规格 %d 的库存行: %v", sku, err)
		}
		return r
	}
	v1 := skusChanged("e1", "500", 1, `[{"sku_id":"1","available":7},{"sku_id":"4","available":3}]`, `[]`)
	if err := s.HandleEvent(ctx, v1); err != nil {
		t.Fatal(err)
	}
	if a, _, _ := stock(db, ctx, 1); a != 100 {
		t.Fatalf("已有库存被覆盖 = %d", a)
	}
	if a, _, _ := stock(db, ctx, 4); a != 3 || retired(4) {
		t.Fatalf("新规格库存 = %d", a)
	}
	// 重复投递同一事件：不报错、不重置商家已调整的库存。
	if _, err := s.AdjustStock(ctx, adjust(4, 2, "j1")); err != nil {
		t.Fatal(err)
	}
	if err := s.HandleEvent(ctx, v1); err != nil {
		t.Fatalf("重复消费 = %v", err)
	}
	if a, _, _ := stock(db, ctx, 4); a != 5 {
		t.Fatalf("重复消费后库存 = %d", a)
	}
	// v2 删除规格 4、v3 新增规格 5（快照仍带已删除的 4）；v3 先到，v2 晚到被忽略。
	if err := s.HandleEvent(ctx, skusChanged("e3", "500", 3, `[{"sku_id":"1","available":7},{"sku_id":"5","available":9}]`, `["4"]`)); err != nil {
		t.Fatal(err)
	}
	if !retired(4) || retired(5) {
		t.Fatal("跳过中间版本后规格 4 应已删除、规格 5 应在售")
	}
	if err := s.HandleEvent(ctx, skusChanged("e2", "500", 2, `[{"sku_id":"1","available":7}]`, `["4"]`)); err != nil {
		t.Fatal(err)
	}
	// v1 的另一条副本（不同事件 ID）乱序晚到，不能把规格 4 复活。
	if err := s.HandleEvent(ctx, skusChanged("e1-copy", "500", 1, `[{"sku_id":"4","available":3},{"sku_id":"6","available":1}]`, `[]`)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sku_stock WHERE sku_id=6`).Scan(&n); err != nil || n != 0 || !retired(4) {
		t.Fatalf("旧快照覆盖了新状态: 规格 6 行数 %d, 规格 4 已删除 %v, %v", n, retired(4), err)
	}
	if _, err := s.AdjustStock(ctx, adjust(4, 1, "j2")); !errs.Is(err, errs.NotFound) {
		t.Fatalf("已删除规格调整 = %v", err)
	}
	// 版本按商品分别记录：另一个商品的 v1 照常应用。
	if err := s.HandleEvent(ctx, skusChanged("e9", "600", 1, `[{"sku_id":"7","available":2}]`, `[]`)); err != nil {
		t.Fatal(err)
	}
	res, err := s.ListShopStock(ctx, &inventory.ShopStockReq{ShopId: 10, Page: 1, PageSize: 20})
	if err != nil || res.GetTotal() != 4 {
		t.Fatalf("店铺库存 = %+v, %v（应为规格 1、2、5、7）", res, err)
	}
	// 载荷不合法不重试，直接转死信。
	if err := s.HandleEvent(ctx, skusChanged("bad", "x", 4, `[]`, `[]`)); !errors.Is(err, mq.ErrPermanent) {
		t.Fatalf("非法载荷 = %v", err)
	}
}
