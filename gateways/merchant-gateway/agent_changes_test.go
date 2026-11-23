package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	agentcore "github.com/Zesadv7/voyacart-agent/services/agent"
)

type agentPriceRPC struct {
	productmanageservice.Client
	preview *product.PreviewAgentPriceReq
	execute *product.AgentPriceReq
}

func (p *agentPriceRPC) PreviewAgentPrice(_ context.Context, req *product.PreviewAgentPriceReq, _ ...callopt.Option) (*product.AgentPricePreview, error) {
	p.preview = req
	return &product.AgentPricePreview{Lines: []*product.AgentPriceLine{{SkuId: req.Items[0].SkuId, SpuId: 123, Version: 1, BeforeCents: 100, PriceCents: req.Items[0].PriceCents, Title: "测试商品", SpecLabel: "默认"}}}, nil
}

func (p *agentPriceRPC) ExecuteAgentPrice(_ context.Context, req *product.AgentPriceReq, _ ...callopt.Option) (*product.AgentPriceReceipt, error) {
	p.execute = req
	return &product.AgentPriceReceipt{Status: "executed", Fingerprint: req.Fingerprint}, nil
}

func (p *agentPriceRPC) GetAgentPriceReceipt(_ context.Context, req *product.AgentPriceRef, _ ...callopt.Option) (*product.AgentPriceReceipt, error) {
	if p.execute != nil && *p.execute.Ref == *req {
		return &product.AgentPriceReceipt{Status: "executed", Fingerprint: p.execute.Fingerprint}, nil
	}
	return &product.AgentPriceReceipt{Status: "not_found"}, nil
}

