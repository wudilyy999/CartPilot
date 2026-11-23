package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	agentcore "github.com/Zesadv7/voyacart-agent/services/agent"
)

type stockInsightAccessRPC struct {
	accountRPC
	perms []string
}

func (p *stockInsightAccessRPC) GetStaffAccess(ctx context.Context, req *merchant.StaffShopReq, args ...callopt.Option) (*merchant.StaffAccess, error) {
	v, err := p.accountRPC.GetStaffAccess(ctx, req, args...)
	if err == nil {
		v.Permissions = p.perms
	}
	return v, err
}

type stockInsightInventoryRPC struct {
	inventoryservice.Client
	t        *testing.T
	pages    [2][]*inventory.ShopStockInsightRow
	calls    int
	verified int64
}

func (p *stockInsightInventoryRPC) ListShopStockInsights(_ context.Context, req *inventory.ShopStockInsightReq, _ ...callopt.Option) (*inventory.ShopStockInsightResp, error) {
	p.t.Helper()
	p.calls++
	if req.ShopId != 101 || req.Limit != 500 {
		p.t.Fatalf("库存请求超出会话或单页范围: %v", req)
	}
	if req.AfterSkuId == 0 {
		p.verified = req.AsOfMs
		return &inventory.ShopStockInsightResp{Items: p.pages[0], HasMore: len(p.pages[1]) > 0}, nil
	}
	if req.AfterSkuId != 7 || req.AsOfMs != p.verified {
		p.t.Fatalf("下一页必须保持同一核对时间，并沿库存游标续读: %v", req)
	}
	return &inventory.ShopStockInsightResp{Items: p.pages[1]}, nil
}

type stockInsightProductRPC struct {
	productmanageservice.Client
	t    *testing.T
	skus map[int64]*product.MerchantSku
}

func (p *stockInsightProductRPC) ListMerchantSkus(_ context.Context, req *product.MerchantSkusReq, _ ...callopt.Option) (*product.MerchantSkusResp, error) {
	p.t.Helper()
	if req.ShopId != 101 || len(req.SkuIds) > 500 {
		p.t.Fatalf("商品请求超出会话或单页范围: %v", req)
	}
	resp := &product.MerchantSkusResp{}
	for _, sku := range req.SkuIds {
		if item := p.skus[sku]; item != nil {
			resp.Items = append(resp.Items, item)
		}
	}
	return resp, nil
}

