package main

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/cloudwego/hertz/pkg/app"
	"golang.org/x/sync/errgroup"

	"github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// cartFanout 聚合购物车时并发查询店铺信息的上限。
const cartFanout = 8

// skuBatchMax 是 product.GetSkus 单次可查的规格数上限；购物车最多 120 行，需分批。
const skuBatchMax = 100

// ---------- 购物车视图（与 web/packages/contracts 的 Cart 一致） ----------

type cartLineView struct {
	SkuID             string `json:"sku_id"`
	ProductID         string `json:"product_id"`
	Title             string `json:"title"`
	Image             string `json:"image"`
	SpecLabel         string `json:"spec_label"`
	PriceCents        int64  `json:"price_cents"`
	PriceChangedCents *int64 `json:"price_changed_cents,omitempty"`
	Quantity          int32  `json:"quantity"`
	MaxQuantity       int32  `json:"max_quantity"`
	Selected          bool   `json:"selected"`
	StockState        string `json:"stock_state"`
	InvalidReason     string `json:"invalid_reason,omitempty"`
}

type cartGroupView struct {
	Shop  shopBriefView  `json:"shop"`
	Lines []cartLineView `json:"lines"`
}

// cartSummary 只汇总勾选的有效行；店铺券、平台券与运费由结算试算给出，这里如实为 0。
type cartSummary struct {
	ItemsCents            int64 `json:"items_cents"`
	ShopDiscountCents     int64 `json:"shop_discount_cents"`
	PlatformDiscountCents int64 `json:"platform_discount_cents"`
	ShippingCents         int64 `json:"shipping_cents"`
	PayableCents          int64 `json:"payable_cents"`
	SelectedCount         int32 `json:"selected_count"`
}

type cartView struct {
	Groups  []cartGroupView `json:"groups"`
	Invalid []cartLineView  `json:"invalid"`
	Summary cartSummary     `json:"summary"`
	Notice  string          `json:"notice,omitempty"`
}