func TestMerchantPricePreviewAndConfirmedAuthority(t *testing.T) {
	access := &stockInsightAccessRPC{perms: []string{"assistant.use", "products.view", "products.edit"}}
	g := testGateway(t, access)
	g.agentWriteKey, g.agentEffectsKey = "dedicated-write", "domain-effects"
	prices := &agentPriceRPC{}
	g.products = prices
	h := server.New()
	g.registerAgentTools(h, "tool-key")
	sid, _, err := g.sessions.Create(t.Context(), 70, "", "")
	if err != nil {
		t.Fatal(err)
	}
	session, err := g.sign(identity{staff: 70, shop: 101, sid: sid}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	jwt := session["access_token"].(string)
	call := func(path, key, token string, body any, want int) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		res := ut.PerformRequest(h.Engine, "POST", path, &ut.Body{Body: strings.NewReader(string(raw)), Len: len(raw)},
			ut.Header{Key: "Content-Type", Value: "application/json"},
			ut.Header{Key: "Authorization", Value: "Bearer " + token},
			ut.Header{Key: "X-Internal-Authorization", Value: "Bearer " + key})
		if res.Code != want {
			t.Fatalf("状态 %d, want %d: %s", res.Code, want, res.Body.String())
		}
		return res.Body.Bytes()
	}
	p := agentcore.Principal{ID: 70, ShopID: 101, Role: "merchant", Act: "user", MerchantSessionID: sid,
		Scopes: []string{"assistant.use", "product.read", "product.write"}}
	const run = "9007199254741234"
	issued := call("/internal/agent-delegations", "tool-key", "", map[string]any{"principal": p, "run_id": run, "ttl_seconds": 210}, 200)
	var grant struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(issued, &grant); err != nil {
		t.Fatal(err)
	}
	auth := agentcore.Authority{Principal: p, RunID: run}
	auth.Principal.Act, auth.Principal.MerchantSessionID = "agent", ""
	body := map[string]any{"authority": auth, "args": json.RawMessage(`{"items":[{"sku_id":"9007199254741235","price_cents":90}]}`)}
	const previewPath, executePath = "/internal/agent-previews/price_changes", "/internal/agent-executions/price_changes"
	var preview agentcore.Preview
	if err := json.Unmarshal(call(previewPath, "tool-key", grant.Token, body, 200), &preview); err != nil {
		t.Fatal(err)
	}
	if prices.preview.GetShopId() != 101 || prices.preview.Items[0].SkuId != 9007199254741235 || prices.execute != nil {
		t.Fatal("预览应从原店铺读取事实且不写入")
	}
	fp, err := agentcore.ProposalFingerprint(agentPriceKind, preview.Payload, preview.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	execution := agentcore.Execution{Kind: agentPriceKind, ProposalID: "9007199254741236", Fingerprint: fp, Payload: preview.Payload, Snapshot: preview.Snapshot}
	call(executePath, "tool-key", jwt, map[string]any{"authority": agentcore.Authority{Principal: p, RunID: run}, "execution": execution}, 401)
	call(executePath, "dedicated-write", grant.Token, map[string]any{"authority": auth, "execution": execution}, 403)
	auth.Principal = p
	auth.Principal.ShopID = 102
	call(executePath, "dedicated-write", jwt, map[string]any{"authority": auth, "execution": execution}, 403)
	auth.Principal = p
	access.perms = []string{"assistant.use", "products.view"}
	call(executePath, "dedicated-write", jwt, map[string]any{"authority": auth, "execution": execution}, 403)
	if prices.execute != nil {
		t.Fatal("授权失败不应进入领域")
	}
	access.perms = append(access.perms, "products.edit")
	call(executePath, "dedicated-write", jwt, map[string]any{"authority": auth, "execution": execution}, 200)
	if prices.execute.GetRef().GetStaffId() != 70 || prices.execute.GetRef().GetShopId() != 101 || prices.execute.GetLines()[0].GetBeforeCents() != 100 {
		t.Fatalf("领域参数不符: %v", prices.execute)
	}
	call("/internal/agent-executions/by-request", "dedicated-write", "", map[string]any{"owner": p.Key(), "kind": agentPriceKind, "idempotency_key": execution.ProposalID}, 200)
}

type stockFactProductRPC struct {
	productmanageservice.Client
	version int64
	req     *product.AgentStockFenceReq
}

func (p *stockFactProductRPC) ListMerchantSkus(_ context.Context, req *product.MerchantSkusReq, _ ...callopt.Option) (*product.MerchantSkusResp, error) {
	return &product.MerchantSkusResp{Items: []*product.MerchantSku{{SkuId: req.SkuIds[0], SpuId: 22, Title: "商品", SpecLabel: "黑色", Status: "on_sale", Version: &p.version}}}, nil
}

func (p *stockFactProductRPC) ExecuteAgentStockFenced(_ context.Context, req *product.AgentStockFenceReq, _ ...callopt.Option) (*inventory.AgentStockReceipt, error) {
	p.req = req
	status := "executed"
	if req.Facts[0].Version != p.version {
		status = "stale"
	}
	return &inventory.AgentStockReceipt{Status: status, Fingerprint: req.Adjustment.Fingerprint}, nil
}

type stockFactInventoryRPC struct {
	inventoryservice.Client
	req *inventory.AgentStockReq
}

func (p *stockFactInventoryRPC) PreviewAgentStock(_ context.Context, req *inventory.PreviewAgentStockReq, _ ...callopt.Option) (*inventory.AgentStockPreview, error) {
	return &inventory.AgentStockPreview{Lines: []*inventory.AgentStockLine{{SkuId: req.Items[0].SkuId, Version: 1, Available: 4, Delta: req.Items[0].Delta}}}, nil
}
func (p *stockFactInventoryRPC) GetAgentStockReceipt(_ context.Context, _ *inventory.AgentStockRef, _ ...callopt.Option) (*inventory.AgentStockReceipt, error) {
	return &inventory.AgentStockReceipt{Status: "not_found"}, nil
}
func (p *stockFactInventoryRPC) ExecuteAgentStock(_ context.Context, req *inventory.AgentStockReq, _ ...callopt.Option) (*inventory.AgentStockReceipt, error) {
	p.req = req
	return &inventory.AgentStockReceipt{Status: req.GetPreconditionStatus(), Fingerprint: req.Fingerprint}, nil
}
func TestMerchantStockProductVersionChangesBeforeConfirmation(t *testing.T) {
	prod := &stockFactProductRPC{version: 1}
	stock := &stockFactInventoryRPC{}
	g := &gateway{products: prod, inventory: stock}
	preview, err := g.stockChangePreview(t.Context(), 101, json.RawMessage(`{"items":[{"sku_id":"123","delta":4}]}`))
	if err != nil {
		t.Fatal(err)
	}
	fp, err := agentcore.ProposalFingerprint(agentStockKind, preview.Payload, preview.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	prod.version++
	p := agentcore.Principal{ID: 70, ShopID: 101}
	got, err := g.executeStockChange(t.Context(), p, 30, agentcore.Execution{Payload: preview.Payload, Snapshot: preview.Snapshot, Fingerprint: fp})
	if err != nil || got != "stale" || prod.req.GetFacts()[0].GetVersion() != 1 {
		t.Fatalf("商品版本变化应提交持久 stale 回执：%s %v", got, err)
	}
}