func TestStockInsightToolsContractAndSessionScope(t *testing.T) {
	access := &stockInsightAccessRPC{perms: []string{"inventory.view", "products.view", "assistant.use"}}
	g := testGateway(t, access)
	inv := &stockInsightInventoryRPC{t: t}
	catalog := &stockInsightProductRPC{t: t, skus: map[int64]*product.MerchantSku{}}
	g.inventory, g.products = inv, catalog
	add := func(page int, sku, spu int64, available, threshold int32, sold, price int64, status string) {
		inv.pages[page] = append(inv.pages[page], &inventory.ShopStockInsightRow{
			SkuId: sku, Available: available, AlertThreshold: threshold, ConfirmedUnits: sold,
		})
		catalog.skus[sku] = &product.MerchantSku{
			SkuId: sku, SpuId: spu, Title: "测试商品 " + id(spu), Image: "/images/item.jpg", SpecLabel: "绿",
			PriceCents: price, Code: "SKU +" + id(sku), Status: status,
		}
	}
	add(0, 1, 201, 0, 0, 1, 900, "on_sale")   // 售罄优先于高日销额
	add(0, 2, 202, 2, 0, 12, 1000, "on_sale") // 高于阈值，但不够卖 7 天
	add(0, 3, 203, 1, 2, 6, 2000, "on_sale")  // 与 SKU 2 日销额并列
	add(0, 4, 204, 3, 0, 2, 600, "on_sale")   // 恰好够卖 45 天
	add(0, 5, 205, 30, 0, 10, 600, "on_sale")
	add(0, 6, 206, 0, 2, 100, 99999, "deleted")
	add(0, 7, 207, 30, 30, 0, 99999, "in_warehouse")
	add(1, 8, 205, 10, 0, 1, 1000, "on_sale") // 第二页属于同一商品，但售价不同
	add(1, 9, 209, 7, 0, 30, 100, "on_sale")  // 刚好够卖 7 天
	for sku := int64(10); sku <= 21; sku++ {
		add(1, sku, sku+200, 10, 10, 0, 175, "on_sale")
	}
	catalog.skus[10].Code = ""
	// 模拟库存退役事件未消费，商品已不存在。
	inv.pages[1] = append(inv.pages[1], &inventory.ShopStockInsightRow{SkuId: 22, Available: 0, ConfirmedUnits: 300})

	hz := server.New()
	g.registerAgentTools(hz, "stock-test-key")
	token := testToken(t, g, 70, 101)
	const body = `{"authority":{"principal":{"id":"70","role":"merchant","shop_id":"101","act":"user","scopes":["assistant.use","inventory.read","product.read"]}},"args":{}}`
	call := func(path, input string, want int) agentcore.ToolResult {
		t.Helper()
		w := ut.PerformRequest(hz.Engine, "POST", "/internal/agent-tools/"+path, &ut.Body{Body: strings.NewReader(input), Len: len(input)},
			ut.Header{Key: "X-Internal-Authorization", Value: "Bearer stock-test-key"},
			ut.Header{Key: "Content-Type", Value: "application/json"}, ut.Header{Key: "Authorization", Value: "Bearer " + token})
		if w.Code != want {
			t.Fatalf("%s: 状态 %d，预期 %d：%s", path, w.Code, want, w.Body.String())
		}
		var result agentcore.ToolResult
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Source != stockInsightSource || result.VerifiedAt.UnixMilli() != inv.verified {
				t.Fatalf("工具结果: %s, %v", w.Body.String(), err)
			}
		}
		return result
	}

	call("list_low_stock", strings.Replace(body, `"shop_id":"101"`, `"shop_id":"102"`, 1), 403)
	call("list_low_stock", strings.Replace(body, `"args":{}`, `"args":{"shop_id":"102"}`, 1), 400)
	call("list_slow_movers", strings.Replace(body, `,"product.read"`, "", 1), 403)
	access.perms = []string{"inventory.view", "assistant.use"}
	call("list_slow_movers", body, 403)
	access.perms = []string{"inventory.view", "products.view"}
	call("list_low_stock", body, 403)
	if inv.calls != 0 {
		t.Fatal("拒绝的请求不应查询库存")
	}
	access.perms = []string{"inventory.view", "products.view", "assistant.use"}

	got := call("list_low_stock", body, 200)
	var restock struct {
		Kind       string        `json:"kind"`
		Total      int           `json:"total"`
		VerifiedAt time.Time     `json:"verified_at"`
		Items      []restockFact `json:"items"`
	}
	if err := json.Unmarshal(got.Card, &restock); err != nil || restock.Kind != "restock" ||
		restock.Total != 15 || len(restock.Items) != 10 || string(got.Data) != `{"sold_out":1}` || !restock.VerifiedAt.Equal(got.VerifiedAt) {
		t.Fatalf("补货汇总: %s, %s, %v", got.Data, got.Card, err)
	}
	var gotIDs []string
	for _, v := range restock.Items {
		gotIDs = append(gotIDs, v.SKU)
	}
	if !slices.Equal(gotIDs, []string{"1", "2", "3", "10", "11", "12", "13", "14", "15", "16"}) {
		t.Fatalf("补货顺序: %v", gotIDs)
	}
	if v := restock.Items[1]; v.DailySales != 0.4 || v.Suggested != 10 || v.Link != "/inventory?q=SKU+%2B2" ||
		restock.Items[3].Suggested != 10 || restock.Items[3].Link != "/inventory?q=%E6%B5%8B%E8%AF%95%E5%95%86%E5%93%81+210" {
		t.Fatalf("补货条目: %+v / %+v", v, restock.Items[3])
	}

	got = call("list_slow_movers", body, 200)
	var slow struct {
		Kind  string          `json:"kind"`
		Total int             `json:"total"`
		Items []slowMoverFact `json:"items"`
	}
	if err := json.Unmarshal(got.Card, &slow); err != nil || slow.Kind != "slow_movers" ||
		slow.Total != 13 || len(slow.Items) != 10 || string(got.Data) != `{"stock_value_cents":49000}` {
		t.Fatalf("周转汇总: %s, %s, %v", got.Data, got.Card, err)
	}
	if v := slow.Items[0]; v.Product != "205" || v.Available != 40 || v.Sales30d != 11 || v.CoverDays == nil ||
		*v.CoverDays != 110 || v.StockValueCents != 28000 || v.Link != "/products/205/edit" {
		t.Fatalf("周转条目: %+v", v)
	}
	if slow.Items[1].Product != "210" || slow.Items[9].Product != "218" || !strings.Contains(string(got.Card), `"cover_days":null`) {
		t.Fatalf("周转并列顺序和无销量: %s", got.Card)
	}

	inv.pages = [2][]*inventory.ShopStockInsightRow{}
	if got := call("list_low_stock", body, 200); len(got.Card) != 0 || string(got.Data) != `{"sold_out":0}` {
		t.Fatalf("空补货结果: %+v", got)
	}
	if got := call("list_slow_movers", body, 200); len(got.Card) != 0 || string(got.Data) != `{"stock_value_cents":0}` {
		t.Fatalf("空周转结果: %+v", got)
	}
	add(0, 1, 201, 2_147_483_647, 0, 0, 100_000_000, "on_sale")
	call("list_slow_movers", body, 503)
}