// loadCart 聚合 B-CART-01：行与勾选来自 cart，标题、价格、上下架与店铺取 product，库存取 inventory；
// 失效状态与库存/上下架不一致时回写 cart，使角标和清空失效按同一口径生效。
func (a *appState) loadCart(ctx context.Context, uid int64, notice string, reconcile bool) (*cartView, error) {
	resp, err := a.carts.GetCart(ctx, &cart.ByUserReq{UserId: uid})
	if err != nil {
		return nil, err
	}
	lines := resp.GetItems()
	view := &cartView{Groups: []cartGroupView{}, Invalid: []cartLineView{}, Notice: notice}
	if len(lines) == 0 {
		return view, nil
	}
	ids := make([]int64, len(lines))
	for i, line := range lines {
		ids[i] = line.GetSkuId()
	}
	// 库存一次批量调用（inventory 单次上限 200），商品快照按 100 一批并发；
	// 下架、规格停用或店铺冻结的规格不在快照里，该行失效。
	var stock *inventory.GetStockResp
	batches := make([]*product.SkuSnapshots, (len(ids)+skuBatchMax-1)/skuBatchMax)
	group, groupCtx := errgroup.WithContext(ctx)
	group.Go(func() error {
		result, err := a.stocks.GetStock(groupCtx, &inventory.ListSkusReq{SkuIds: ids})
		stock = result
		return err
	})
	for i := range batches {
		chunk := ids[i*skuBatchMax : min((i+1)*skuBatchMax, len(ids))]
		group.Go(func() error {
			result, err := a.products.GetSkus(groupCtx, &product.GetSkusReq{SkuIds: chunk})
			batches[i] = result
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	snapshotOf := make(map[int64]*product.SkuSnapshot, len(ids))
	for _, batch := range batches {
		for _, snapshot := range batch.GetItems() {
			snapshotOf[snapshot.GetSkuId()] = snapshot
		}
	}
	stockOf := make(map[int64]*inventory.StockView, len(stock.GetItems()))
	for _, item := range stock.GetItems() {
		stockOf[item.GetSkuId()] = item
	}
	var invalidIDs, revivedIDs, shopIDs []int64
	groupOf := map[int64]int{}
	for _, line := range lines {
		snapshot, level := snapshotOf[line.GetSkuId()], stockOf[line.GetSkuId()]
		row := cartLineView{
			SkuID: strconv.FormatInt(line.GetSkuId(), 10), ProductID: strconv.FormatInt(line.GetSpuId(), 10),
			Title: line.GetTitle(), Image: line.GetImage(), PriceCents: line.GetPriceAtAddCents(),
			Quantity: line.GetQuantity(), MaxQuantity: 1, StockState: "out",
		}
		if level != nil {
			row.StockState = level.GetStockState()
		}
		if snapshot != nil {
			row.ProductID, row.Title, row.Image, row.SpecLabel, row.PriceCents = strconv.FormatInt(snapshot.GetSpuId(), 10), snapshot.GetTitle(), snapshot.GetImage(), snapshot.GetSpecLabel(), snapshot.GetPriceCents()
			if delta := snapshot.GetPriceCents() - line.GetPriceAtAddCents(); delta != 0 {
				row.PriceChangedCents = &delta
			}
		}
		switch {
		case snapshot == nil:
			row.InvalidReason = "off_shelf"
		case level == nil || level.GetAvailable() <= 0:
			row.InvalidReason = "out_of_stock"
		}
		if row.InvalidReason != "" {
			view.Invalid = append(view.Invalid, row)
			if line.GetValid() {
				invalidIDs = append(invalidIDs, line.GetSkuId())
			}
			continue
		}
		if !line.GetValid() {
			revivedIDs = append(revivedIDs, line.GetSkuId())
		}
		row.MaxQuantity = min(snapshot.GetPurchaseLimit(), level.GetAvailable())
		row.Selected = line.GetSelected()
		if row.Selected {
			view.Summary.ItemsCents += row.PriceCents * int64(row.Quantity)
			view.Summary.SelectedCount += row.Quantity
		}
		index, ok := groupOf[snapshot.GetShopId()]
		if !ok {
			index = len(view.Groups)
			groupOf[snapshot.GetShopId()] = index
			shopIDs = append(shopIDs, snapshot.GetShopId())
			view.Groups = append(view.Groups, cartGroupView{})
		}
		view.Groups[index].Lines = append(view.Groups[index].Lines, row)
	}
	view.Summary.PayableCents = view.Summary.ItemsCents
	for _, change := range []struct {
		ids   []int64
		valid bool
	}{{invalidIDs, false}, {revivedIDs, true}} {
		if !reconcile || len(change.ids) == 0 {
			continue
		}
		if _, err := a.carts.SetValidity(ctx, &cart.ValidityReq{UserId: uid, SkuIds: change.ids, Valid: change.valid}); err != nil {
			return nil, err
		}
	}
	shops, shopCtx := errgroup.WithContext(ctx)
	shops.SetLimit(cartFanout)
	for i, id := range shopIDs {
		shops.Go(func() error {
			shop, err := a.products.GetShop(shopCtx, &product.GetReq{Id: id})
			if err != nil {
				return err
			}
			view.Groups[i].Shop = toShopBrief(&product.ShopBrief{Id: shop.GetId(), Name: shop.GetName(), Wordmark: shop.GetWordmark(), Rating: shop.GetRating(), Followers: shop.GetFollowers()})
			return nil
		})
	}
	if err := shops.Wait(); err != nil {
		return nil, err
	}
	return view, nil
}

// respondCart 写操作完成后返回最新购物车视图，notice 为服务端的调整说明。
// 走到这里时写入已经提交，读视图失败不是写操作的确定结果：把 notice 交给幂等层标记已提交，同键重试经 cartWrite 只重新读视图。
func (a *appState) respondCart(ctx context.Context, c *app.RequestContext, notice string) {
	view, err := a.loadCart(ctx, current(c).uid, notice, true)
	if err != nil {
		c.Set(committedKey, notice)
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

// cartWrite 包裹返回整车视图的写接口：重放已提交的写入时不再执行写入（换规格的旧行已删除、改数量会重新检查可售），
// 只用当时的说明重新生成视图；与 GET 一样，聚合视图时仍会同步商品有效状态。
func (a *appState) cartWrite(write app.HandlerFunc) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if notice, ok := c.Get(replayKey); ok {
			a.respondCart(ctx, c, notice.(string))
			return
		}
		write(ctx, c)
	}
}

func (a *appState) getCart(ctx context.Context, c *app.RequestContext) {
	a.respondCart(ctx, c, "")
}

// sellable 取规格的权威快照与当前可买上限（限购与可售库存取小）：下架 ITEM_UNAVAILABLE，无库存 INVENTORY_INSUFFICIENT。
func (a *appState) sellable(ctx context.Context, skuID int64) (*product.SkuSnapshot, int32, error) {
	ids := []string{strconv.FormatInt(skuID, 10)}
	snapshot, err := a.products.GetSku(ctx, &product.GetReq{Id: skuID})
	if errs.Is(err, errs.NotFound) {
		return nil, 0, errs.Business("ITEM_UNAVAILABLE", "商品已下架").With("sku_ids", ids)
	}
	if err != nil {
		return nil, 0, err
	}
	stock, err := a.stocks.GetStock(ctx, &inventory.ListSkusReq{SkuIds: []int64{skuID}})
	if err != nil {
		return nil, 0, err
	}
	var available int32
	for _, item := range stock.GetItems() {
		available = item.GetAvailable()
	}
	if available <= 0 {
		return nil, 0, errs.Business("INVENTORY_INSUFFICIENT", "这个规格暂时缺货").With("sku_ids", ids)
	}
	return snapshot, min(snapshot.GetPurchaseLimit(), available), nil
}

// addCartItem 对应 B-CART-02：201 返回最终数量与角标件数，超出可买上限时按上限加入并给出说明。
func (a *appState) addCartItem(ctx context.Context, c *app.RequestContext) {
	var input struct {
		SkuID    string `json:"sku_id"`
		Quantity int32  `json:"quantity"`
	}
	if err := c.BindJSON(&input); err != nil {
		a.fail(ctx, c, errs.Invalid("加购参数不合法"))
		return
	}
	skuID, err := strconv.ParseInt(input.SkuID, 10, 64)
	if err != nil || skuID <= 0 || input.Quantity <= 0 {
		a.fail(ctx, c, errs.Invalid("商品规格与数量不合法"))
		return
	}
	snapshot, limit, err := a.sellable(ctx, skuID)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	added, err := a.carts.Add(ctx, &cart.AddReq{UserId: current(c).uid, Item: &cart.CartItemInput{
		SkuId: skuID, Quantity: input.Quantity, SpuId: snapshot.GetSpuId(), ShopId: snapshot.GetShopId(), Title: snapshot.GetTitle(), Image: snapshot.GetImage(), PriceCents: snapshot.GetPriceCents(), PurchaseLimit: limit,
	}})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	body := map[string]any{"count": added.GetCount(), "quantity": added.GetQuantity()}
	if added.GetCapped() {
		body["notice"] = fmt.Sprintf("最多可买 %d 件，已按上限加入", limit)
	}
	c.JSON(http.StatusCreated, body)
}

// patchCartItem 对应 B-CART-03：按给出的字段分别换规格、改数量、勾选；删除只走 DELETE /cart/items。
func (a *appState) patchCartItem(ctx context.Context, c *app.RequestContext) {
	skuID, ok := a.parseID(ctx, c)
	if !ok {
		return
	}
	var input struct {
		Quantity *int32  `json:"quantity"`
		Selected *bool   `json:"selected"`
		SkuID    *string `json:"sku_id"`
	}
	if err := c.BindJSON(&input); err != nil {
		a.fail(ctx, c, errs.Invalid("购物车修改参数不合法"))
		return
	}
	if input.Quantity == nil && input.Selected == nil && input.SkuID == nil {
		a.fail(ctx, c, errs.Invalid("请指定要修改的数量、勾选或规格"))
		return
	}
	if input.Quantity != nil && *input.Quantity < 1 {
		a.fail(ctx, c, errs.Invalid("数量至少为 1"))
		return
	}
	uid := current(c).uid
	target := skuID
	if input.SkuID != nil {
		next, err := strconv.ParseInt(*input.SkuID, 10, 64)
		if err != nil || next <= 0 {
			a.fail(ctx, c, errs.Invalid("规格不合法"))
			return
		}
		target = next
	}
	notice := ""
	switch {
	case target != skuID:
		changed, err := a.changeCartSku(ctx, uid, skuID, target, input.Quantity)
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		notice = changed
	case input.Quantity != nil:
		snapshot, limit, err := a.sellable(ctx, skuID)
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		quantity := min(*input.Quantity, limit)
		if _, err := a.carts.SetQuantity(ctx, &cart.SetQtyReq{UserId: uid, SkuId: skuID, Quantity: quantity}); err != nil {
			a.fail(ctx, c, err)
			return
		}
		if quantity < *input.Quantity {
			notice = fmt.Sprintf("「%s」最多可买 %d 件，已调整为 %d 件", snapshot.GetTitle(), limit, limit)
		}
	}
	if input.Selected != nil {
		if _, err := a.carts.Select(ctx, &cart.SelectReq{UserId: uid, SkuIds: []int64{target}, Selected: *input.Selected}); err != nil {
			a.fail(ctx, c, err)
			return
		}
	}
	a.respondCart(ctx, c, notice)
}

// changeCartSku 换规格：只能换成同一商品的其他规格；未给数量时沿用旧行数量，返回给买家的说明。
func (a *appState) changeCartSku(ctx context.Context, uid, from, to int64, quantity *int32) (string, error) {
	current, err := a.carts.GetCart(ctx, &cart.ByUserReq{UserId: uid})
	if err != nil {
		return "", err
	}
	var line *cart.CartLine
	for _, item := range current.GetItems() {
		if item.GetSkuId() == from {
			line = item
		}
	}
	if line == nil {
		return "", errs.Business("CART_LINE_NOT_FOUND", "购物车中没有该商品")
	}
	snapshot, limit, err := a.sellable(ctx, to)
	if err != nil {
		return "", err
	}
	if snapshot.GetSpuId() != line.GetSpuId() {
		return "", errs.Invalid("只能换成同一商品的其他规格")
	}
	wanted := line.GetQuantity()
	if quantity != nil {
		wanted = *quantity
	}
	changed, err := a.carts.ChangeSku(ctx, &cart.ChangeSkuReq{UserId: uid, FromSkuId: from, Item: &cart.CartItemInput{
		SkuId: to, Quantity: wanted, SpuId: snapshot.GetSpuId(), ShopId: snapshot.GetShopId(), Title: snapshot.GetTitle(), Image: snapshot.GetImage(), PriceCents: snapshot.GetPriceCents(), PurchaseLimit: limit,
	}})
	if err != nil {
		return "", err
	}
	if changed.GetMerged() {
		return "已更换规格，并与购物车中相同规格合并", nil
	}
	return "已更换规格", nil
}

func (a *appState) removeCartItems(ctx context.Context, c *app.RequestContext) {
	var input struct {
		SkuIDs []string `json:"sku_ids"`
	}
	if err := c.BindJSON(&input); err != nil {
		a.fail(ctx, c, errs.Invalid("商品列表不合法"))
		return
	}
	ids, err := cartIDs(input.SkuIDs)
	if err != nil || len(ids) == 0 {
		a.fail(ctx, c, errs.Invalid("请选择要移除的商品"))
		return
	}
	if _, err := a.carts.Remove(ctx, &cart.RemoveReq{UserId: current(c).uid, SkuIds: ids}); err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.respondCart(ctx, c, "")
}

func (a *appState) selectCartItems(ctx context.Context, c *app.RequestContext) {
	var input struct {
		SkuIDs   []string `json:"sku_ids"`
		ShopID   string   `json:"shop_id"`
		Selected *bool    `json:"selected"`
	}
	if err := c.BindJSON(&input); err != nil || input.Selected == nil {
		a.fail(ctx, c, errs.Invalid("勾选参数不完整"))
		return
	}
	ids, err := cartIDs(input.SkuIDs)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	if input.SkuIDs != nil && len(ids) == 0 {
		a.fail(ctx, c, errs.Invalid("商品列表不能为空"))
		return
	}
	req := &cart.SelectReq{UserId: current(c).uid, SkuIds: ids, Selected: *input.Selected}
	if input.ShopID != "" {
		if input.SkuIDs != nil {
			a.fail(ctx, c, errs.Invalid("店铺与商品筛选不能同时指定"))
			return
		}
		shopID, err := strconv.ParseInt(input.ShopID, 10, 64)
		if err != nil || shopID <= 0 {
			a.fail(ctx, c, errs.Invalid("店铺ID不合法"))
			return
		}
		req.ShopId = &shopID
	}
	if _, err := a.carts.Select(ctx, req); err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.respondCart(ctx, c, "")
}

// clearInvalidCart 先按当前库存与上下架聚合一次（回写失效标记），再删除失效行。
func (a *appState) clearInvalidCart(ctx context.Context, c *app.RequestContext) {
	uid := current(c).uid
	if _, err := a.loadCart(ctx, uid, "", true); err != nil {
		a.fail(ctx, c, err)
		return
	}
	if _, err := a.carts.ClearInvalid(ctx, &cart.ByUserReq{UserId: uid}); err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.respondCart(ctx, c, "")
}

func (a *appState) cartCount(ctx context.Context, c *app.RequestContext) {
	result, err := a.carts.Count(ctx, &cart.ByUserReq{UserId: current(c).uid})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]int32{"count": result.GetCount()})
}

func cartIDs(raw []string) ([]int64, error) {
	if len(raw) > 120 {
		return nil, errs.Invalid("单次最多处理120件商品")
	}
	ids := make([]int64, 0, len(raw))
	for _, value := range raw {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil || id <= 0 {
			return nil, errs.Invalid("商品ID不合法")
		}
		ids = append(ids, id)
	}
	return ids, nil
}
