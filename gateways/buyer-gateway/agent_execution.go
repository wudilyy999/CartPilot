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
	"golang.org/x/sync/errgroup"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	agent "github.com/Zesadv7/voyacart-agent/services/agent"
)

const agentCartKind = "cart_changes"

type agentCheckoutPayload struct {
	SessionID string `json:"checkout_session_id"`
}

type agentCheckoutSnapshot struct {
	Version string `json:"version"`
}

type agentCartPayload struct {
	Mode    string            `json:"mode"`
	SKUs    []string          `json:"sku_ids,omitempty"`
	Changes []agentCartChange `json:"changes,omitempty"`
}

type agentCartLine struct {
	cart.AgentRemoveLine
	SKU string `json:"sku_id"`
}

type agentCartChange struct {
	SKU      string `json:"sku_id"`
	Action   string `json:"action"`
	Quantity *int32 `json:"quantity"`
}

type agentCartProduct struct {
	SPU       string `json:"spu_id"`
	Shop      string `json:"shop_id"`
	Title     string `json:"title"`
	Image     string `json:"image"`
	Spec      string `json:"spec_label"`
	Price     int64  `json:"price_cents"`
	Limit     int32  `json:"purchase_limit"`
	Available int32  `json:"available"`
}

type agentCartWriteLine struct {
	SKU     string            `json:"sku_id"`
	Before  *agentCartLine    `json:"before,omitempty"`
	Product *agentCartProduct `json:"product,omitempty"`
}

type agentPreviewLine struct {
	Label       string `json:"label"`
	Detail      string `json:"detail,omitempty"`
	Before      string `json:"before,omitempty"`
	After       string `json:"after,omitempty"`
	AmountCents *int64 `json:"amount_cents,omitempty"`
}

func (a *appState) agentExecutionScope(kind string) string {
	if a.agentHTTP.writeKey != "" && a.agentHTTP.effectsKey != "" {
		switch {
		case kind == agentCartKind && a.carts != nil:
			return "cart.write"
		case kind == agentCouponKind && a.promos != nil:
			return "coupon.write"
		case kind == agentAftersaleKind && a.aftersales != nil && a.orders != nil:
			return "aftersale.write"
		case kind == agent.CheckoutSubmitKind && a.orders != nil:
			return "checkout.write"
		}
	}
	return ""
}

func (a *appState) agentPreview(ctx context.Context, c *app.RequestContext) {
	kind := c.Param("kind")
	scope := a.agentExecutionScope(kind)
	if scope == "" {
		a.fail(ctx, c, errs.Degraded("agent_transactional_execution"))
		return
	}
	var in struct {
		Authority agent.Authority `json:"authority"`
		Args      json.RawMessage `json:"args"`
	}
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("预览参数不正确"))
		return
	}
	p := in.Authority.Principal
	if _, err := agentID(in.Authority.RunID); err != nil ||
		(kind == agent.CheckoutSubmitKind && (p.Act != "user" || p.BuyerSessionID == "")) ||
		(kind != agent.CheckoutSubmitKind && p.Act != "agent") {
		a.fail(ctx, c, errs.AgentScopeDenied)
		return
	}
	uid, err := a.agentBuyer(ctx, agentCredential(c), in.Authority, scope)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	var out agent.Preview
	switch kind {
	case agentCartKind:
		out, err = a.previewAgentCart(ctx, uid, in.Args)
	case agentCouponKind:
		out, err = a.previewAgentCoupons(ctx, uid, in.Args)
	case agentAftersaleKind:
		out, err = a.previewAgentAftersale(ctx, uid, in.Args)
	case agent.CheckoutSubmitKind:
		out, err = a.previewAgentCheckout(ctx, uid, in.Args)
	}
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	out.VerifiedAt = time.Now().UTC()
	c.JSON(http.StatusOK, out)
}

