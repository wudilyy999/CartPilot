package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// mockAftersales 按 buyer_id 做归属校验，记录网关发给售后服务的请求。
type mockAftersales struct {
	aftersaleservice.Client
	items    map[string]*aftersale.Aftersale
	latest   []*aftersale.Aftersale
	created  []*aftersale.CreateReq
	page     *aftersale.BuyerPage
	listReq  *aftersale.ListByBuyerReq
	returns  []*aftersale.ReturnShipmentReq
	cancels  []*aftersale.BuyerReq
	escalate []*aftersale.BuyerReq
}

func (m *mockAftersales) mine(asNo string, buyer int64) (*aftersale.Aftersale, error) {
	as := m.items[asNo]
	if as == nil || as.GetBuyerId() != buyer {
		return nil, errs.NotFound
	}
	return as, nil
}

func (m *mockAftersales) Create(_ context.Context, req *aftersale.CreateReq, _ ...callopt.Option) (*aftersale.Aftersale, error) {
	m.created = append(m.created, req)
	if req.GetAmountCents() > req.GetMaxAmountCents() {
		return nil, errs.Business("AMOUNT_EXCEEDED", "退款金额超过可退上限")
	}
	return &aftersale.Aftersale{AsNo: "R1", OrderNo: req.GetOrderNo(), OrderItemId: req.GetOrderItemId(), BuyerId: req.GetBuyerId(), ShopId: req.GetShopId(),
		ShopName: req.GetShopName(), Type: req.GetType(), Status: "requested", Reason: req.GetReason(), Quantity: req.GetQuantity(), AmountCents: req.GetAmountCents(),
		DeadlineAtMs: 1_800_000_000_000, CreatedAtMs: 1_700_000_000_000, Line: req.GetLine(), Description: req.GetDescription(),
		Logs: []*aftersale.AftersaleLog{{FromStatus: "", ToStatus: "requested", Actor: "buyer", Action: "申请退货退款", Note: req.GetReason(), AtMs: 1_700_000_000_000}}}, nil
}

func (m *mockAftersales) GetForBuyer(_ context.Context, req *aftersale.BuyerReq, _ ...callopt.Option) (*aftersale.Aftersale, error) {
	return m.mine(req.GetAsNo(), req.GetBuyerId())
}

func (m *mockAftersales) ListByBuyer(_ context.Context, req *aftersale.ListByBuyerReq, _ ...callopt.Option) (*aftersale.BuyerPage, error) {
	m.listReq = req
	return m.page, nil
}

func (m *mockAftersales) LatestByItems(_ context.Context, req *aftersale.LatestByItemsReq, _ ...callopt.Option) (*aftersale.AftersaleList, error) {
	return &aftersale.AftersaleList{Items: m.latest}, nil
}

func (m *mockAftersales) SubmitReturn(_ context.Context, req *aftersale.ReturnShipmentReq, _ ...callopt.Option) (*aftersale.Aftersale, error) {
	m.returns = append(m.returns, req)
	as, err := m.mine(req.GetAsNo(), req.GetBuyerId())
	if err != nil {
		return nil, err
	}
	as.Status, as.ReturnCarrier, as.ReturnWaybillNo = "returned", &req.Carrier, &req.WaybillNo
	return as, nil
}

func (m *mockAftersales) Cancel(_ context.Context, req *aftersale.BuyerReq, _ ...callopt.Option) (*aftersale.Aftersale, error) {
	m.cancels = append(m.cancels, req)
	as, err := m.mine(req.GetAsNo(), req.GetBuyerId())
	if err != nil {
		return nil, err
	}
	if as.GetStatus() != "requested" && as.GetStatus() != "returning" {
		return nil, errs.Conflict(as.GetStatus())
	}
	as.Status = "cancelled"
	return as, nil
}

