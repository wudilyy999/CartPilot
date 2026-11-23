package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"
	"golang.org/x/sync/errgroup"

	aftersale "github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/aftersalepolicy"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

// ---------- 售后（B-AS-01..07，与 buyer types AftersaleView / EligibilityView 一致） ----------

// aftersaleReasons 买家可选的售后原因。
var aftersaleReasons = []string{"不想要了", "商品与描述不符", "质量问题", "少件或漏发", "收到时已损坏", "尺码或规格不合适", "物流太慢"}

// finishedAftersale 已结束的售后状态；其余状态在买家看来都是进行中。
var finishedAftersale = map[string]bool{"refunded": true, "rejected": true, "closed": true, "cancelled": true, "ruled": true}

type aftersaleLineView struct {
	orderLineView
	AftersaleNo *string `json:"aftersale_no,omitempty"`
}

type eligibilityView struct {
	OrderItemID    string            `json:"order_item_id"`
	Types          []string          `json:"types"`
	MaxQuantity    int32             `json:"max_quantity"`
	MaxAmountCents int64             `json:"max_amount_cents"`
	Deadline       string            `json:"deadline"`
	Reasons        []string          `json:"reasons"`
	Line           aftersaleLineView `json:"line"`
	OrderNo        string            `json:"order_no"`
	OrderStatus    string            `json:"order_status"`
	ActiveAsNo     *string           `json:"active_as_no,omitempty"`
}

type aftersaleLogView struct {
	Time   string  `json:"time"`
	Actor  string  `json:"actor"`
	Action string  `json:"action"`
	Note   *string `json:"note,omitempty"`
}

type aftersaleView struct {
	AsNo                string             `json:"as_no"`
	OrderNo             string             `json:"order_no"`
	Line                aftersaleLineView  `json:"line"`
	Shop                shopBriefView      `json:"shop"`
	Type                string             `json:"type"`
	Status              string             `json:"status"`
	Reason              string             `json:"reason"`
	Description         *string            `json:"description,omitempty"`
	Quantity            int32              `json:"quantity"`
	AmountCents         int64              `json:"amount_cents"`
	ShippingRefundCents int64              `json:"shipping_refund_cents,omitempty"`
	CreatedAt           string             `json:"created_at"`
	DeadlineAt          *string            `json:"deadline_at,omitempty"`
	ReturnAddress       *string            `json:"return_address,omitempty"`
	ReturnWaybill       *string            `json:"return_waybill,omitempty"`
	MerchantClaim       *string            `json:"merchant_claim,omitempty"`
	Logs                []aftersaleLogView `json:"logs"`
	Actions             []string           `json:"actions"`
}

// eligibility 按订单状态与订单行实付、已退计算资格：已付款只能仅退款，已发货与已完成两种都可，可退金额为 0 时不可申请。
func eligibility(sum *order.OrderSummary, line *order.OrderLine) (types []string, maxAmount int64, deadline time.Time) {
	maxAmount = line.GetPayCents() - line.GetRefundedCents()
	start := sum.GetCreatedAtMs()
	if sum.CompletedAtMs != nil {
		start = sum.GetCompletedAtMs()
	}
	deadline = time.UnixMilli(start).Add(aftersalepolicy.ApplicationWindow)
	types = []string{}
	if maxAmount <= 0 || time.Now().After(deadline) {
		return types, maxAmount, deadline
	}
	switch sum.GetStatus() {
	case "paid":
		types = []string{"refund_only"}
	case "shipped", "completed":
		types = []string{"refund_only", "return_refund"}
	}
	return types, maxAmount, deadline
}

// findOrderLine 按登录买家和订单行主键读取资格评估所需的摘要。
func (a *appState) findOrderLine(ctx context.Context, uid, itemID int64) (*order.OrderSummary, *order.OrderLine, error) {
	sum, err := a.orders.GetOrderByItem(rpc.WithBuyerKey(ctx, a.buyerItemKey), &order.OrderItemRef{BuyerId: uid, OrderItemId: itemID})
	if err != nil {
		return nil, nil, err
	}
	return sum, sum.Lines[0], nil
}

// latestAftersales 本人这些订单行各自最近的一张售后单。
func (a *appState) latestAftersales(ctx context.Context, uid int64, lines []*order.OrderLine) (map[int64]*aftersale.Aftersale, error) {
	ids := make([]int64, 0, len(lines))
	for _, line := range lines {
		ids = append(ids, line.GetId())
	}
	got, err := a.aftersales.LatestByItems(ctx, &aftersale.LatestByItemsReq{BuyerId: uid, OrderItemIds: ids})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*aftersale.Aftersale, len(got.GetItems()))
	for _, as := range got.GetItems() {
		out[as.GetOrderItemId()] = as
	}
	return out, nil
}

