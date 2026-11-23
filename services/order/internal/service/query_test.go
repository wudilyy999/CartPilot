package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	order "github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// 最大余额法：总额守恒、每项不超过上限；审阅反例（三行各 1 元，店铺券 1 元、平台券 1.99 元）不再让某一行优惠超过行金额。
func TestAllocateLargestRemainderWithCaps(t *testing.T) {
	amounts := []int64{100, 100, 100}
	shop := allocate(100, amounts, amounts)
	rest := []int64{amounts[0] - shop[0], amounts[1] - shop[1], amounts[2] - shop[2]}
	platform := allocate(199, rest, rest)
	var total int64
	for i := range amounts {
		if shop[i]+platform[i] > amounts[i] {
			t.Fatalf("第 %d 行优惠 %d 超过行金额", i, shop[i]+platform[i])
		}
		total += shop[i] + platform[i]
	}
	if total != 299 || shop[0] != 34 || shop[1] != 33 || shop[2] != 33 {
		t.Fatalf("shop=%v platform=%v", shop, platform)
	}
	// 店铺分摊：上限为基数 − 1 分，每店至少实付 1 分。
	shares := allocate(1998, []int64{1000, 1000}, []int64{999, 999})
	if shares[0] != 999 || shares[1] != 999 {
		t.Fatalf("shares = %v", shares)
	}
	// 大额乘积不溢出。
	big := allocate(1<<40, []int64{1 << 40, 1 << 40}, []int64{1 << 40, 1 << 40})
	if big[0]+big[1] != 1<<40 {
		t.Fatalf("big = %v", big)
	}
}

// 同一结算会话：不同请求号并发提交只成一单，其余得到 409 处理中或会话已用完；
// 认领过期后的兜底由交易单唯一键 (buyer_id, checkout_session_id) 拦截。
func TestPlaceOrderClaimsSession(t *testing.T) {
	f := newCheckout(t)
	f.s.stock = &syncStock{reserved: map[string]bool{}, released: map[string]bool{}}
	ctx := context.Background()
	view := f.create(t)
	var group sync.WaitGroup
	var mu sync.Mutex
	trades := map[string]bool{}
	codes := map[string]int{}
	for i := range 6 {
		group.Go(func() {
			res, err := f.s.PlaceOrder(ctx, &order.PlaceOrderReq{BuyerId: buyer, IdempotencyKey: fmt.Sprintf("tab-%d", i), SessionId: view.GetId(), Version: view.GetVersion()})
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				e, ok := errs.As(err)
				if !ok {
					t.Errorf("非业务错误: %v", err)
					return
				}
				codes[e.Code]++
				return
			}
			trades[res.GetTrade().GetTradeNo()] = true
		})
	}
	group.Wait()
	if len(trades) != 1 || codes["IDEMPOTENCY_IN_PROGRESS"]+codes["CHECKOUT_EXPIRED"] != 5 {
		t.Fatalf("trades=%v codes=%v", trades, codes)
	}
	var winner string
	for no := range trades {
		winner = no
	}
	// 绕过认领直接用同一会话再建一单：唯一键拦下，退回预占。
	req := createReq("bypass")
	sessionID := view.GetId()
	req.CheckoutSessionId = &sessionID
	if _, err := f.s.CreateTrade(ctx, req); !errs.Is(err, errCheckoutSubmitted) {
		t.Fatalf("同一会话第二单应拒绝: %v", err)
	}
	stock := f.s.stock.(*syncStock)
	stock.mu.Lock()
	defer stock.mu.Unlock()
	for trade := range stock.reserved {
		if trade != winner && !stock.released[trade] {
			t.Fatalf("未成单的预占 %s 没有释放", trade)
		}
	}
	if stock.released[winner] {
		t.Fatal("成单的预占被释放")
	}
}

// 下单失败（锁券失败）会释放认领，买家可以用新的请求号重新提交同一会话。
func TestPlaceOrderReleasesClaimOnFailure(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	view := f.create(t)
	f.coupons.lockErr = errs.Business("COUPON_UNAVAILABLE", "部分券不可用")
	if _, err := f.s.PlaceOrder(ctx, &order.PlaceOrderReq{BuyerId: buyer, IdempotencyKey: "first", SessionId: view.GetId(), Version: view.GetVersion()}); err == nil {
		t.Fatal("锁券失败应报错")
	}
	f.coupons.lockErr = nil
	res, err := f.s.PlaceOrder(ctx, &order.PlaceOrderReq{BuyerId: buyer, IdempotencyKey: "second", SessionId: view.GetId(), Version: view.GetVersion()})
	if err != nil || res.GetTrade().GetTradeNo() == "" {
		t.Fatalf("重新提交 = %+v, %v", res, err)
	}
}