func (m *mockAftersales) Escalate(_ context.Context, req *aftersale.BuyerReq, _ ...callopt.Option) (*aftersale.Aftersale, error) {
	m.escalate = append(m.escalate, req)
	as, err := m.mine(req.GetAsNo(), req.GetBuyerId())
	if err != nil {
		return nil, err
	}
	as.Status = "escalated"
	return as, nil
}

// useOrder 为本人（买家 42）的订单列表、详情和行查询提供同一张店铺单。
func useOrder(orders *mockOrders, sum *order.OrderSummary) {
	orders.list = &order.ListOrdersResp{Items: []*order.OrderEntry{{Key: sum.GetTradeNo(), TradeNo: sum.GetTradeNo(), Orders: []*order.OrderSummary{sum}}}}
	orders.detail = &order.OrderDetail{Summary: sum}
	orders.itemOrder = sum
}

func shopOrder(status string, createdMs int64, line *order.OrderLine) *order.OrderSummary {
	return &order.OrderSummary{OrderNo: "O1", TradeNo: "T1", ShopId: 3, ShopName: "快照店名", Status: status, AftersaleStatus: "none",
		Lines: []*order.OrderLine{line}, PayCents: line.GetPayCents(), CreatedAtMs: createdMs}
}

func orderLine(refunded int64) *order.OrderLine {
	return &order.OrderLine{Id: 501, SkuId: 9, SpuId: 101, Title: "降噪耳机", Image: "https://cdn/1.png", SpecLabel: "黑", PriceCents: 4450, Quantity: 2,
		PayCents: 8900, RefundedCents: refunded}
}

func newAftersaleHarness(t *testing.T) (*cartHarness, *mockOrders, *mockAftersales) {
	h, orders, _ := newTradeHarness(t)
	aftersales := &mockAftersales{items: map[string]*aftersale.Aftersale{}}
	h.state.aftersales = aftersales
	return h, orders, aftersales
}

