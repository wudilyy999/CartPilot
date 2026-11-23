package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func TestShopApprovalCreatesBuyerCatalogShopAndReplaysCannotUnfreeze(t *testing.T) {
	service := newService(t)
	ctx := context.Background()
	if err := service.checkShopActive(ctx, 99); !hasCode(err, "SHOP_SYNC_PENDING") {
		t.Fatalf("未同步的店铺可以写入商品: %v", err)
	}
	for _, update := range []struct {
		eventType string
		version   int
	}{
		{"merchant.approved", 1}, {"merchant.frozen", 4},
		{"merchant.unfrozen", 3}, {"merchant.unfrozen", 0},
	} {
		data := fmt.Sprintf(`{"shop_id":"99","owner_id":"998","shop_name":"新店铺","wordmark":"新","state_version":%d}`, update.version)
		if err := service.HandleEvent(ctx, mq.Envelope{EventType: update.eventType, Data: json.RawMessage(data)}); err != nil {
			t.Fatal(err)
		}
	}
	var owner int64
	var name string
	if err := service.db.QueryRowContext(ctx, "SELECT owner_id,name FROM shop WHERE id=99").Scan(&owner, &name); err != nil || owner != 998 || name != "新店铺" {
		t.Fatalf("店铺快照 name=%s owner=%d err=%v", name, owner, err)
	}
	if err := service.checkShopActive(ctx, 99); !hasCode(err, "SHOP_FROZEN") {
		t.Fatalf("晚到旧解冻意外解除冻结: %v", err)
	}
	if _, err := service.GetShop(ctx, &product.GetReq{Id: 99}); err == nil {
		t.Fatal("冻结店铺仍能从买家端读取")
	}
	event := mq.Envelope{EventType: "merchant.unfrozen", Data: json.RawMessage(`{"shop_id":"99","owner_id":"998","shop_name":"新店铺","wordmark":"新","state_version":5}`)}
	if err := service.HandleEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	if _, err := service.GetShop(ctx, &product.GetReq{Id: 99}); err != nil {
		t.Fatal(err)
	}
}
