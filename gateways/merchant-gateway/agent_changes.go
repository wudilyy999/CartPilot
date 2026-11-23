package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	agentcore "github.com/Zesadv7/voyacart-agent/services/agent"
)

const (
	agentPriceKind = "price_changes"
	agentStockKind = "inventory_adjustments"
)

func merchantWritePermission(kind string) (string, string) {
	switch kind {
	case agentPriceKind:
		return "products.edit", "product.write"
	case agentStockKind:
		return "inventory.adjust", "inventory.write"
	default:
		return "", ""
	}
}

type priceChange struct {
	SKU   string `json:"sku_id"`
	Price int64  `json:"price_cents"`
}

type stockChange struct {
	SKU   string `json:"sku_id"`
	Delta int32  `json:"delta"`
}

type stockProductFact struct {
	SPU     string `json:"spu_id"`
	Title   string `json:"title"`
	Spec    string `json:"spec_label"`
	Status  string `json:"status"`
	Version int64  `json:"version"`
}

func stockProduct(sku *product.MerchantSku) stockProductFact {
	return stockProductFact{SPU: id(sku.GetSpuId()), Title: sku.GetTitle(), Spec: sku.GetSpecLabel(), Status: sku.GetStatus(), Version: sku.GetVersion()}
}

type stockChangeFact struct {
	Stock   *inventory.AgentStockLine `json:"stock"`
	Product stockProductFact          `json:"product"`
}

type changeLine struct {
	Label  string `json:"label"`
	Detail string `json:"detail"`
	Before string `json:"before"`
	After  string `json:"after"`
}

func (g *gateway) previewAgentChanges(ctx context.Context, c *app.RequestContext) {
	kind := c.Param("kind")
	permission, scope := merchantWritePermission(kind)
	if scope == "" || g.agentWriteKey == "" || g.agentEffectsKey == "" {
		g.fail(ctx, c, errs.Degraded("merchant_agent_execution"))
		return
	}
	var in struct {
		Authority agentcore.Authority `json:"authority"`
		Args      json.RawMessage     `json:"args"`
	}
	if !g.decodeAgentRequest(ctx, c, &in) {
		return
	}
	p := in.Authority.Principal
	if _, err := parseID("run_id", in.Authority.RunID); err != nil || p.Validate() != nil || p.Role != "merchant" || p.Act != "agent" || !p.Has(scope) {
		g.fail(ctx, c, errs.AgentScopeDenied)
		return
	}
	who, err := g.authorizeAgentTool(ctx, credential(c), in.Authority, permission, scope)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	ctx = rpc.WithAgentEffectsKey(ctx, g.agentEffectsKey)
	var preview agentcore.Preview
	switch kind {
	case agentPriceKind:
		preview, err = g.priceChangePreview(ctx, who.shop, in.Args)
	case agentStockKind:
		preview, err = g.stockChangePreview(ctx, who.shop, in.Args)
	}
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	preview.VerifiedAt = time.Now().UTC()
	c.JSON(http.StatusOK, preview)
}