func toAftersaleLine(sum *order.OrderSummary, line *order.OrderLine, latest *aftersale.Aftersale) aftersaleLineView {
	view := aftersaleLineView{orderLineView: toOrderSummary(&order.OrderSummary{
		Status: sum.GetStatus(), AftersaleStatus: sum.GetAftersaleStatus(), Lines: []*order.OrderLine{line},
	}, shopBriefView{}).Lines[0]}
	if latest != nil {
		view.AftersaleNo = &latest.AsNo
		view.Refundable = view.Refundable && finishedAftersale[latest.GetStatus()]
	}
	return view
}

func (a *appState) aftersaleEligibility(ctx context.Context, c *app.RequestContext) {
	uid := current(c).uid
	itemID, err := strconv.ParseInt(c.Query("order_item_id"), 10, 64)
	if err != nil || itemID <= 0 {
		a.fail(ctx, c, errs.InvalidField("order_item_id", "缺少 order_item_id"))
		return
	}
	sum, line, err := a.findOrderLine(ctx, uid, itemID)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	latest, err := a.latestAftersales(ctx, uid, []*order.OrderLine{line})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	types, maxAmount, deadline := eligibility(sum, line)
	remaining := line.GetQuantity()
	if prior := latest[itemID]; prior != nil {
		remaining = max(0, remaining-prior.GetReceivedQuantity())
	}
	if remaining == 0 {
		types = slices.DeleteFunc(types, func(t string) bool { return t == "return_refund" })
	}
	view := eligibilityView{
		OrderItemID: idString(itemID), Types: types, MaxQuantity: remaining, MaxAmountCents: maxAmount,
		Deadline: isoTime(deadline.UnixMilli()), Reasons: aftersaleReasons,
		Line: toAftersaleLine(sum, line, latest[itemID]), OrderNo: sum.GetOrderNo(), OrderStatus: sum.GetStatus(),
	}
	if as := latest[itemID]; as != nil && !finishedAftersale[as.GetStatus()] {
		view.ActiveAsNo = &as.AsNo
	}
	c.JSON(http.StatusOK, view)
}

// toAftersaleView 拼装售后视图；买家可执行的操作与前端 mock 的 aftersaleView 一致。
func toAftersaleView(as *aftersale.Aftersale, sum *order.OrderSummary, line *order.OrderLine, shop shopBriefView) aftersaleView {
	view := aftersaleView{
		AsNo: as.GetAsNo(), OrderNo: as.GetOrderNo(), Line: toAftersaleLine(sum, line, as), Shop: shop, Type: as.GetType(), Status: as.GetStatus(),
		Reason: as.GetReason(), Quantity: as.GetQuantity(), AmountCents: as.GetAmountCents(), ShippingRefundCents: as.GetShippingRefundCents(), CreatedAt: isoTime(as.GetCreatedAtMs()),
		ReturnAddress: as.ReturnAddress, Logs: make([]aftersaleLogView, 0, len(as.GetLogs())), Actions: []string{},
	}
	if as.GetDescription() != "" {
		view.Description = &as.Description
	}
	if !finishedAftersale[as.GetStatus()] && as.DeadlineAtMs > 0 {
		view.DeadlineAt = isoPtr(&as.DeadlineAtMs)
	}
	if as.ReturnCarrier != nil {
		waybill := as.GetReturnCarrier() + " " + as.GetReturnWaybillNo()
		view.ReturnWaybill = &waybill
	}
	for i := len(as.GetLogs()) - 1; i >= 0; i-- {
		log := as.GetLogs()[i]
		entry := aftersaleLogView{Time: isoTime(log.GetAtMs()), Actor: log.GetActor(), Action: log.GetAction()}
		if log.GetNote() != "" {
			entry.Note = &log.Note
		}
		if log.GetToStatus() == "rejected" && view.MerchantClaim == nil {
			view.MerchantClaim = &log.Note
		}
		view.Logs = append(view.Logs, entry)
	}
	switch as.GetStatus() {
	case "requested", "approved":
		view.Actions = append(view.Actions, "cancel")
	case "returning":
		view.Actions = append(view.Actions, "cancel", "ship_return")
	case "rejected":
		view.Actions = append(view.Actions, "escalate")
	}
	return view
}

