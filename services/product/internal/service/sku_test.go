package service

import (
	"context"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func TestSkuSnapshotRespectsSaleAndShopStatus(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()
	snapshot, err := svc.GetSku(ctx, &product.GetReq{Id: 1000})
	if err != nil || snapshot.GetPriceCents() != 89900 || snapshot.GetPurchaseLimit() != 10 || snapshot.GetShopId() != 10 || snapshot.GetImage() != "https://cdn.voyacart.local/img/pro.jpg" {
		t.Fatalf("规格快照=%+v %v", snapshot, err)
	}
	if _, err := svc.db.ExecContext(ctx, `UPDATE sku SET shop_id=99 WHERE id=1001`); err != nil {
		t.Fatal(err)
	}
	soldOut, err := svc.GetSku(ctx, &product.GetReq{Id: 1001})
	if err != nil || soldOut.GetPurchaseLimit() != 1 || soldOut.GetShopId() != 10 {
		t.Fatalf("无库存规格的限购与店铺须与商品详情一致: %+v %v", soldOut, err)
	}
	if _, err := svc.db.ExecContext(ctx, `UPDATE shop SET status='frozen' WHERE id=10`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetSku(ctx, &product.GetReq{Id: 1000}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("冻结店铺仍可加购: %v", err)
	}
}

// 批量快照带出规格名、库存状态、店铺名与类目佣金；下架或店铺冻结的规格缺席。
func TestGetSkusBatchSnapshot(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()
	if _, err := svc.db.ExecContext(ctx, `UPDATE category SET commission_rate_bp=800 WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.db.ExecContext(ctx, `UPDATE spu SET status='off_shelf' WHERE id=101`); err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetSkus(ctx, &product.GetSkusReq{SkuIds: []int64{1020, 1000, 1001, 1010, 999}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.GetItems()) != 3 {
		t.Fatalf("items = %+v", got.GetItems())
	}
	black, white, cup := got.GetItems()[0], got.GetItems()[1], got.GetItems()[2]
	if black.GetSkuId() != 1000 || black.GetSpecLabel() != "黑" || black.GetStockState() != "in_stock" || black.GetShopName() != "声学工坊" ||
		black.GetCommissionRateBp() != 800 || black.GetImage() != "https://cdn.voyacart.local/img/pro.jpg" || black.GetPurchaseLimit() != 10 {
		t.Fatalf("black = %+v", black)
	}
	if white.GetStockState() != "out" || white.GetPurchaseLimit() != 1 {
		t.Fatalf("white = %+v", white)
	}
	if cup.GetSkuId() != 1020 || cup.GetSpecLabel() != "" || cup.GetCommissionRateBp() != 500 {
		t.Fatalf("cup = %+v", cup)
	}
	if _, err := svc.GetSkus(ctx, &product.GetSkusReq{}); err == nil {
		t.Fatal("空列表应拒绝")
	}
}