func (g *gateway) priceChangePreview(ctx context.Context, shop int64, raw json.RawMessage) (agentcore.Preview, error) {
	var input struct {
		Items []priceChange `json:"items"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return agentcore.Preview{}, errs.Invalid("改价参数不合法")
	}
	items := make([]*product.PriceItem, 0, len(input.Items))
	for _, item := range input.Items {
		sku, err := parseID("sku_id", item.SKU)
		if err != nil {
			return agentcore.Preview{}, err
		}
		items = append(items, &product.PriceItem{SkuId: sku, PriceCents: item.Price})
	}
	facts, err := g.products.PreviewAgentPrice(ctx, &product.PreviewAgentPriceReq{ShopId: shop, Items: items})
	if err != nil {
		return agentcore.Preview{}, err
	}
	lines := make([]changeLine, 0, len(facts.GetLines()))
	for _, fact := range facts.GetLines() {
		lines = append(lines, changeLine{Label: fact.GetTitle(), Detail: fact.GetSpecLabel() + " · 规格 " + id(fact.GetSkuId()), Before: yuan(fact.GetBeforeCents()), After: yuan(fact.GetPriceCents())})
	}
	return changePreview(raw, facts.GetLines(), lines, "批量调整商品售价", "确认后一次修改以下规格的售价，商品或价格发生变化则需重新预览。", "商品服务")
}

func (g *gateway) stockChangePreview(ctx context.Context, shop int64, raw json.RawMessage) (agentcore.Preview, error) {
	var input struct {
		Items []stockChange `json:"items"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return agentcore.Preview{}, errs.Invalid("库存参数不合法")
	}
	items := make([]*inventory.AgentStockItem, 0, len(input.Items))
	ids := make([]int64, 0, len(input.Items))
	for _, item := range input.Items {
		sku, err := parseID("sku_id", item.SKU)
		if err != nil {
			return agentcore.Preview{}, err
		}
		items = append(items, &inventory.AgentStockItem{SkuId: sku, Delta: item.Delta})
		ids = append(ids, sku)
	}
	facts, err := g.inventory.PreviewAgentStock(ctx, &inventory.PreviewAgentStockReq{ShopId: shop, Items: items})
	if err != nil {
		return agentcore.Preview{}, err
	}
	meta, err := g.skuInfo(ctx, shop, ids)
	if err != nil {
		return agentcore.Preview{}, err
	}
	lines := make([]changeLine, 0, len(facts.GetLines()))
	snapshot := make([]stockChangeFact, 0, len(facts.GetLines()))
	for _, fact := range facts.GetLines() {
		sku := meta[fact.GetSkuId()]
		if sku == nil || sku.GetStatus() == "deleted" || sku.GetVersion() <= 0 {
			return agentcore.Preview{}, errs.NotFound
		}
		snapshot = append(snapshot, stockChangeFact{Stock: fact, Product: stockProduct(sku)})
		lines = append(lines, changeLine{Label: sku.GetTitle(), Detail: fmt.Sprintf("%s · 规格 %s · 锁定 %d · 已售 %d", sku.GetSpecLabel(), id(fact.GetSkuId()), fact.GetReserved(), fact.GetSold()),
			Before: fmt.Sprintf("%d 件可售", fact.GetAvailable()), After: fmt.Sprintf("%d 件可售（%+d）", int64(fact.GetAvailable())+int64(fact.GetDelta()), fact.GetDelta())})
	}
	return changePreview(raw, snapshot, lines, "批量调整可售库存", "确认后一次调整以下规格的可售库存，不变动锁定与已售库存；库存变化后需重新预览。", "库存、商品服务")
}

func changePreview(payload json.RawMessage, facts any, lines []changeLine, title, effect, source string) (agentcore.Preview, error) {
	snapshot, err := json.Marshal(facts)
	if err != nil {
		return agentcore.Preview{}, err
	}
	visible, err := json.Marshal(lines)
	if err != nil {
		return agentcore.Preview{}, err
	}
	return agentcore.Preview{Payload: payload, Snapshot: snapshot, Lines: visible, Title: title, Effect: effect, Source: source}, nil
}

func (g *gateway) executeAgentChanges(ctx context.Context, c *app.RequestContext) {
	kind := c.Param("kind")
	permission, scope := merchantWritePermission(kind)
	if scope == "" || g.agentEffectsKey == "" {
		g.fail(ctx, c, errs.Degraded("merchant_agent_execution"))
		return
	}
	var in struct {
		Authority agentcore.Authority `json:"authority"`
		Execution agentcore.Execution `json:"execution"`
	}
	if !g.decodeAgentRequest(ctx, c, &in) {
		return
	}
	p := in.Authority.Principal
	if _, err := parseID("run_id", in.Authority.RunID); err != nil || p.Validate() != nil || p.Role != "merchant" || p.Act != "user" || p.MerchantSessionID == "" || !p.Has(scope) || kind != in.Execution.Kind {
		g.fail(ctx, c, errs.AgentScopeDenied)
		return
	}
	claims, err := g.verify.Verify(credential(c))
	if err != nil {
		g.fail(ctx, c, errs.Unauthenticated)
		return
	}
	if claims.UserID() != p.ID || claims.Shop != id(p.ShopID) || claims.SID != p.MerchantSessionID {
		g.fail(ctx, c, errs.AgentScopeDenied)
		return
	}
	access, err := g.agentStaff(ctx, p.ID, p.ShopID, p.MerchantSessionID)
	if err != nil {
		if e, ok := errs.As(err); ok && e.Status < 500 {
			err = errs.AgentScopeDenied
		}
		g.fail(ctx, c, err)
		return
	}
	if !slices.Contains(access.GetPermissions(), permission) {
		g.fail(ctx, c, errs.AgentScopeDenied)
		return
	}
	proposal, err := parseID("proposal_id", in.Execution.ProposalID)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	fingerprint, err := agentcore.ProposalFingerprint(kind, in.Execution.Payload, in.Execution.Snapshot)
	if err != nil || fingerprint != in.Execution.Fingerprint {
		g.fail(ctx, c, errs.New(http.StatusConflict, "PROPOSAL_INTEGRITY", "预览内容指纹不一致"))
		return
	}
	ctx = rpc.WithAgentEffectsKey(ctx, g.agentEffectsKey)
	var status string
	switch kind {
	case agentPriceKind:
		var lines []*product.AgentPriceLine
		if err = json.Unmarshal(in.Execution.Snapshot, &lines); err == nil {
			var receipt *product.AgentPriceReceipt
			receipt, err = g.products.ExecuteAgentPrice(ctx, &product.AgentPriceReq{Ref: &product.AgentPriceRef{ShopId: p.ShopID, StaffId: p.ID, ProposalId: proposal}, Fingerprint: fingerprint, Lines: lines})
			if err == nil {
				status = receipt.GetStatus()
			}
		}
	case agentStockKind:
		status, err = g.executeStockChange(ctx, p, proposal, in.Execution)
	}
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, changeOutcome(kind, status))
}