// 资格：已付款只能仅退款，已发货/已完成两种都可；可退 = 实付 − 已退；截止为完成（未完成按下单）后 15 天；带进行中的售后单号。
func TestAftersaleEligibility(t *testing.T) {
	h, orders, aftersales := newAftersaleHarness(t)
	now := time.Now().UnixMilli()
	day := int64(24 * time.Hour / time.Millisecond)
	completed := func(ms int64) *order.OrderSummary {
		sum := shopOrder("completed", now-30*day, orderLine(3000))
		sum.CompletedAtMs = &ms
		return sum
	}
	cases := []struct {
		name     string
		sum      *order.OrderSummary
		latest   []*aftersale.Aftersale
		types    string
		max      float64
		deadline int64
		active   string
		latestNo string
	}{
		{name: "已付款", sum: shopOrder("paid", now-day, orderLine(0)), types: "refund_only", max: 8900, deadline: now - day + 15*day},
		{name: "已发货", sum: shopOrder("shipped", now-day, orderLine(0)), types: "refund_only,return_refund", max: 8900, deadline: now - day + 15*day},
		{name: "已完成且部分已退、有进行中售后", sum: completed(now - 2*day), types: "refund_only,return_refund", max: 5900, deadline: now - 2*day + 15*day,
			latest: []*aftersale.Aftersale{{AsNo: "R7", OrderItemId: 501, Status: "requested"}}, active: "R7", latestNo: "R7"},
		{name: "完成超过 15 天", sum: completed(now - 16*day), types: "", max: 5900, deadline: now - 16*day + 15*day},
		{name: "已全额退款", sum: shopOrder("shipped", now-day, orderLine(8900)), types: "", max: 0, deadline: now - day + 15*day,
			latest: []*aftersale.Aftersale{{AsNo: "R8", OrderItemId: 501, Status: "refunded"}}, latestNo: "R8"},
		{name: "待付款", sum: shopOrder("pending_payment", now-day, orderLine(0)), types: "", max: 8900, deadline: now - day + 15*day},
	}
	for _, tc := range cases {
		useOrder(orders, tc.sum)
		aftersales.latest = tc.latest
		w := h.do("GET", "/aftersale/eligibility?order_item_id=501", "", nil)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
		got := decodeMap(t, w.Body.Bytes())
		types := []string{}
		for _, v := range got["types"].([]any) {
			types = append(types, v.(string))
		}
		line := got["line"].(map[string]any)
		if strings.Join(types, ",") != tc.types || got["max_amount_cents"] != tc.max || got["max_quantity"] != float64(2) ||
			got["deadline"] != isoTime(tc.deadline) || got["order_no"] != "O1" || got["order_status"] != tc.sum.GetStatus() ||
			got["order_item_id"] != "501" || line["id"] != "501" || line["pay_cents"] != float64(8900) || len(got["reasons"].([]any)) == 0 {
			t.Fatalf("%s: 资格不符 %s", tc.name, w.Body.String())
		}
		if active, _ := got["active_as_no"].(string); active != tc.active {
			t.Fatalf("%s: active_as_no=%q", tc.name, active)
		}
		if latestNo, _ := line["aftersale_no"].(string); latestNo != tc.latestNo {
			t.Fatalf("%s: aftersale_no=%q", tc.name, latestNo)
		}
		if tc.active != "" && line["refundable"] != false {
			t.Fatalf("%s: 有进行中售后时订单行不应可再申请", tc.name)
		}
	}
	useOrder(orders, completed(now-2*day))
	for _, received := range []int32{1, 2} {
		aftersales.latest = []*aftersale.Aftersale{{AsNo: "returned", OrderItemId: 501, Status: "refunded", ReceivedQuantity: &received}}
		w := h.do("GET", "/aftersale/eligibility?order_item_id=501", "", nil)
		got := decodeMap(t, w.Body.Bytes())
		if w.Code != 200 || got["max_quantity"] != float64(2-received) || got["max_amount_cents"] != float64(5900) || len(got["types"].([]any)) != int(3-received) || got["types"].([]any)[0] != "refund_only" {
			t.Fatalf("已收 %d: %s", received, w.Body.String())
		}
	}
	if req := orders.itemReq; req == nil || req.GetBuyerId() != 42 || req.GetOrderItemId() != 501 || orders.listReq != nil {
		t.Fatal("售后资格必须从登录买家的分片直接读取订单行")
	}
}

// 越权：别人的订单行与不存在一样是 404；缺参数 400。
func TestAftersaleEligibilityOwnership(t *testing.T) {
	h, orders, _ := newAftersaleHarness(t)
	useOrder(orders, shopOrder("shipped", time.Now().UnixMilli(), orderLine(0)))
	if w := h.do("GET", "/aftersale/eligibility?order_item_id=999", "", nil); w.Code != 404 {
		t.Fatalf("别人的订单行: %d %s", w.Code, w.Body.String())
	}
	if w := h.do("GET", "/aftersale/eligibility", "", nil); w.Code != 400 {
		t.Fatalf("缺 order_item_id: %d", w.Code)
	}
	if w := h.do("POST", "/aftersales", "as-other", map[string]any{"order_item_id": "999", "type": "refund_only", "reason": "不想要了", "quantity": 1, "amount_cents": 100}); w.Code != 404 {
		t.Fatalf("对别人的订单行申请: %d %s", w.Code, w.Body.String())
	}
}