// aftersaleViews 为售后单补齐订单行与店铺卡片：订单仍可读时用当前订单行（含已退金额），订单已删除时用申请时的快照。
func (a *appState) aftersaleViews(ctx context.Context, uid int64, list []*aftersale.Aftersale) ([]aftersaleView, error) {
	details := map[string]*order.OrderDetail{}
	for _, as := range list {
		details[as.GetOrderNo()] = nil
	}
	nos := make([]string, 0, len(details))
	for no := range details {
		nos = append(nos, no)
	}
	results := make([]*order.OrderDetail, len(nos))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(cartFanout)
	for i, no := range nos {
		group.Go(func() error {
			detail, err := a.orders.GetOrder(groupCtx, &order.OrderRef{BuyerId: uid, OrderNo: no})
			if errs.Is(err, errs.NotFound) {
				return nil
			}
			results[i] = detail
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	names := map[int64]string{}
	for i, no := range nos {
		details[no] = results[i]
	}
	for _, as := range list {
		names[as.GetShopId()] = as.GetShopName()
	}
	briefs, err := a.shopBriefs(ctx, names)
	if err != nil {
		return nil, err
	}
	views := make([]aftersaleView, 0, len(list))
	for _, as := range list {
		snap := as.GetLine()
		sum := &order.OrderSummary{Status: "deleted"}
		line := &order.OrderLine{Id: as.GetOrderItemId(), SkuId: snap.GetSkuId(), SpuId: snap.GetSpuId(), Title: snap.GetTitle(), Image: snap.GetImage(),
			SpecLabel: snap.GetSpecLabel(), PriceCents: snap.GetPriceCents(), Quantity: snap.GetQuantity(), PayCents: snap.GetPayCents(), Reviewed: true}
		if detail := details[as.GetOrderNo()]; detail != nil {
			sum = detail.GetSummary()
			for _, l := range sum.GetLines() {
				if l.GetId() == as.GetOrderItemId() {
					line = l
				}
			}
		}
		views = append(views, toAftersaleView(as, sum, line, briefs[as.GetShopId()]))
	}
	return views, nil
}

func (a *appState) respondAftersale(ctx context.Context, c *app.RequestContext, status int, as *aftersale.Aftersale) {
	views, err := a.aftersaleViews(ctx, current(c).uid, []*aftersale.Aftersale{as})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(status, views[0])
}

// createAftersale B-AS-02：参数校验与前端 mock 一致；资格（类型、数量、金额上限）由网关按订单计算后交给售后服务复核。
func (a *appState) createAftersale(ctx context.Context, c *app.RequestContext) {
	var input struct {
		OrderItemID string          `json:"order_item_id"`
		Type        string          `json:"type"`
		Reason      string          `json:"reason"`
		Quantity    json.RawMessage `json:"quantity"`
		AmountCents json.RawMessage `json:"amount_cents"`
		Description string          `json:"description"`
	}
	if !decode(c, &input) {
		a.fail(ctx, c, errs.Invalid("请检查售后信息"))
		return
	}
	fields := map[string]string{}
	if input.Type != "refund_only" && input.Type != "return_refund" {
		fields["type"] = "请选择售后类型"
	}
	if input.Reason == "" {
		fields["reason"] = "请选择原因"
	}
	quantity, err := strconv.ParseInt(string(input.Quantity), 10, 32)
	if err != nil || quantity < 1 {
		fields["quantity"] = "数量不合法"
	}
	amount, err := strconv.ParseInt(string(input.AmountCents), 10, 64)
	if err != nil {
		fields["amount_cents"] = "金额不合法"
	}
	description := strings.TrimSpace(input.Description)
	if utf8.RuneCountInString(input.Description) > 500 {
		fields["description"] = "说明不能超过 500 字"
	}
	if len(fields) > 0 {
		a.fail(ctx, c, errs.Invalid("请检查售后信息").With("fields", fields))
		return
	}
	itemID, err := strconv.ParseInt(input.OrderItemID, 10, 64)
	if err != nil || itemID <= 0 {
		a.fail(ctx, c, errs.InvalidField("order_item_id", "缺少 order_item_id"))
		return
	}
	uid := current(c).uid
	sum, line, err := a.findOrderLine(ctx, uid, itemID)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	if quantity > int64(line.GetQuantity()) {
		a.fail(ctx, c, errs.Business("QUANTITY_EXCEEDED", fmt.Sprintf("最多可退 %d 件", line.GetQuantity())))
		return
	}
	types, maxAmount, deadline := eligibility(sum, line)
	if !slices.Contains(types, input.Type) {
		a.fail(ctx, c, errs.Business("AFTERSALE_NOT_ALLOWED", "当前订单状态不支持这种售后"))
		return
	}
	req := &aftersale.CreateReq{
		OrderNo: sum.GetOrderNo(), TradeNo: sum.GetTradeNo(), OrderItemId: itemID, BuyerId: uid, ShopId: sum.GetShopId(), ShopName: sum.GetShopName(),
		ApplyDeadlineAtMs: new(deadline.UnixMilli()),
		Type:              input.Type, Reason: input.Reason, Quantity: int32(quantity), AmountCents: amount, MaxAmountCents: maxAmount,
		Line: &aftersale.LineSnapshot{SkuId: line.GetSkuId(), SpuId: line.GetSpuId(), Title: line.GetTitle(), Image: line.GetImage(), SpecLabel: line.GetSpecLabel(),
			PriceCents: line.GetPriceCents(), Quantity: line.GetQuantity(), PayCents: line.GetPayCents()},
	}
	if description != "" {
		req.Description = &description
	}
	briefs, err := a.shopBriefs(ctx, map[int64]string{sum.ShopId: sum.ShopName})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	as, err := a.aftersales.Create(ctx, req)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusCreated, toAftersaleView(as, sum, line, briefs[sum.ShopId]))
}

func (a *appState) getAftersale(ctx context.Context, c *app.RequestContext) {
	as, err := a.aftersales.GetForBuyer(ctx, &aftersale.BuyerReq{AsNo: c.Param("no"), BuyerId: current(c).uid})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.respondAftersale(ctx, c, http.StatusOK, as)
}

// listAftersales B-AS-07：前端标签 done 对应服务的 finished。
func (a *appState) listAftersales(ctx context.Context, c *app.RequestContext) {
	status := c.Query("status")
	switch status {
	case "", "all":
		status = "all"
	case "active":
	case "done":
		status = "finished"
	default:
		a.fail(ctx, c, errs.InvalidField("status", "售后状态只能是 all、active 或 done"))
		return
	}
	req := &aftersale.ListByBuyerReq{BuyerId: current(c).uid, Status: status}
	if cursor := c.Query("cursor"); cursor != "" {
		req.Cursor = &cursor
	}
	page, err := a.aftersales.ListByBuyer(ctx, req)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items, err := a.aftersaleViews(ctx, current(c).uid, page.GetItems())
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	body := map[string]any{"items": items, "has_more": page.GetHasMore()}
	if page.NextCursor != nil {
		body["next_cursor"] = page.GetNextCursor()
	}
	c.JSON(http.StatusOK, body)
}

func (a *appState) shipAftersaleReturn(ctx context.Context, c *app.RequestContext) {
	var input struct {
		Carrier   string `json:"carrier"`
		WaybillNo string `json:"waybill_no"`
	}
	if !decode(c, &input) {
		a.fail(ctx, c, errs.Invalid("请选择快递公司并填写 8–20 位运单号").With("fields", map[string]string{"waybill_no": "格式不正确"}))
		return
	}
	as, err := a.aftersales.SubmitReturn(ctx, &aftersale.ReturnShipmentReq{AsNo: c.Param("no"), BuyerId: current(c).uid, Carrier: input.Carrier, WaybillNo: input.WaybillNo})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.respondAftersale(ctx, c, http.StatusOK, as)
}

func (a *appState) cancelAftersale(ctx context.Context, c *app.RequestContext) {
	as, err := a.aftersales.Cancel(ctx, &aftersale.BuyerReq{AsNo: c.Param("no"), BuyerId: current(c).uid})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.respondAftersale(ctx, c, http.StatusOK, as)
}

func (a *appState) escalateAftersale(ctx context.Context, c *app.RequestContext) {
	var input struct {
		Note string `json:"note"`
	}
	if !decode(c, &input) {
		a.fail(ctx, c, errs.Invalid("请说明申请平台介入的理由（500 字以内）").With("fields", map[string]string{"note": "必填"}))
		return
	}
	as, err := a.aftersales.Escalate(ctx, &aftersale.BuyerReq{AsNo: c.Param("no"), BuyerId: current(c).uid, Note: &input.Note})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	a.respondAftersale(ctx, c, http.StatusOK, as)
}