func (g *gateway) executeStockChange(ctx context.Context, p agentcore.Principal, proposal int64, execution agentcore.Execution) (string, error) {
	ref := &inventory.AgentStockRef{ShopId: p.ShopID, StaffId: p.ID, ProposalId: proposal}
	request := &inventory.AgentStockReq{Ref: ref, Fingerprint: execution.Fingerprint}
	var facts []stockChangeFact
	if err := json.Unmarshal(execution.Snapshot, &facts); err != nil || len(facts) == 0 || len(facts) > 100 {
		return "", errs.Invalid("库存快照不合法")
	}
	// 旧格式无商品版本，只能持久化过期回执，要求重新预览。
	if facts[0].Stock == nil {
		if err := json.Unmarshal(execution.Snapshot, &request.Lines); err != nil {
			return "", errs.Invalid("库存快照不合法")
		}
		request.PreconditionStatus = new("stale")
		out, err := g.inventory.ExecuteAgentStock(ctx, request)
		if err != nil {
			return "", err
		}
		return out.GetStatus(), nil
	}
	catalog := make([]*product.AgentStockCatalogFact, 0, len(facts))
	for _, fact := range facts {
		if fact.Stock == nil || fact.Product.Version <= 0 {
			return "", errs.Invalid("库存快照缺少商品版本")
		}
		spu, err := parseID("spu_id", fact.Product.SPU)
		if err != nil {
			return "", err
		}
		request.Lines = append(request.Lines, fact.Stock)
		catalog = append(catalog, &product.AgentStockCatalogFact{SkuId: fact.Stock.GetSkuId(), SpuId: spu, Version: fact.Product.Version,
			Title: fact.Product.Title, SpecLabel: fact.Product.Spec, Status: fact.Product.Status})
	}
	out, err := g.products.ExecuteAgentStockFenced(ctx, &product.AgentStockFenceReq{Adjustment: request, Facts: catalog})
	if err != nil {
		return "", err
	}
	return out.GetStatus(), nil
}

func (g *gateway) agentChangeReceipt(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Owner string `json:"owner"`
		Kind  string `json:"kind"`
		Key   string `json:"idempotency_key"`
	}
	if !g.decodeAgentRequest(ctx, c, &in) {
		return
	}
	parts := strings.Split(in.Owner, ":")
	if len(parts) != 3 || parts[0] != "merchant" {
		g.fail(ctx, c, errs.Invalid("查单身份不合法"))
		return
	}
	staff, staffErr := parseID("staff_id", parts[1])
	shop, shopErr := parseID("shop_id", parts[2])
	proposal, err := parseID("proposal_id", in.Key)
	if staffErr != nil || shopErr != nil || err != nil {
		g.fail(ctx, c, errs.Invalid("查单参数不合法"))
		return
	}
	ctx = rpc.WithAgentEffectsKey(ctx, g.agentEffectsKey)
	var status string
	switch in.Kind {
	case agentPriceKind:
		var receipt *product.AgentPriceReceipt
		receipt, err = g.products.GetAgentPriceReceipt(ctx, &product.AgentPriceRef{ShopId: shop, StaffId: staff, ProposalId: proposal})
		if err == nil {
			status = receipt.GetStatus()
		}
	case agentStockKind:
		var receipt *inventory.AgentStockReceipt
		receipt, err = g.inventory.GetAgentStockReceipt(ctx, &inventory.AgentStockRef{ShopId: shop, StaffId: staff, ProposalId: proposal})
		if err == nil {
			status = receipt.GetStatus()
		}
	default:
		err = errs.Invalid("查单类型不合法")
	}
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, changeOutcome(in.Kind, status))
}

func changeOutcome(kind, status string) agentcore.Outcome {
	out := agentcore.Outcome{Status: status}
	switch status {
	case "executed":
		if kind == agentPriceKind {
			out.Result = json.RawMessage(`{"message":"已修改商品售价","link":"/products"}`)
		} else {
			out.Result = json.RawMessage(`{"message":"已调整可售库存","link":"/inventory"}`)
		}
	case "stale":
		out.Diff = json.RawMessage(`["商品或库存已发生变化，请重新生成预览。"]`)
	case "failed":
		out.Result = json.RawMessage(`{"message":"本次未修改商品或库存，请重新生成预览。"}`)
	}
	return out
}