// 申请：参数校验与 mock 一致；资格上限由网关按订单计算后交给售后服务复核，超额 422 原样透传。
func TestCreateAftersale(t *testing.T) {
	h, orders, aftersales := newAftersaleHarness(t)
	createdAt := time.Now()
	useOrder(orders, shopOrder("shipped", createdAt.UnixMilli(), orderLine(1000)))

	w := h.do("POST", "/aftersales", "as-bad", map[string]any{"order_item_id": "501", "type": "exchange", "quantity": 0, "amount_cents": "1", "description": strings.Repeat("长", 501)})
	fields, _ := decodeMap(t, w.Body.Bytes())["details"].(map[string]any)["fields"].(map[string]any)
	if w.Code != 400 || len(fields) != 5 || fields["type"] != "请选择售后类型" || fields["reason"] != "请选择原因" || fields["quantity"] != "数量不合法" ||
		fields["amount_cents"] != "金额不合法" || fields["description"] != "说明不能超过 500 字" {
		t.Fatalf("参数校验: %d %s", w.Code, w.Body.String())
	}
	body := map[string]any{"order_item_id": "501", "type": "return_refund", "reason": "质量问题", "quantity": 3, "amount_cents": 7900, "description": "  有划痕 "}
	if w := h.do("POST", "/aftersales", "as-qty", body); w.Code != 422 || decodeMap(t, w.Body.Bytes())["code"] != "QUANTITY_EXCEEDED" {
		t.Fatalf("超数量: %d %s", w.Code, w.Body.String())
	}
	body["quantity"], body["amount_cents"] = 1, 7901
	if w := h.do("POST", "/aftersales", "as-amount", body); w.Code != 422 || decodeMap(t, w.Body.Bytes())["code"] != "AMOUNT_EXCEEDED" {
		t.Fatalf("超额: %d %s", w.Code, w.Body.String())
	}
	if len(aftersales.created) != 1 {
		t.Fatalf("参数与数量不合法时不应调用售后服务: %d", len(aftersales.created))
	}

	body["amount_cents"] = 7900
	orders.detailErr = errors.New("旧收货快照无法读取")
	w = h.do("POST", "/aftersales", "as-ok", body)
	if w.Code != 201 {
		t.Fatalf("申请: %d %s", w.Code, w.Body.String())
	}
	req := aftersales.created[len(aftersales.created)-1]
	if req.GetBuyerId() != 42 || req.GetShopId() != 3 || req.GetOrderNo() != "O1" || req.GetTradeNo() != "T1" || req.GetMaxAmountCents() != 7900 ||
		req.GetDescription() != "有划痕" || req.GetShopName() != "快照店名" || req.GetLine().GetPayCents() != 8900 || req.GetLine().GetSkuId() != 9 ||
		req.GetApplyDeadlineAtMs() != createdAt.Add(15*24*time.Hour).UnixMilli() {
		t.Fatalf("发给售后服务的请求不符: %+v", req)
	}
	got := decodeMap(t, w.Body.Bytes())
	if got["as_no"] != "R1" || got["status"] != "requested" || got["shop"].(map[string]any)["name"] != "旗舰店" ||
		got["line"].(map[string]any)["id"] != "501" || got["deadline_at"] == nil || len(got["logs"].([]any)) != 1 {
		t.Fatalf("售后视图: %s", w.Body.String())
	}

	replay := h.do("POST", "/aftersales", "as-ok", body)
	if replay.Code != 201 || replay.Body.String() != w.Body.String() || len(aftersales.created) != 2 {
		t.Fatalf("已受理的同键售后应复用回执，写入次数=%d", len(aftersales.created))
	}

	useOrder(orders, shopOrder("paid", time.Now().UnixMilli(), orderLine(0)))
	if w := h.do("POST", "/aftersales", "as-paid", body); w.Code != 422 || decodeMap(t, w.Body.Bytes())["code"] != "AFTERSALE_NOT_ALLOWED" {
		t.Fatalf("已付款不能退货退款: %d %s", w.Code, w.Body.String())
	}
}