func (a *appState) previewAgentCart(ctx context.Context, uid int64, raw json.RawMessage) (agent.Preview, error) {
	var args struct {
		Changes []agentCartChange `json:"changes"`
	}
	if err := json.Unmarshal(raw, &args); err != nil || len(args.Changes) == 0 || len(args.Changes) > 120 {
		return agent.Preview{}, errs.Invalid("购物车预览参数不正确")
	}
	ids := make([]int64, 0, len(args.Changes))
	seen := make(map[int64]bool, len(args.Changes))
	removeOnly := true
	for _, change := range args.Changes {
		id, err := agentID(change.SKU)
		if err != nil || seen[id] || change.Quantity == nil {
			return agent.Preview{}, errs.Invalid("购物车规格不正确或重复")
		}
		switch change.Action {
		case "remove":
			if *change.Quantity != 0 {
				return agent.Preview{}, errs.Invalid("移除数量必须为 0")
			}
		case "add", "set":
			removeOnly = false
			if *change.Quantity <= 0 {
				return agent.Preview{}, errs.Invalid("数量至少为 1")
			}
		default:
			return agent.Preview{}, errs.Invalid("购物车操作不正确")
		}
		ids, seen[id] = append(ids, id), true
	}
	if !removeOnly {
		return a.previewAgentCartWrite(ctx, uid, args.Changes, ids)
	}
	facts, err := a.carts.PreviewAgentRemove(rpc.WithAgentEffectsKey(ctx, a.agentHTTP.effectsKey), &cart.RemoveReq{UserId: uid, SkuIds: ids})
	if err != nil {
		return agent.Preview{}, err
	}
	specCtx, cancel := context.WithTimeout(ctx, time.Second)
	products, err := a.agentCartProducts(specCtx, ids, nil)
	cancel()
	if err != nil {
		// 移除失效商品仍可用，规格无法读取时用 SKU 区分。
		a.log.WarnContext(ctx, "助手购物车移除规格查询失败", "err", err)
	}
	payload := agentCartPayload{Mode: agent.CartRemoveMode}
	lines := make([]agentPreviewLine, 0, len(ids))
	snapshot := make([]agentCartLine, 0, len(ids))
	for _, l := range facts.GetLines() {
		id := idString(l.GetSkuId())
		payload.SKUs = append(payload.SKUs, id)
		snapshot = append(snapshot, agentCartLine{AgentRemoveLine: *l, SKU: id})
		lines = append(lines, agentPreviewLine{Label: l.GetTitle(), Detail: agentCartRemoveDetail(id, products[l.GetSkuId()].Spec), Before: fmt.Sprintf("%d 件", l.GetQuantity()), After: "移除整行"})
	}
	return agentPreviewJSON(agent.Preview{
		Title: "从购物车移除商品", Effect: "确认后会一次移除以下购物车商品。", Source: "购物车",
	}, payload, snapshot, lines)
}

