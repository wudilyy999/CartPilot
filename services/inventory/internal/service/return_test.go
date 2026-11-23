package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"testing"
	"time"
)

func TestReceivedReturnStock(t *testing.T) {
	s, db := newService(t, nil)
	ctx := context.Background()
	reservation := req(trade, time.Now().Add(time.Hour), item(1, 3))
	if _, err := s.Reserve(ctx, reservation); err != nil {
		t.Fatal(err)
	}
	receive := func(no string, n int) error {
		return s.HandleEvent(ctx, mq.Envelope{SchemaVersion: 1, EventType: "aftersale.return_received", Data: json.RawMessage(fmt.Sprintf(`{"as_no":%q,"trade_no":%q,"sku_id":"1","shop_id":"10","quantity":%d}`, no, trade, n))})
	}
	if err := receive("A1", 2); err == nil || errors.Is(err, mq.ErrPermanent) {
		t.Fatalf("先于支付确认须重试: %v", err)
	}
	if _, err := s.Confirm(ctx, reservation); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := receive("A1", 2); err != nil {
			t.Fatal(err)
		}
	}
	if err := receive("A2", 2); !errors.Is(err, mq.ErrPermanent) {
		t.Fatalf("超退 %v", err)
	}
	if err := receive("A2", 1); err != nil {
		t.Fatal(err)
	}
	a, r, sold := stock(db, ctx, 1)
	if a != 100 || r != 0 || sold != 0 {
		t.Fatalf("回补后 %d/%d/%d", a, r, sold)
	}
	var n, sum int
	if err := db.QueryRow(`SELECT COUNT(*),SUM(delta_available) FROM stock_ledger WHERE biz_type='aftersale_return'`).Scan(&n, &sum); err != nil || n != 2 || sum != 3 {
		t.Fatalf("入库流水 %d/%d %v", n, sum, err)
	}
	if _, err := s.AllocateFlash(ctx, &inventory.FlashAllocateReq{ActSkuId: 501, SkuId: 1, ShopId: 10, Total: 3}); err != nil {
		t.Fatal(err)
	}
	fr := req("flash-return", time.Now().Add(time.Hour), flashItem(1, 2, 501))
	if _, err := s.Reserve(ctx, fr); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Confirm(ctx, fr); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseFlash(ctx, &inventory.FlashCloseReq{ActSkuId: 501}); err != nil {
		t.Fatal(err)
	}
	e := mq.Envelope{SchemaVersion: 1, EventType: "aftersale.return_received", Data: json.RawMessage(`{"as_no":"AF","trade_no":"flash-return","sku_id":"1","shop_id":"10","quantity":2}`)}
	if err := s.HandleEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	a, r, sold = stock(db, ctx, 1)
	if a != 100 || r != 0 || sold != 0 {
		t.Fatalf("秒杀退回普通库存 %d/%d/%d", a, r, sold)
	}
}