// 详情：协商记录最新在前；买家可执行操作对齐 mock；商家拒绝理由与运单号拼装；别人的售后单 404；订单已删除时用申请快照。
func TestAftersaleDetailView(t *testing.T) {
	h, orders, aftersales := newAftersaleHarness(t)
	useOrder(orders, shopOrder("shipped", time.Now().UnixMilli(), orderLine(0)))
	address := "上海市浦东新区 张三 13800000000"
	snapshot := &aftersale.LineSnapshot{SkuId: 9, SpuId: 101, Title: "申请时的标题", PriceCents: 4450, Quantity: 2, PayCents: 8900}
	aftersales.items["R1"] = &aftersale.Aftersale{AsNo: "R1", OrderNo: "O1", OrderItemId: 501, BuyerId: 42, ShopId: 3, ShopName: "快照店名", Type: "return_refund",
		Status: "returning", Reason: "质量问题", Quantity: 1, AmountCents: 4000, DeadlineAtMs: 1_800_000_000_000, CreatedAtMs: 1_000, ReturnAddress: &address, Line: snapshot,
		Logs: []*aftersale.AftersaleLog{
			{ToStatus: "requested", Actor: "buyer", Action: "申请退货退款", Note: "质量问题", AtMs: 1_000},
			{FromStatus: "requested", ToStatus: "returning", Actor: "merchant", Action: "商家同意退货", Note: address, AtMs: 2_000},
		}}
	aftersales.items["R9"] = &aftersale.Aftersale{AsNo: "R9", OrderNo: "O9", BuyerId: 7, Status: "requested", Line: snapshot}

	w := h.do("GET", "/aftersales/R1", "", nil)
	got := decodeMap(t, w.Body.Bytes())
	logs := got["logs"].([]any)
	if w.Code != 200 || logs[0].(map[string]any)["action"] != "商家同意退货" || logs[1].(map[string]any)["actor"] != "buyer" ||
		strings.Join([]string{got["actions"].([]any)[0].(string), got["actions"].([]any)[1].(string)}, ",") != "cancel,ship_return" ||
		got["return_address"] != address || got["deadline_at"] != isoTime(1_800_000_000_000) || got["line"].(map[string]any)["title"] != "降噪耳机" {
		t.Fatalf("退货中详情: %d %s", w.Code, w.Body.String())
	}
	if w := h.do("GET", "/aftersales/R9", "", nil); w.Code != 404 {
		t.Fatalf("别人的售后单: %d", w.Code)
	}

	w = h.do("POST", "/aftersales/R1/return-shipment", "ship-1", map[string]any{"carrier": "顺丰", "waybill_no": "SF12345678"})
	got = decodeMap(t, w.Body.Bytes())
	if w.Code != 200 || got["return_waybill"] != "顺丰 SF12345678" || len(got["actions"].([]any)) != 0 || aftersales.returns[0].GetBuyerId() != 42 {
		t.Fatalf("填写运单: %d %s", w.Code, w.Body.String())
	}

	rejected := aftersales.items["R1"]
	rejected.Status = "rejected"
	rejected.Logs = append(rejected.Logs, &aftersale.AftersaleLog{FromStatus: "returned", ToStatus: "rejected", Actor: "merchant", Action: "商家拒绝", Note: "包装已拆影响二次销售", AtMs: 3_000})
	orders.detail = nil
	w = h.do("GET", "/aftersales/R1", "", nil)
	got = decodeMap(t, w.Body.Bytes())
	if w.Code != 200 || got["merchant_claim"] != "包装已拆影响二次销售" || got["deadline_at"] != nil || got["actions"].([]any)[0] != "escalate" ||
		got["line"].(map[string]any)["title"] != "申请时的标题" {
		t.Fatalf("已拒绝且订单已删除: %d %s", w.Code, w.Body.String())
	}
}