// agentCartProducts 批量读取权威当前价、上下架、限购与库存；缺失规格留给预览/复核判断。
func (a *appState) agentCartProducts(ctx context.Context, ids, stockIDs []int64) (map[int64]agentCartProduct, error) {
	facts := make(map[int64]agentCartProduct, len(ids))
	if len(ids) == 0 {
		return facts, nil
	}
	var stock *inventory.GetStockResp
	batches := make([]*product.SkuSnapshots, (len(ids)+skuBatchMax-1)/skuBatchMax)
	group, groupCtx := errgroup.WithContext(ctx)
	if len(stockIDs) > 0 {
		group.Go(func() error {
			var err error
			stock, err = a.stocks.GetStock(groupCtx, &inventory.ListSkusReq{SkuIds: stockIDs})
			return err
		})
	}
	for i := range batches {
		group.Go(func() error {
			var err error
			batches[i], err = a.products.GetSkus(groupCtx, &product.GetSkusReq{SkuIds: ids[i*skuBatchMax : min((i+1)*skuBatchMax, len(ids))]})
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	available := make(map[int64]int32, len(ids))
	if len(stockIDs) > 0 {
		for _, level := range stock.GetItems() {
			available[level.GetSkuId()] = level.GetAvailable()
		}
	}
	for _, batch := range batches {
		for _, sku := range batch.GetItems() {
			facts[sku.GetSkuId()] = agentCartProduct{SPU: idString(sku.GetSpuId()), Shop: idString(sku.GetShopId()), Title: sku.GetTitle(), Image: sku.GetImage(), Spec: sku.GetSpecLabel(), Price: sku.GetPriceCents(), Limit: sku.GetPurchaseLimit(), Available: available[sku.GetSkuId()]}
		}
	}
	return facts, nil
}

func (a *appState) previewAgentCartWrite(ctx context.Context, uid int64, changes []agentCartChange, ids []int64) (agent.Preview, error) {
	byID := make(map[int64]agentCartChange, len(ids))
	var productIDs []int64
	for i, id := range ids {
		change := changes[i]
		change.SKU = idString(id)
		byID[id] = change
		if change.Action != "remove" {
			productIDs = append(productIDs, id)
		}
	}
	slices.Sort(ids)
	products, err := a.agentCartProducts(ctx, ids, productIDs)
	if err != nil {
		return agent.Preview{}, err
	}
	facts, err := a.carts.PreviewAgentCartWrite(rpc.WithAgentEffectsKey(ctx, a.agentHTTP.effectsKey), &cart.ByUserReq{UserId: uid})
	if err != nil {
		return agent.Preview{}, err
	}
	bySKU := make(map[int64]*cart.AgentRemoveLine, len(facts.GetLines()))
	for _, line := range facts.GetLines() {
		bySKU[line.GetSkuId()] = line
	}
	payload := agentCartPayload{Mode: agent.CartWriteMode}
	snapshot := make([]agentCartWriteLine, 0, len(ids))
	lines := make([]agentPreviewLine, 0, len(ids))
	n := len(bySKU)
	for _, id := range ids {
		change, before := byID[id], bySKU[id]
		row := agentCartWriteLine{SKU: change.SKU}
		line := agentPreviewLine{Before: "不在购物车"}
		if before != nil {
			row.Before = &agentCartLine{AgentRemoveLine: *before, SKU: change.SKU}
			line.Before = fmt.Sprintf("%d 件", before.GetQuantity())
		} else if change.Action != "add" {
			return agent.Preview{}, errs.Business("CART_LINE_NOT_FOUND", "购物车中没有该商品").With("sku_ids", []string{change.SKU})
		}
		if change.Action == "remove" {
			n--
			line.Label, line.Detail, line.After = before.GetTitle(), agentCartRemoveDetail(change.SKU, products[id].Spec), "移除整行"
		} else {
			fact, ok := products[id]
			if !ok {
				return agent.Preview{}, errs.Business("ITEM_UNAVAILABLE", "商品已下架").With("sku_ids", []string{change.SKU})
			}
			if min(fact.Available, fact.Limit) <= 0 {
				return agent.Preview{}, errs.Business("INVENTORY_INSUFFICIENT", "这个规格暂时缺货").With("sku_ids", []string{change.SKU})
			}
			row.Product = &fact
			if before == nil {
				n++
			}
			wanted, quantity := agentCartQuantity(change, row)
			line.Label, line.Detail, line.After, line.AmountCents = fact.Title, fact.Spec, fmt.Sprintf("%d 件", quantity), new(fact.Price)
			if int64(quantity) < wanted {
				line.After += "（按可买上限调整）"
			}
		}
		payload.Changes = append(payload.Changes, change)
		snapshot = append(snapshot, row)
		lines = append(lines, line)
	}
	if n > 120 {
		return agent.Preview{}, errs.Business("CART_FULL", "购物车已满")
	}
	return agentPreviewJSON(agent.Preview{Title: "调整购物车商品", Effect: "确认后会一次更新以下购物车商品。价格为当前单价。", Source: "购物车、商品与库存"}, payload, snapshot, lines)
}

func agentCartRemoveDetail(sku, spec string) string {
	if spec != "" {
		return fmt.Sprintf("%s · SKU %s", spec, sku)
	}
	return "SKU " + sku
}

func agentCartQuantity(change agentCartChange, row agentCartWriteLine) (int64, int32) {
	wanted := int64(*change.Quantity)
	if change.Action == "add" && row.Before != nil {
		wanted += int64(row.Before.Quantity)
	}
	return wanted, int32(min(wanted, int64(row.Product.Limit), int64(row.Product.Available)))
}

func (a *appState) previewAgentCheckout(ctx context.Context, uid int64, raw json.RawMessage) (agent.Preview, error) {
	var payload agentCheckoutPayload
	if err := json.Unmarshal(raw, &payload); err != nil || payload.SessionID == "" {
		return agent.Preview{}, errs.Invalid("缺少结算信息")
	}
	v, err := a.orders.GetCheckout(ctx, &order.CheckoutRef{BuyerId: uid, SessionId: payload.SessionID})
	if err != nil {
		return agent.Preview{}, err
	}
	if v.GetAddress() == nil {
		return agent.Preview{}, errs.Business("ADDRESS_REQUIRED", "请先在结算页选择可配送的收货地址")
	}
	lines := []agentPreviewLine{{Label: "收货地区", Detail: v.GetAddress().GetRegion()}}
	for _, shop := range v.GetShops() {
		for _, l := range shop.GetLines() {
			lines = append(lines, agentPreviewLine{Label: l.GetTitle(), Detail: fmt.Sprintf("%s · %s · %d 件", shop.GetShopName(), l.GetSpecLabel(), l.GetQuantity()),
				AmountCents: new(l.GetPriceCents()*int64(l.GetQuantity()) - l.GetDiscountCents())})
		}
	}
	lines = append(lines, agentPreviewLine{Label: "运费", AmountCents: new(v.GetPrice().GetShippingCents())},
		agentPreviewLine{Label: "订单应付", AmountCents: new(v.GetPrice().GetPayableCents())})
	return agentPreviewJSON(agent.Preview{
		Title: "提交订单", Effect: "确认后生成待支付订单，由你在收银台付款。", Source: "结算会话",
	}, payload, agentCheckoutSnapshot{Version: v.GetVersion()}, lines)
}

func agentPreviewJSON(out agent.Preview, payload, snapshot any, lines []agentPreviewLine) (agent.Preview, error) {
	var err error
	if out.Payload, err = json.Marshal(payload); err != nil {
		return out, err
	}
	if out.Snapshot, err = json.Marshal(snapshot); err != nil {
		return out, err
	}
	out.Lines, err = json.Marshal(lines)
	return out, err
}

func (a *appState) agentExecute(ctx context.Context, c *app.RequestContext) {
	kind := c.Param("kind")
	scope := a.agentExecutionScope(kind)
	if scope == "" {
		a.fail(ctx, c, errs.Degraded("agent_transactional_execution"))
		return
	}
	var in struct {
		Authority agent.Authority `json:"authority"`
		Execution agent.Execution `json:"execution"`
	}
	if !decode(c, &in) || kind != in.Execution.Kind {
		a.fail(ctx, c, errs.Invalid("执行参数不正确"))
		return
	}
	p := in.Authority.Principal
	if _, err := agentID(in.Authority.RunID); err != nil || p.Act != "user" || p.BuyerSessionID == "" {
		a.fail(ctx, c, errs.AgentScopeDenied)
		return
	}
	uid, err := a.agentBuyer(ctx, agentCredential(c), in.Authority, scope)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	proposalID, err := agentID(in.Execution.ProposalID)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	hash, err := agent.ProposalFingerprint(kind, in.Execution.Payload, in.Execution.Snapshot)
	if err != nil || hash != in.Execution.Fingerprint {
		a.fail(ctx, c, errs.New(http.StatusConflict, "PROPOSAL_INTEGRITY", "预览内容指纹不一致"))
		return
	}
	var out agent.Outcome
	switch kind {
	case agentCartKind:
		out, err = a.executeAgentCart(ctx, uid, proposalID, in.Execution)
	case agentCouponKind:
		out, err = a.executeAgentCoupons(ctx, uid, proposalID, in.Execution)
	case agentAftersaleKind:
		out, err = a.executeAgentAftersale(ctx, uid, proposalID, in.Execution)
	default:
		out, err = a.executeAgentCheckout(ctx, uid, proposalID, in.Execution)
	}
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.log.InfoContext(ctx, "助手确认执行回执", "kind", kind, "proposal_id", proposalID, "status", out.Status)
	c.JSON(http.StatusOK, out)
}

func (a *appState) executeAgentCart(ctx context.Context, uid, proposalID int64, in agent.Execution) (agent.Outcome, error) {
	var payload agentCartPayload
	var snapshot []agentCartLine
	if json.Unmarshal(in.Payload, &payload) != nil {
		return agent.Outcome{}, agent.ApprovalUnavailable
	}
	if payload.Mode == agent.CartWriteMode {
		return a.executeAgentCartWrite(ctx, uid, proposalID, in, payload)
	}
	if payload.Mode != agent.CartRemoveMode {
		return agent.Outcome{}, agent.ApprovalUnavailable
	}
	if json.Unmarshal(in.Snapshot, &snapshot) != nil || len(snapshot) == 0 ||
		!slices.EqualFunc(payload.SKUs, snapshot, func(id string, l agentCartLine) bool { return id == l.SKU }) {
		return agent.Outcome{}, errs.Invalid("购物车快照不正确")
	}
	lines := make([]*cart.AgentRemoveLine, 0, len(snapshot))
	for _, row := range snapshot {
		id, err := agentID(row.SKU)
		if err != nil {
			return agent.Outcome{}, err
		}
		line := row.AgentRemoveLine
		line.SkuId = id
		lines = append(lines, &line)
	}
	result, err := a.carts.ExecuteAgentRemove(rpc.WithAgentEffectsKey(ctx, a.agentHTTP.effectsKey), &cart.AgentRemoveReq{
		Ref: &cart.AgentRemoveRef{UserId: uid, ProposalId: proposalID}, Fingerprint: in.Fingerprint, Lines: lines,
	})
	if err != nil {
		return agent.Outcome{}, err
	}
	return agentCartOutcome(result), nil
}

func (a *appState) executeAgentCartWrite(ctx context.Context, uid, proposalID int64, in agent.Execution, payload agentCartPayload) (agent.Outcome, error) {
	var snapshot []agentCartWriteLine
	if json.Unmarshal(in.Snapshot, &snapshot) != nil || len(snapshot) == 0 || len(snapshot) > 120 || len(snapshot) != len(payload.Changes) {
		return agent.Outcome{}, errs.Invalid("购物车快照不正确")
	}
	ref := &cart.AgentRemoveRef{UserId: uid, ProposalId: proposalID}
	ctx = rpc.WithAgentEffectsKey(ctx, a.agentHTTP.effectsKey)
	// 重试先查已落库的原提案回执，避免商品服务不可用或事实改变影响重放。
	receipt, err := a.carts.GetAgentRemoveReceipt(ctx, ref)
	if err != nil {
		return agent.Outcome{}, err
	}
	if receipt.GetStatus() != "not_found" {
		if receipt.GetFingerprint() != in.Fingerprint || receipt.GetMode() != agent.CartWriteMode {
			return agent.Outcome{}, errs.IdempotencyReused
		}
		return agentCartOutcome(receipt), nil
	}
	changes := make([]*cart.AgentCartChange, 0, len(snapshot))
	var ids []int64
	for i, row := range snapshot {
		change := payload.Changes[i]
		id, err := agentID(row.SKU)
		if err != nil || row.SKU != change.SKU || change.Quantity == nil {
			return agent.Outcome{}, errs.Invalid("购物车快照不正确")
		}
		c := &cart.AgentCartChange{SkuId: id, Action: change.Action}
		if row.Before != nil {
			if row.Before.SKU != row.SKU {
				return agent.Outcome{}, errs.Invalid("购物车快照不正确")
			}
			line := row.Before.AgentRemoveLine
			line.SkuId = id
			c.Before = &line
		}
		switch change.Action {
		case "remove":
			if *change.Quantity != 0 || row.Product != nil || c.Before == nil {
				return agent.Outcome{}, errs.Invalid("购物车移除快照不正确")
			}
		case "add", "set":
			if row.Product == nil || *change.Quantity <= 0 || (change.Action == "set" && c.Before == nil) {
				return agent.Outcome{}, errs.Invalid("购物车数量快照不正确")
			}
			fact := row.Product
			spu, err := agentID(fact.SPU)
			if err != nil {
				return agent.Outcome{}, err
			}
			shop, err := agentID(fact.Shop)
			if err != nil {
				return agent.Outcome{}, err
			}
			_, quantity := agentCartQuantity(change, row)
			c.Item = &cart.CartItemInput{SkuId: id, SpuId: spu, ShopId: shop, Title: fact.Title, Image: fact.Image, PriceCents: fact.Price, Quantity: quantity, PurchaseLimit: min(fact.Limit, fact.Available)}
			c.ProductFacts = &cart.AgentCartProductFacts{PurchaseLimit: fact.Limit, Available: fact.Available, SpecLabel: fact.Spec}
			ids = append(ids, id)
		default:
			return agent.Outcome{}, errs.Invalid("购物车操作不正确")
		}
		changes = append(changes, c)
	}
	var status *string
	products, err := a.agentCartProducts(ctx, ids, ids)
	if err != nil {
		// 此时尚未调用写操作，记录确定失败；如果落库失败则返回错误供回执查询。
		a.log.WarnContext(ctx, "助手购物车商品库存复核失败", "proposal_id", proposalID, "err", err)
		status = new("failed")
	} else {
		for i, c := range changes {
			if c.GetItem() == nil {
				continue
			}
			current, ok := products[c.GetSkuId()]
			if !ok || current != *snapshot[i].Product {
				status = new("stale")
				break
			}
		}
	}
	if status != nil {
		// 复核已经确定不应修改购物车，调用方取消也应尽力持久化终态。
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		ctx = saveCtx
	}
	receipt, err = a.carts.ExecuteAgentCartWrite(ctx, &cart.AgentCartWriteReq{Ref: ref, Fingerprint: in.Fingerprint, Changes: changes, PreconditionStatus: status})
	if err != nil {
		return agent.Outcome{}, err
	}
	return agentCartOutcome(receipt), nil
}

func (a *appState) executeAgentCheckout(ctx context.Context, uid, proposalID int64, in agent.Execution) (agent.Outcome, error) {
	var payload agentCheckoutPayload
	var snapshot agentCheckoutSnapshot
	if json.Unmarshal(in.Payload, &payload) != nil || json.Unmarshal(in.Snapshot, &snapshot) != nil {
		return agent.Outcome{}, errs.Invalid("结算快照不正确")
	}
	result, err := a.orders.ExecuteAgentCheckout(rpc.WithAgentEffectsKey(ctx, a.agentHTTP.effectsKey), &order.AgentCheckoutReq{
		Ref: &order.AgentCheckoutRef{BuyerId: uid, ProposalId: proposalID}, SessionId: payload.SessionID,
		Version: snapshot.Version, Fingerprint: in.Fingerprint,
	})
	if err != nil {
		return agent.Outcome{}, err
	}
	return agentCheckoutOutcome(result)
}

func agentCartOutcome(result *cart.AgentRemoveReceipt) agent.Outcome {
	out := agent.Outcome{Status: result.GetStatus()}
	if result.GetMode() == agent.CartWriteMode {
		switch out.Status {
		case "executed":
			out.Result = json.RawMessage(`{"message":"已更新购物车商品","link":"/cart"}`)
		case "stale":
			out.Diff = json.RawMessage(`["购物车商品、价格或库存已变化，请重新预览。"]`)
		case "failed":
			out.Result = json.RawMessage(`{"message":"购物车变更未执行，请重新预览。"}`)
		}
		return out
	}
	switch out.Status {
	case "executed":
		out.Result = json.RawMessage(`{"message":"已从购物车移除商品","link":"/cart"}`)
	case "stale":
		out.Diff = json.RawMessage(`["待移除的购物车商品已变化，请重新预览。"]`)
	case "failed":
		out.Result = json.RawMessage(`{"message":"购物车正忙，本次未移除商品，请重新预览。"}`)
	}
	return out
}

func agentCheckoutOutcome(result *order.AgentCheckoutReceipt) (agent.Outcome, error) {
	out := agent.Outcome{Status: result.GetStatus()}
	var err error
	switch out.Status {
	case "executed":
		out.Result, err = json.Marshal(map[string]string{"message": "已提交订单，请前往收银台付款", "link": "/pay/" + result.GetTradeNo()})
	case "stale":
		out.Diff, err = json.Marshal([]string{result.GetMessage()})
	}
	return out, err
}

func (a *appState) agentExecutionReceipt(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Owner string `json:"owner"`
		Kind  string `json:"kind"`
		Key   string `json:"idempotency_key"`
	}
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("查单参数不正确"))
		return
	}
	proposalID, err := agentID(in.Key)
	role, owner, ok := strings.Cut(in.Owner, ":")
	userID, shopID, split := strings.Cut(owner, ":")
	uid, ownerErr := agentID(userID)
	if err != nil || ownerErr != nil || !ok || !split || (role == "buyer" && shopID != "0") {
		a.fail(ctx, c, errs.Invalid("查单参数不正确"))
		return
	}
	notFound := agent.Outcome{Status: "not_found"}
	if role != "buyer" {
		c.JSON(http.StatusOK, notFound)
		return
	}
	if a.agentExecutionScope(in.Kind) == "" {
		a.fail(ctx, c, errs.Degraded("agent_transactional_execution"))
		return
	}
	ctx = rpc.WithAgentEffectsKey(ctx, a.agentHTTP.effectsKey)
	var out agent.Outcome
	switch in.Kind {
	case agentCouponKind:
		var receipt *marketing.AgentClaimReceipt
		receipt, err = a.promos.GetAgentClaimReceipt(ctx, &marketing.AgentClaimRef{UserId: uid, ProposalId: proposalID})
		if err == nil {
			out, err = agentCouponOutcome(receipt)
		}
	case agentAftersaleKind:
		var receipt *aftersale.AgentApplyReceipt
		receipt, err = a.aftersales.GetAgentApplyReceipt(ctx, &aftersale.AgentApplyRef{BuyerId: uid, ProposalId: proposalID})
		if err == nil {
			out, err = agentAftersaleOutcome(receipt)
		}
	case agentCartKind:
		var receipt *cart.AgentRemoveReceipt
		receipt, err = a.carts.GetAgentRemoveReceipt(ctx, &cart.AgentRemoveRef{UserId: uid, ProposalId: proposalID})
		if err == nil {
			out = agentCartOutcome(receipt)
		}
	default:
		var receipt *order.AgentCheckoutReceipt
		receipt, err = a.orders.GetAgentCheckoutReceipt(ctx, &order.AgentCheckoutRef{BuyerId: uid, ProposalId: proposalID})
		if err == nil {
			out, err = agentCheckoutOutcome(receipt)
		}
	}
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}
