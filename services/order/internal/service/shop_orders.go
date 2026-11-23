package service

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/sharding"
)

const (
	merchantShipWindow = 48 * time.Hour
	merchantShipRisk   = 12 * time.Hour
)

var shopOrderStatuses = []string{statusPending, statusPaid, statusShipped, statusDone, statusClosed}

type shopOrderCandidate struct {
	row      *order.ShopOrderRow
	buyer    int64
	receiver []byte
}

// 订单库已有加密快照，商家普通读接口只返回脱敏结果。
func (s *Service) shopReceiver(cipher []byte, buyer int64) (*order.CheckoutAddress, error) {
	raw, err := s.Checkout.PII.Open(cipher, receiverAAD(buyer))
	if err != nil {
		return nil, fmt.Errorf("order: 解密收货快照: %w", err)
	}
	var address struct{ Receiver, Phone string }
	if err := json.Unmarshal([]byte(raw), &address); err != nil {
		return nil, fmt.Errorf("order: 收货快照格式无效")
	}
	name := []rune(address.Receiver)
	masked := "***"
	if len(name) > 1 {
		masked = string(name[0]) + "**"
	}
	return &order.CheckoutAddress{Receiver: masked, PhoneMasked: pii.MaskPhone(address.Phone)}, nil
}

// ListShopOrders 在列表投影接通前从各物理库按店铺索引分页读取，详情仍直达订单分片。
func (s *Service) ListShopOrders(ctx context.Context, req *order.ShopOrdersReq) (*order.ShopOrdersPage, error) {
	page, size := int(req.GetPage()), int(req.GetPageSize())
	status, q := req.GetStatus(), strings.TrimSpace(req.GetQuery())
	from, to := req.GetFromMs(), req.GetToMs()
	if req.GetShopId() <= 0 || page < 1 || size < 1 || size > 100 || page > 10000/size ||
		len([]rune(q)) > 100 || from < 0 || to < 0 || (to > 0 && from > to) {
		return nil, errs.Invalid("店铺、时间范围、搜索词或分页参数不合法")
	}
	if status != "" && !slices.Contains(shopOrderStatuses, status) {
		return nil, errs.InvalidField("status", "订单状态不正确")
	}
	if err := s.needCheckout(); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	pastDue := now.Add(-merchantShipWindow)
	cutoff := pastDue.Add(merchantShipRisk)
	result := &order.ShopOrdersPage{Items: []*order.ShopOrderRow{}, Counts: map[string]int64{}, ReadAtMs: now.UnixMilli()}
	var pastDueCount int64
	sortSQL := " ORDER BY created_at DESC, order_no DESC LIMIT ?"
	if req.GetOverdue() {
		sortSQL = " ORDER BY paid_at ASC, order_no ASC LIMIT ?"
	}
	all := map[*sql.DB][]sharding.Shard{}
	for _, shard := range s.router.All() {
		all[shard.DB] = append(all[shard.DB], shard)
	}
	var candidates []shopOrderCandidate
	for db, shards := range all {
		var counts, queries []string
		var countArgs, itemArgs []any
		for _, shard := range shards {
			where, args := shopOrderFilter(shard, req.GetShopId(), q, from, to)
			counts = append(counts, shard.SQL(`SELECT o.status, COUNT(*) n,
COALESCE(SUM(o.status='paid' AND o.paid_at<=?), 0) overdue,
COALESCE(SUM(o.status='paid' AND o.paid_at<=?), 0) past_due FROM {shop_order} o`+where+` GROUP BY o.status`, "shop_order"))
			countArgs = append(countArgs, cutoff, pastDue)
			countArgs = append(countArgs, args...)
			if status != "" {
				where += " AND o.status=?"
				args = append(args, status)
			}
			if req.GetOverdue() {
				where += " AND o.status='paid' AND o.paid_at<=?"
				args = append(args, cutoff)
			}
			queries = append(queries, shard.SQL(`SELECT `+summaryCols+`, o.buyer_id, o.receiver, o.paid_at
FROM {shop_order} o`+where, "shop_order"))
			itemArgs = append(itemArgs, args...)
		}
		rows, err := db.QueryContext(ctx, strings.Join(counts, " UNION ALL "), countArgs...)
		if err != nil {
			return nil, fmt.Errorf("order: 统计店铺订单: %w", err)
		}
		for rows.Next() {
			var state string
			var count, overdue, late int64
			if err := rows.Scan(&state, &count, &overdue, &late); err != nil {
				rows.Close()
				return nil, err
			}
			result.Counts[state] += count
			result.OverdueCount += overdue
			pastDueCount += late
			if status == "" || status == state {
				if req.GetOverdue() {
					result.Total += overdue
				} else {
					result.Total += count
				}
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}

		rows, err = db.QueryContext(ctx, strings.Join(queries, " UNION ALL ")+sortSQL, append(itemArgs, page*size)...)
		if err != nil {
			return nil, fmt.Errorf("order: 查询店铺订单: %w", err)
		}
		for rows.Next() {
			var buyer int64
			var receiver []byte
			var paid sql.NullTime
			sum, _, err := scanSummary(rows.Scan, &buyer, &receiver, &paid)
			if err != nil {
				rows.Close()
				return nil, err
			}
			row := &order.ShopOrderRow{Summary: sum}
			if paid.Valid {
				row.PaidAtMs = paid.Time.UnixMilli()
			}
			candidates = append(candidates, shopOrderCandidate{row, buyer, receiver})
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}

	slices.SortFunc(candidates, func(a, b shopOrderCandidate) int {
		as, bs := a.row.Summary, b.row.Summary
		if req.GetOverdue() {
			if n := cmp.Compare(a.row.PaidAtMs, b.row.PaidAtMs); n != 0 {
				return n
			}
			return cmp.Compare(as.OrderNo, bs.OrderNo)
		}
		if n := cmp.Compare(bs.CreatedAtMs, as.CreatedAtMs); n != 0 {
			return n
		}
		return cmp.Compare(bs.OrderNo, as.OrderNo)
	})
	result.PastDueCount = &pastDueCount
	selected := candidates[min((page-1)*size, len(candidates)):min(page*size, len(candidates))]
	orderNos := map[int][]string{}
	summaries := map[string]*order.OrderSummary{}
	for _, item := range selected {
		receiver, err := s.shopReceiver(item.receiver, item.buyer)
		if err != nil {
			return nil, err
		}
		item.row.BuyerMasked = receiver.Receiver
		sum := item.row.Summary
		index := s.router.ByBuyer(item.buyer).Index
		orderNos[index] = append(orderNos[index], sum.OrderNo)
		summaries[sum.OrderNo] = sum
		result.Items = append(result.Items, item.row)
	}
	for index, nos := range orderNos {
		if err := fillLines(ctx, s.router.ByShard(index), nos, summaries); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func shopOrderFilter(shard sharding.Shard, shop int64, q string, from, to int64) (string, []any) {
	where, args := " WHERE o.shop_id=?", []any{shop}
	if from > 0 {
		where += " AND o.paid_at>=?"
		args = append(args, time.UnixMilli(from).UTC())
	}
	if to > 0 {
		where += " AND o.paid_at<=?"
		args = append(args, time.UnixMilli(to).UTC())
	}
	if q != "" {
		where += shard.SQL(` AND (LOCATE(?, o.order_no)>0 OR EXISTS
(SELECT 1 FROM {order_item} i WHERE i.order_no=o.order_no AND LOCATE(?, i.title)>0))`, "order_item")
		args = append(args, q, q)
	}
	return where, args
}

// GetShopOrder 按单号分片，在主表上校验店铺，不使用买家查询的隐藏标记。
func (s *Service) GetShopOrder(ctx context.Context, req *order.ShopOrderRef) (*order.ShopOrderDetail, error) {
	shard, err := s.shopOrderShard(req.GetShopId(), req.GetOrderNo())
	if err != nil {
		return nil, err
	}
	if err := s.needCheckout(); err != nil {
		return nil, err
	}
	detail := &order.ShopOrderDetail{Price: &order.PriceBreakdown{}, Timeline: []*order.OrderTimeline{}}
	var buyer int64
	var receiver []byte
	var paid sql.NullTime
	var carrier, waybill sql.NullString
	sum, _, err := scanSummary(shard.DB.QueryRowContext(ctx, shard.SQL(`SELECT `+summaryCols+`,
o.buyer_id, o.receiver, o.paid_at, o.item_cents, o.discount_cents, o.platform_subsidy_cents, o.shipping_cents,
o.commission_cents, o.remark, o.close_reason, m.carrier, m.waybill_no FROM {shop_order} o
LEFT JOIN merchant_shipment m ON m.order_no=o.order_no AND m.shop_id=o.shop_id WHERE o.order_no=? AND o.shop_id=?`, "shop_order"),
		req.GetOrderNo(), req.GetShopId()).Scan, &buyer, &receiver, &paid, &detail.Price.ItemsCents,
		&detail.Price.ShopDiscountCents, &detail.PlatformSubsidyCents, &detail.Price.ShippingCents,
		&detail.CommissionCents, &detail.Remark, &detail.CloseReason, &carrier, &waybill)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("order: 查询店铺订单详情: %w", err)
	}
	detail.ReceiverMasked, err = s.shopReceiver(receiver, buyer)
	if err != nil {
		return nil, err
	}
	detail.Row = &order.ShopOrderRow{Summary: sum, BuyerMasked: detail.ReceiverMasked.Receiver}
	if paid.Valid {
		detail.Row.PaidAtMs = paid.Time.UnixMilli()
	}
	if carrier.Valid {
		detail.ShipmentCarrier, detail.ShipmentWaybillNo = &carrier.String, &waybill.String
	}
	detail.Price.PlatformDiscountCents = detail.PlatformSubsidyCents
	detail.Price.PayableCents = sum.PayCents
	if err := fillLines(ctx, shard, []string{sum.OrderNo}, map[string]*order.OrderSummary{sum.OrderNo: sum}); err != nil {
		return nil, err
	}
	rows, err := shard.DB.QueryContext(ctx, shard.SQL(`SELECT to_status, created_at FROM {order_status_log} WHERE order_no=? ORDER BY created_at, id`,
		"order_status_log"), sum.OrderNo)
	if err != nil {
		return nil, fmt.Errorf("order: 查询店铺订单状态记录: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var event order.OrderTimeline
		var at time.Time
		if err := rows.Scan(&event.Status, &at); err != nil {
			return nil, err
		}
		event.AtMs = at.UnixMilli()
		detail.Timeline = append(detail.Timeline, &event)
	}
	return detail, rows.Err()
}

// GetOpsOrder 按已知订单号读取运营视图，移除买家姓名、订单备注与其他收货资料。
func (s *Service) GetOpsOrder(ctx context.Context, req *order.OpsOrderRef) (*order.ShopOrderDetail, error) {
	no := req.GetOrderNo()
	shard, err := s.shardByNo(no)
	if err != nil || !strings.HasPrefix(no, "O") {
		return nil, errs.NotFound
	}
	var shop, buyer int64
	err = shard.DB.QueryRowContext(ctx, shard.SQL(`SELECT shop_id,buyer_id FROM {shop_order} WHERE order_no=?`, "shop_order"), no).Scan(&shop, &buyer)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, err
	}
	if req.IsSetBuyerId() && buyer != req.GetBuyerId() {
		return nil, errs.NotFound
	}
	detail, err := s.GetShopOrder(ctx, &order.ShopOrderRef{ShopId: shop, OrderNo: no})
	if err != nil {
		return nil, err
	}
	detail.Row.BuyerMasked = detail.ReceiverMasked.PhoneMasked
	detail.ReceiverMasked = &order.CheckoutAddress{PhoneMasked: detail.ReceiverMasked.PhoneMasked}
	detail.Remark, detail.CloseReason = "", ""
	return detail, nil
}

func (s *Service) shopOrderShard(shop int64, no string) (sharding.Shard, error) {
	if shop <= 0 || !strings.HasPrefix(no, "O") {
		return sharding.Shard{}, errs.NotFound
	}
	shard, err := s.shardByNo(no)
	if err != nil {
		return sharding.Shard{}, errs.NotFound
	}
	return shard, nil
}