// 撤销与申请介入：都以登录买家身份调用，别人的售后单 404，服务端状态冲突原样透传。
func TestAftersaleBuyerOperations(t *testing.T) {
	h, orders, aftersales := newAftersaleHarness(t)
	useOrder(orders, shopOrder("shipped", time.Now().UnixMilli(), orderLine(0)))
	snapshot := &aftersale.LineSnapshot{SkuId: 9, Quantity: 2, PayCents: 8900}
	aftersales.items["R1"] = &aftersale.Aftersale{AsNo: "R1", OrderNo: "O1", OrderItemId: 501, BuyerId: 42, ShopId: 3, Status: "requested", Line: snapshot}
	aftersales.items["R2"] = &aftersale.Aftersale{AsNo: "R2", OrderNo: "O1", OrderItemId: 501, BuyerId: 42, ShopId: 3, Status: "rejected", Line: snapshot}
	aftersales.items["R9"] = &aftersale.Aftersale{AsNo: "R9", OrderNo: "O9", BuyerId: 7, Status: "requested", Line: snapshot}

	if w := h.do("POST", "/aftersales/R9/cancel", "cancel-other", nil); w.Code != 404 {
		t.Fatalf("撤销别人的售后单: %d", w.Code)
	}
	if w := h.do("POST", "/aftersales/R1/cancel", "cancel-1", nil); w.Code != 200 || decodeMap(t, w.Body.Bytes())["status"] != "cancelled" {
		t.Fatalf("撤销: %d %s", w.Code, w.Body.String())
	}
	if w := h.do("POST", "/aftersales/R1/cancel", "cancel-2", nil); w.Code != 409 {
		t.Fatalf("重复撤销应透传冲突: %d %s", w.Code, w.Body.String())
	}
	w := h.do("POST", "/aftersales/R2/escalate", "esc-1", map[string]any{"note": "商品确实有划痕"})
	if w.Code != 200 || decodeMap(t, w.Body.Bytes())["status"] != "escalated" || aftersales.escalate[0].GetNote() != "商品确实有划痕" || aftersales.escalate[0].GetBuyerId() != 42 {
		t.Fatalf("申请介入: %d %s", w.Code, w.Body.String())
	}
	if w := h.do("POST", "/aftersales/R9/escalate", "esc-other", map[string]any{"note": "理由"}); w.Code != 404 {
		t.Fatalf("对别人的售后单申请介入: %d", w.Code)
	}
	for _, req := range aftersales.cancels {
		if req.GetBuyerId() != 42 {
			t.Fatalf("撤销应带登录买家: %+v", req)
		}
	}
}

// 列表：前端 done 对应服务 finished，游标透传，非法状态 400。
func TestListAftersales(t *testing.T) {
	h, orders, aftersales := newAftersaleHarness(t)
	useOrder(orders, shopOrder("completed", time.Now().UnixMilli(), orderLine(8900)))
	next := "1700000000000.R1"
	aftersales.page = &aftersale.BuyerPage{HasMore: true, NextCursor: &next, Items: []*aftersale.Aftersale{
		{AsNo: "R2", OrderNo: "O1", OrderItemId: 501, BuyerId: 42, ShopId: 3, Status: "refunded", Line: &aftersale.LineSnapshot{}},
		{AsNo: "R1", OrderNo: "O1", OrderItemId: 501, BuyerId: 42, ShopId: 3, Status: "cancelled", Line: &aftersale.LineSnapshot{}},
	}}
	w := h.do("GET", "/aftersales?status=done&cursor=c1", "", nil)
	got := decodeMap(t, w.Body.Bytes())
	if w.Code != 200 || len(got["items"].([]any)) != 2 || got["has_more"] != true || got["next_cursor"] != next ||
		aftersales.listReq.GetStatus() != "finished" || aftersales.listReq.GetCursor() != "c1" || aftersales.listReq.GetBuyerId() != 42 {
		t.Fatalf("列表: %d %s %+v", w.Code, w.Body.String(), aftersales.listReq)
	}
	if w := h.do("GET", "/aftersales", "", nil); w.Code != 200 || aftersales.listReq.GetStatus() != "all" {
		t.Fatalf("默认全部: %d %+v", w.Code, aftersales.listReq)
	}
	if w := h.do("GET", "/aftersales?status=bogus", "", nil); w.Code != 400 {
		t.Fatalf("非法状态: %d", w.Code)
	}
}