// twoShopReq 两家店的交易：店铺 10 一行耳机，店铺 20 两行（同 SKU 拆两行用于再买一单合并）。
func (f *checkoutFixture) twoShopReq(key string) *order.CreateTradeReq {
	addr, _ := json.Marshal(map[string]string{"receiver": "林雾", "phone": "13812345678", "region": "上海市 浦东新区", "detail": "世纪大道 1 号"})
	shop10, subsidy := int64(500), int64(300)
	tpl, coupon := int64(51), int64(501)
	return &order.CreateTradeReq{BuyerId: buyer, IdempotencyKey: key, Receiver: f.box.Seal(string(addr), receiverAAD(buyer)), Shops: []*order.ShopInput{
		{ShopId: 10, ShopName: new("声学工坊"), ShippingCents: 0, CouponTemplateId: &tpl, CouponId: &coupon, Items: []*order.ItemInput{
			{SkuId: 1, SpuId: 100, Title: "耳机", Spec: "黑色", Image: "a.png", PriceCents: 10000, Quantity: 1, ShopDiscountCents: &shop10, PlatformDiscountCents: &subsidy},
		}},
		{ShopId: 20, ShopName: new("居家研究所"), ShippingCents: 800, Remark: new("放门口"), Items: []*order.ItemInput{
			{SkuId: 3, SpuId: 102, Title: "马克杯", Spec: "白", Image: "b.png", PriceCents: 3000, Quantity: 1},
			{SkuId: 3, SpuId: 102, Title: "马克杯", Spec: "白", Image: "b.png", PriceCents: 3000, Quantity: 2},
		}},
	}}
}

func (f *checkoutFixture) place(t *testing.T, key string) *order.CreatedTrade {
	t.Helper()
	res, err := f.s.CreateTrade(context.Background(), f.twoShopReq(key))
	if err != nil {
		t.Fatal(err)
	}
	return res.GetTrade()
}

