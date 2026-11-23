package main

import (
	"context"
	"regexp"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

var fullPhone = regexp.MustCompile(`^1[0-9]{10}$`)

func (a *app) searchOrders(r *request) (any, error) {
	q := r.URL.Query()
	if a.orderOps == nil || q.Get("order_no") != "" && q.Get("from") == "" && q.Get("to") == "" && q.Get("buyer_phone") == "" {
		if a.orderOps != nil {
			return a.exactOrderResult(r, false)
		}
		return a.exactOrder(r)
	}
	p, err := paging(r)
	if err != nil {
		return nil, err
	}
	if p.number > 5000/p.size {
		return nil, errs.InvalidField("page", "最多检索前 5000 条订单，请缩小查询范围")
	}
	to := time.Now().UTC().Add(time.Millisecond)
	from := to.AddDate(0, 0, -30)
	if raw := q.Get("to"); raw != "" {
		to, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return nil, errs.InvalidField("to", "结束时间格式不正确")
		}
		from = to.AddDate(0, 0, -30)
	}
	if raw := q.Get("from"); raw != "" {
		from, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return nil, errs.InvalidField("from", "起始时间格式不正确")
		}
	}
	if !from.Before(to) || to.Sub(from) > 31*24*time.Hour || from.UnixMilli() <= 0 {
		return nil, errs.InvalidField("from", "订单查询范围须在 31 天以内")
	}
	req := &order.OpsOrdersReq{FromMs: from.UnixMilli(), ToMs: to.UnixMilli(), Page: int32(p.number), PageSize: int32(p.size)}
	if raw := q.Get("shop_id"); raw != "" {
		id, err := parseID(raw, "shop_id")
		if err != nil {
			return nil, err
		}
		req.ShopId = &id
	}
	ctx := rpc.WithOperationsKey(r.Context(), a.orderLookupKey)
	var total int64
	items, shops := []object{}, []object{}
	out := func() object {
		v := p.result(items, total)
		v["shops"] = shops
		return v
	}
	if phone := q.Get("buyer_phone"); phone != "" {
		if !fullPhone.MatchString(phone) {
			return nil, errs.InvalidField("buyer_phone", "请输入完整的 11 位手机号")
		}
		buyer, err := a.buyerLookup.LookupBuyerByPhone(ctx, &user.OpsBuyerPhoneReq{Phone: phone})
		if err != nil {
			return nil, err
		}
		if !buyer.IsSetId() {
			return out(), nil
		}
		req.BuyerId = buyer.Id
	}
	if no := q.Get("order_no"); no != "" {
		if err := businessNo(no, "order_no", 'O'); err != nil {
			return nil, err
		}
		v, err := a.order.GetOpsOrder(ctx, &order.OpsOrderRef{OrderNo: no, BuyerId: req.BuyerId})
		if errs.Is(err, errs.NotFound) {
			return out(), nil
		}
		if err != nil {
			return nil, err
		}
		row := v.Row.Summary
		if req.IsSetShopId() && row.ShopId != req.GetShopId() || row.CreatedAtMs < req.FromMs || row.CreatedAtMs >= req.ToMs {
			return out(), nil
		}
		total = 1
		if p.number == 1 {
			items = append(items, orderRow(v))
		}
		shops = append(shops, object{"id": sid(row.ShopId), "name": row.ShopName})
		return out(), nil
	}
	page, err := a.orderOps.ListOpsOrders(ctx, req)
	if err != nil {
		return nil, err
	}
	total = page.Total
	seen := map[int64]bool{}
	for _, v := range page.Items {
		items = append(items, object{"order_no": v.OrderNo, "trade_no": v.TradeNo, "shop_id": sid(v.ShopId), "shop_name": v.ShopName,
			"status": v.Status, "pay_cents": v.PayCents, "created_at": stampMS(v.CreatedAtMs), "buyer_masked": v.BuyerMasked})
		if !seen[v.ShopId] {
			shops = append(shops, object{"id": sid(v.ShopId), "name": v.ShopName})
			seen[v.ShopId] = true
		}
	}
	return out(), nil
}

func (a *app) dashboard(r *request) (any, error) {
	// 所有有看板权限的请求读取同一份全站实时聚合；共享在途查询，取消各自响应不取消其他调用方。
	pending := a.dashboardReads.DoChan("realtime", func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2500*time.Millisecond)
		defer cancel()
		return a.orderOps.GetOpsOrderDashboard(rpc.WithOperationsKey(ctx, a.orderLookupKey), &order.OpsDashboardReq{ReadAtMs: time.Now().UnixMilli()})
	})
	var data *order.OpsOrderDashboard
	select {
	case <-r.Context().Done():
		return nil, r.Context().Err()
	case shared := <-pending:
		if shared.Err != nil {
			return nil, shared.Err
		}
		data = shared.Val.(*order.OpsOrderDashboard)
	}
	var paymentRate *float64
	if data.CreatedTradesToday > 0 {
		paymentRate = new(float64(data.PaidTradesToday) / float64(data.CreatedTradesToday))
	}
	series := make([]object, 0, len(data.Minutes))
	for _, v := range data.Minutes {
		series = append(series, object{"minute": stampMS(v.MinuteMs), "gmv_cents": v.GmvCents, "orders": v.Orders})
	}
	return object{"gmv_today_cents": data.GmvTodayCents, "orders_today": data.OrdersToday, "pay_success_rate": paymentRate,
		"aftersale_rate": nil, "minute_series": series, "health": []object{}, "mq": nil, "alerts": []object{},
		"degraded": []string{"aftersale_rate", "prometheus", "mq_metrics", "alerts"}}, nil
}
