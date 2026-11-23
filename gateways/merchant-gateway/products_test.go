package main

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
)

type productWriteRPC struct {
	productmanageservice.Client
	writes int
}

func (p *productWriteRPC) SaveProduct(_ context.Context, req *product.SaveProductReq, _ ...callopt.Option) (*product.ProductEdit, error) {
	p.writes++
	id := int64(166)
	req.Input.Skus[0].Id = &id
	return &product.ProductEdit{Id: 150, ShopId: req.GetShopId(), Status: "draft", Version: 1, Input: req.GetInput()}, nil
}

type inventoryWriteRPC struct {
	inventoryservice.Client
	syncs int
}

func (i *inventoryWriteRPC) SyncSkus(_ context.Context, req *inventory.SyncSkusReq, _ ...callopt.Option) (*inventory.Empty, error) {
	i.syncs++
	if i.syncs == 1 {
		return nil, context.DeadlineExceeded
	}
	return &inventory.Empty{}, nil
}

func (i *inventoryWriteRPC) ListShopStock(_ context.Context, req *inventory.ShopStockReq, _ ...callopt.Option) (*inventory.ShopStockResp, error) {
	row := &inventory.ShopStockRow{SkuId: req.GetSkuIds()[0], Available: 5}
	return &inventory.ShopStockResp{Items: []*inventory.ShopStockRow{row}}, nil
}

func TestProductSaveResumesInventoryWithoutCreatingAgain(t *testing.T) {
	g := testGateway(t, &shopRPC{})
	p, i := &productWriteRPC{}, &inventoryWriteRPC{}
	g.products, g.inventory = p, i
	hz := server.New()
	g.register(hz)
	owner := testToken(t, g, 70, 101)
	input := `{"title":"测试草稿","category_id":"11","shipping_template_id":"101","images":[],"attributes":{},"spec_dims":[{"name":"颜色","values":["绿"]}],"skus":[{"spec":{"颜色":"绿"},"price_cents":222,"stock":5,"code":"TEST"}]}`
	request(t, hz, "POST", "/products", owner, "save-item", input, 504)
	out := request(t, hz, "POST", "/products", owner, "save-item", input, 201)
	if p.writes != 1 || i.syncs != 2 || !strings.Contains(out, `"id":"150"`) || !strings.Contains(out, `"stock":5`) {
		t.Fatalf("保存 %d 次，同步 %d 次：%s", p.writes, i.syncs, out)
	}
	request(t, hz, "POST", "/products", owner, "save-item", input, 201)
	request(t, hz, "POST", "/products", owner, "save-item", strings.Replace(input, "草稿", "变化", 1), 409)
}