// listAll 以每页 limit 个条目翻完全部订单。
func listAll(t *testing.T, s *Service, status string, limit int32) []*order.OrderEntry {
	t.Helper()
	var out []*order.OrderEntry
	req := &order.ListOrdersReq{BuyerId: buyer, Limit: limit}
	if status != "" {
		req.Status = &status
	}
	for range 20 {
		resp, err := s.ListOrders(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if len(resp.GetItems()) > int(limit) {
			t.Fatalf("一页 %d 个条目，超过 %d", len(resp.GetItems()), limit)
		}
		out = append(out, resp.GetItems()...)
		if !resp.GetHasMore() {
			return out
		}
		req.Cursor = resp.NextCursor
	}
	t.Fatal("翻页没有结束")
	return nil
}

// 买家订单：待付款的同一交易合并为一个条目，其余按店铺单；按状态与派生状态筛选；游标翻页不重不漏。
func TestListOrdersMergesPendingAndPaginates(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	pending := f.place(t, "pending")
	paid := f.place(t, "paid")
	if err := f.s.markPaid(ctx, paid.GetTradeNo(), "P-1", paid.GetPayCents(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	done := f.place(t, "done")
	if err := f.s.markPaid(ctx, done.GetTradeNo(), "P-2", done.GetPayCents(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	doneNo := done.GetOrderNos()[0]
	for _, step := range []func(context.Context, *order.OrderRef) (*order.EmptyResult_, error){f.s.ShipOrder, f.s.ConfirmReceipt} {
		if _, err := step(ctx, &order.OrderRef{OrderNo: doneNo, BuyerId: buyer}); err != nil {
			t.Fatal(err)
		}
	}
	latest := f.place(t, "latest")

	// 全部：pending 合并 1 条 + paid 2 条 + done 2 条 + latest 合并 1 条 = 6 条。
	for _, limit := range []int32{1, 2, 4, 50} {
		entries := listAll(t, f.s, "", limit)
		if len(entries) != 6 {
			t.Fatalf("limit=%d 条目 %d", limit, len(entries))
		}
		seen := map[string]bool{}
		for _, e := range entries {
			if seen[e.GetKey()] {
				t.Fatalf("limit=%d 重复条目 %s", limit, e.GetKey())
			}
			seen[e.GetKey()] = true
		}
	}
	entries := listAll(t, f.s, "", 50)
	if first := entries[0]; !first.GetMerged() || first.GetTradeNo() != latest.GetTradeNo() {
		t.Fatalf("最新的应是待付款合并条目: %+v", first)
	}
	var merged *order.OrderEntry
	for _, e := range entries {
		if e.GetKey() == pending.GetTradeNo() {
			merged = e
		}
	}
	if merged == nil || !merged.GetMerged() || len(merged.GetOrders()) != 2 || merged.GetPayCents() != pending.GetPayCents() || merged.PayDeadlineMs == nil {
		t.Fatalf("合并条目 = %+v", merged)
	}
	o10 := merged.GetOrders()[0]
	if o10.GetShopName() == "" || o10.PayDeadlineMs == nil || len(o10.GetLines()) == 0 {
		t.Fatalf("合并条目的店铺单 = %+v", o10)
	}
	for _, o := range merged.GetOrders() {
		if o.GetShopId() == 10 && (len(o.GetLines()) != 1 || o.GetLines()[0].GetPayCents() != 10000-800 || o.GetLines()[0].GetSpecLabel() != "黑色") {
			t.Fatalf("订单行 = %+v", o.GetLines())
		}
	}

	// 待发货：paid 交易两张 + done 交易里没发货的店铺 20 一张。
	if got := listAll(t, f.s, statusPaid, 1); len(got) != 3 || got[0].GetMerged() {
		t.Fatalf("待发货 = %d", len(got))
	}
	if got := listAll(t, f.s, statusPending, 1); len(got) != 2 {
		t.Fatalf("待付款 = %d", len(got))
	}
	review := listAll(t, f.s, "to_review", 50)
	if len(review) != 1 || review[0].GetKey() != doneNo || review[0].GetOrders()[0].CompletedAtMs == nil || review[0].GetOrders()[0].GetLines()[0].GetReviewed() {
		t.Fatalf("待评价 = %+v", review)
	}
	shard := f.s.router.ByBuyer(buyer)
	if _, err := shard.DB.ExecContext(ctx, shard.SQL(`UPDATE {order_item} SET reviewed_at=UTC_TIMESTAMP(3) WHERE order_no=?`, "order_item"), doneNo); err != nil {
		t.Fatal(err)
	}
	if got := listAll(t, f.s, "to_review", 50); len(got) != 0 {
		t.Fatalf("评价后不应在待评价: %d", len(got))
	}
	if _, err := f.s.ListOrders(ctx, &order.ListOrdersReq{BuyerId: buyer, Limit: 10, Status: new("unknown")}); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("未知状态应 400: %v", err)
	}
	if _, err := f.s.ListOrders(ctx, &order.ListOrdersReq{BuyerId: buyer, Limit: 10, Cursor: new("bad")}); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("坏游标应 400: %v", err)
	}
	if resp, err := f.s.ListOrders(ctx, &order.ListOrdersReq{BuyerId: buyer + 1, Limit: 10}); err != nil || len(resp.GetItems()) != 0 {
		t.Fatalf("他人订单不可见: %+v, %v", resp, err)
	}
}

// 订单详情：地址解密脱敏、价格与优惠明细快照、状态时间线；收银台；取消写原因。
func TestOrderDetailTradeAndCancel(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	trade := f.place(t, "detail")
	var no10 string
	for _, o := range trade.GetOrders() {
		if o.GetShopId() == 10 {
			no10 = o.GetOrderNo()
		}
	}
	detail, err := f.s.GetOrder(ctx, &order.OrderRef{OrderNo: no10, BuyerId: buyer})
	if err != nil {
		t.Fatal(err)
	}
	if detail.GetAddress().GetPhoneMasked() != "138****5678" || detail.GetAddress().GetReceiver() != "林雾" {
		t.Fatalf("地址 = %+v", detail.GetAddress())
	}
	price := detail.GetPrice()
	if price.GetItemsCents() != 10000 || price.GetShopDiscountCents() != 500 || price.GetPlatformDiscountCents() != 300 || price.GetPayableCents() != 9200 {
		t.Fatalf("价格 = %+v", price)
	}
	if len(detail.GetDiscounts()) != 2 || detail.GetTradeOrderCount() != 2 || detail.GetTradePayCents() != trade.GetPayCents() ||
		detail.GetSummary().PayDeadlineMs == nil || len(detail.GetTimeline()) != 1 || detail.GetTimeline()[0].GetStatus() != statusPending {
		t.Fatalf("详情 = %+v", detail)
	}
	if _, err := f.s.GetOrder(ctx, &order.OrderRef{OrderNo: no10, BuyerId: buyer + 64}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他人订单应 404: %v", err)
	}
	view, err := f.s.GetTrade(ctx, &order.GetTradeReq{BuyerId: buyer, TradeNo: trade.GetTradeNo()})
	if err != nil || view.GetStatus() != statusPending || len(view.GetOrders()) != 2 || view.GetPayCents() != trade.GetPayCents() {
		t.Fatalf("收银台 = %+v, %v", view, err)
	}
	if _, err := f.s.GetTrade(ctx, &order.GetTradeReq{BuyerId: buyer + 64, TradeNo: trade.GetTradeNo()}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他人交易应 404: %v", err)
	}
	if _, err := f.s.CancelByBuyer(ctx, &order.CancelReq{BuyerId: buyer, OrderNo: no10, Reason: new("不想要了")}); err != nil {
		t.Fatal(err)
	}
	detail, err = f.s.GetOrder(ctx, &order.OrderRef{OrderNo: no10, BuyerId: buyer})
	if err != nil || detail.GetCloseReason() != "买家取消：不想要了" || detail.ClosedAtMs == nil || detail.GetSummary().PayDeadlineMs != nil {
		t.Fatalf("取消后 = %+v, %v", detail, err)
	}
}

// 催发货每天一次并通知商家；再买一单合并同规格；只有完成或关闭的订单能删除，删除后不可见。
func TestRemindRebuyDelete(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	trade := f.place(t, "after")
	var no10, no20 string
	for _, o := range trade.GetOrders() {
		if o.GetShopId() == 10 {
			no10 = o.GetOrderNo()
		} else {
			no20 = o.GetOrderNo()
		}
	}
	ref10, ref20 := &order.OrderRef{OrderNo: no10, BuyerId: buyer}, &order.OrderRef{OrderNo: no20, BuyerId: buyer}
	if _, err := f.s.RemindShip(ctx, ref10); !errs.Is(err, errs.Conflict("")) {
		t.Fatalf("待付款不能催发货: %v", err)
	}
	if err := f.s.markPaid(ctx, trade.GetTradeNo(), "P-9", trade.GetPayCents(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	var mu sync.Mutex
	ok, tooFrequent := 0, 0
	for range 4 {
		group.Go(func() {
			_, err := f.s.RemindShip(ctx, ref10)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				ok++
			} else if e, isBiz := errs.As(err); isBiz && e.Code == "REMIND_TOO_FREQUENT" && e.Details["next_at_ms"] != nil {
				tooFrequent++
			} else {
				t.Errorf("err = %v", err)
			}
		})
	}
	group.Wait()
	if ok != 1 || tooFrequent != 3 {
		t.Fatalf("并发催发货 成功 %d 次、太频繁 %d 次", ok, tooFrequent)
	}
	shard := f.s.router.ByBuyer(buyer)
	var events int
	if err := shard.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox WHERE JSON_EXTRACT(payload, '$.event_type')='order.remind_ship'`).Scan(&events); err != nil || events != 1 {
		t.Fatalf("催发货事件 = %d, %v", events, err)
	}
	rebuy, err := f.s.Rebuy(ctx, ref20)
	if err != nil || len(rebuy.GetItems()) != 1 || rebuy.GetItems()[0].GetQuantity() != 3 || rebuy.GetItems()[0].GetTitle() != "马克杯" {
		t.Fatalf("再买一单 = %+v, %v", rebuy, err)
	}
	if _, err := f.s.Rebuy(ctx, &order.OrderRef{OrderNo: no20, BuyerId: buyer + 64}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他人订单应 404: %v", err)
	}
	if _, err := f.s.DeleteOrder(ctx, ref10); !errs.Is(err, errs.Conflict("")) {
		t.Fatalf("待发货不能删除: %v", err)
	}
	for _, step := range []func(context.Context, *order.OrderRef) (*order.EmptyResult_, error){f.s.ShipOrder, f.s.ConfirmReceipt, f.s.DeleteOrder, f.s.DeleteOrder} {
		if _, err := step(ctx, ref10); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.GetOrder(ctx, ref10); !errs.Is(err, errs.NotFound) {
		t.Fatalf("删除后详情应 404: %v", err)
	}
	for _, e := range listAll(t, f.s, "", 50) {
		if e.GetKey() == no10 {
			t.Fatal("删除后列表仍可见")
		}
	}
	if _, err := f.s.DeleteOrder(ctx, &order.OrderRef{OrderNo: "O-missing", BuyerId: buyer}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("不存在的订单应 404: %v", err)
	}
	// 完成事件带佣金与补贴快照，供结算记账。
	var payload []byte
	if err := shard.DB.QueryRowContext(ctx, `SELECT payload FROM outbox WHERE JSON_EXTRACT(payload, '$.event_type')='order.completed'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var completed struct {
		Data struct {
			ShopID     string `json:"shop_id"`
			PayCents   int64  `json:"pay_cents"`
			Subsidy    int64  `json:"platform_subsidy_cents"`
			Commission *int64 `json:"commission_cents"`
			Shipping   *int64 `json:"shipping_cents"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &completed); err != nil || completed.Data.ShopID != "10" || completed.Data.PayCents != 9200 || completed.Data.Subsidy != 300 ||
		completed.Data.Commission == nil || completed.Data.Shipping == nil {
		t.Fatalf("order.completed = %s, %v", payload, err)
	}
}
