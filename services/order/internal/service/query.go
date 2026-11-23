package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	order "github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/sharding"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// reviewWindow 订单完成后可评价的时长（docs/platform/04 B-REV-01）。
const reviewWindow = 15 * 24 * time.Hour

const summaryCols = `o.order_no, o.trade_no, o.shop_id, o.shop_name, o.status, o.aftersale_status, o.pay_cents, o.created_at, o.completed_at`

// scanSummary 读出店铺单摘要（不含订单行），返回创建时间供游标使用。
func scanSummary(scan func(...any) error, extra ...any) (*order.OrderSummary, time.Time, error) {
	var sum order.OrderSummary
	var created time.Time
	var completed sql.NullTime
	err := scan(append([]any{&sum.OrderNo, &sum.TradeNo, &sum.ShopId, &sum.ShopName, &sum.Status, &sum.AftersaleStatus,
		&sum.PayCents, &created, &completed}, extra...)...)
	if err != nil {
		return nil, created, err
	}
	sum.CreatedAtMs = created.UnixMilli()
	sum.CompletedAtMs = msOf(completed)
	sum.Lines = []*order.OrderLine{}
	return &sum, created, nil
}

func msOf(t sql.NullTime) *int64 {
	if !t.Valid {
		return nil
	}
	ms := t.Time.UnixMilli()
	return &ms
}

// listCursor 是 (created_at, trade_no, order_no) 三元组；合并的待付款条目 order_no 为空，翻页时跳过整笔交易。
type listCursor struct {
	created time.Time
	trade   string
	order   string
}

func (c listCursor) String() string {
	return fmt.Sprintf("%d.%s.%s", c.created.UnixMilli(), c.trade, c.order)
}

func parseCursor(raw string) (*listCursor, error) {
	parts := strings.SplitN(raw, ".", 3)
	if len(parts) != 3 || parts[1] == "" {
		return nil, errs.InvalidField("cursor", "游标不正确")
	}
	ms, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return nil, errs.InvalidField("cursor", "游标不正确")
	}
	return &listCursor{created: time.UnixMilli(ms).UTC(), trade: parts[1], order: parts[2]}, nil
}

// statusFilter 把买家端的标签翻译成条件；待评价与售后是派生状态。
func statusFilter(status string) (string, []any, error) {
	switch status {
	case "":
		return "", nil, nil
	case statusPending, statusPaid, statusShipped, statusDone, statusClosed:
		return ` AND o.status=?`, []any{status}, nil
	case "to_review":
		return ` AND o.status=? AND o.completed_at > UTC_TIMESTAMP(3) - INTERVAL ? HOUR
AND EXISTS (SELECT 1 FROM {order_item} i WHERE i.order_no=o.order_no AND i.reviewed_at IS NULL)`, []any{statusDone, int(reviewWindow / time.Hour)}, nil
	case "aftersale":
		return ` AND o.aftersale_status='in_progress'`, nil, nil
	}
	return "", nil, errs.InvalidField("status", "订单状态不正确")
}

// ListOrders B-ORD-01：买家分片内按 (created_at, trade_no, order_no) 倒序翻页；全部走 idx_buyer_time，按状态走 idx_buyer。
// 同一交易单的待付款店铺单合并为一个条目统一付款；其他店铺单各自一个条目。
func (s *Service) ListOrders(ctx context.Context, req *order.ListOrdersReq) (*order.ListOrdersResp, error) {
	limit := int(req.GetLimit())
	if limit <= 0 || limit > 50 {
		return nil, errs.InvalidField("limit", "每页 1–50 条")
	}
	cond, condArgs, err := statusFilter(req.GetStatus())
	if err != nil {
		return nil, err
	}
	var cur *listCursor
	if req.Cursor != nil {
		if cur, err = parseCursor(req.GetCursor()); err != nil {
			return nil, err
		}
	}
	buyer := req.GetBuyerId()
	shard := s.router.ByBuyer(buyer)
	query := shard.SQL(`SELECT `+summaryCols+` FROM {shop_order} o WHERE o.buyer_id=? AND o.deleted_at IS NULL`+cond, "shop_order", "order_item")

	resp := &order.ListOrdersResp{Items: []*order.OrderEntry{}}
	merged := map[string]*order.OrderEntry{}
	var orderNos []string
	byNo := map[string]*order.OrderSummary{}
	// 合并条目可能占多行，按批读取直到凑满 limit 个条目，再多看一个条目判断是否还有下一页。
	for done := false; !done; {
		args := append([]any{buyer}, condArgs...)
		q := query
		if cur != nil {
			// 展开成前缀范围 + 同时刻比较，created_at 上可走范围扫描。
			q += ` AND o.created_at <= ? AND (o.created_at < ? OR o.trade_no < ? OR (o.trade_no = ? AND o.order_no < ?))`
			args = append(args, cur.created, cur.created, cur.trade, cur.trade, cur.order)
		}
		q += ` ORDER BY o.created_at DESC, o.trade_no DESC, o.order_no DESC LIMIT ?`
		args = append(args, limit+1)
		rows, err := shard.DB.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, fmt.Errorf("order: 查询订单列表: %w", err)
		}
		n := 0
		for rows.Next() {
			n++
			sum, created, err := scanSummary(rows.Scan)
			if err != nil {
				rows.Close()
				return nil, err
			}
			if sum.Status == statusPending && merged[sum.TradeNo] != nil {
				continue // 同批里同一交易的其他待付款店铺单，随合并条目一起加载
			}
			if len(resp.Items) == limit {
				resp.HasMore, done = true, true
				break
			}
			entry := &order.OrderEntry{Key: sum.OrderNo, TradeNo: sum.TradeNo, PayCents: sum.PayCents, Orders: []*order.OrderSummary{sum}}
			next := listCursor{created: created, trade: sum.TradeNo, order: sum.OrderNo}
			if sum.Status == statusPending {
				entry.Key, entry.Merged, entry.Orders = sum.TradeNo, true, nil
				merged[sum.TradeNo] = entry
				next.order = ""
			} else {
				orderNos = append(orderNos, sum.OrderNo)
				byNo[sum.OrderNo] = sum
			}
			resp.Items = append(resp.Items, entry)
			cur = &next
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, fmt.Errorf("order: 读取订单列表: %w", err)
		}
		if n <= limit {
			done = true
		}
	}
	if resp.HasMore {
		next := cur.String()
		resp.NextCursor = &next
	}
	if len(merged) > 0 {
		if err := s.fillMerged(ctx, shard, buyer, merged, &orderNos, byNo); err != nil {
			return nil, err
		}
	}
	if err := fillLines(ctx, shard, orderNos, byNo); err != nil {
		return nil, err
	}
	return resp, nil
}

// fillMerged 加载合并条目：交易单应付金额、付款截止时间与其下全部待付款店铺单。
func (s *Service) fillMerged(ctx context.Context, shard sharding.Shard, buyer int64, merged map[string]*order.OrderEntry, orderNos *[]string, byNo map[string]*order.OrderSummary) error {
	trades := make([]any, 0, len(merged))
	for no := range merged {
		trades = append(trades, no)
	}
	in := placeholders(len(trades))
	rows, err := shard.DB.QueryContext(ctx, shard.SQL(`SELECT trade_no, pay_cents, pay_deadline FROM {trade} WHERE trade_no IN (`+in+`)`, "trade"), trades...)
	if err != nil {
		return fmt.Errorf("order: 查询交易单: %w", err)
	}
	deadlines := map[string]int64{}
	for rows.Next() {
		var no string
		var pay int64
		var deadline time.Time
		if err := rows.Scan(&no, &pay, &deadline); err != nil {
			rows.Close()
			return err
		}
		merged[no].PayCents = pay
		ms := deadline.UnixMilli()
		merged[no].PayDeadlineMs, deadlines[no] = &ms, ms
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	args := append([]any{buyer, statusPending}, trades...)
	rows, err = shard.DB.QueryContext(ctx, shard.SQL(`SELECT `+summaryCols+` FROM {shop_order} o
WHERE o.buyer_id=? AND o.status=? AND o.trade_no IN (`+in+`) ORDER BY o.order_no`, "shop_order"), args...)
	if err != nil {
		return fmt.Errorf("order: 查询待付款店铺单: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		sum, _, err := scanSummary(rows.Scan)
		if err != nil {
			return err
		}
		ms := deadlines[sum.TradeNo]
		sum.PayDeadlineMs = &ms
		merged[sum.TradeNo].Orders = append(merged[sum.TradeNo].Orders, sum)
		*orderNos = append(*orderNos, sum.OrderNo)
		byNo[sum.OrderNo] = sum
	}
	return rows.Err()
}

// fillLines 一次 IN 查询加载全部订单行。
func fillLines(ctx context.Context, shard sharding.Shard, orderNos []string, byNo map[string]*order.OrderSummary) error {
	if len(orderNos) == 0 {
		return nil
	}
	args := make([]any, len(orderNos))
	for i, no := range orderNos {
		args[i] = no
	}
	rows, err := shard.DB.QueryContext(ctx, shard.SQL(`SELECT id, order_no, sku_id, spu_id, title, image, spec, price_cents, quantity, pay_cents, refunded_cents, reviewed_at IS NOT NULL
FROM {order_item} WHERE order_no IN (`+placeholders(len(args))+`) ORDER BY id`, "order_item"), args...)
	if err != nil {
		return fmt.Errorf("order: 查询订单行: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var l order.OrderLine
		var no string
		if err := rows.Scan(&l.Id, &no, &l.SkuId, &l.SpuId, &l.Title, &l.Image, &l.SpecLabel, &l.PriceCents, &l.Quantity, &l.PayCents, &l.RefundedCents, &l.Reviewed); err != nil {
			return err
		}
		byNo[no].Lines = append(byNo[no].Lines, &l)
	}
	return rows.Err()
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// GetOrder B-ORD-02：订单详情，收货地址解密后手机号脱敏；价格、优惠明细与状态时间线均为下单与流转时的快照。
func (s *Service) GetOrder(ctx context.Context, req *order.OrderRef) (*order.OrderDetail, error) {
	if err := s.needCheckout(); err != nil {
		return nil, err
	}
	buyer := req.GetBuyerId()
	shard := s.router.ByBuyer(buyer)
	detail := &order.OrderDetail{Price: &order.PriceBreakdown{}, Discounts: []*order.OrderDiscount{}, Timeline: []*order.OrderTimeline{}}
	var receiver []byte
	var remark, closeReason string
	var paid, shipped, autoConfirm, closed sql.NullTime
	var deadline time.Time
	sum, _, err := scanSummary(shard.DB.QueryRowContext(ctx, shard.SQL(`SELECT `+summaryCols+`,
o.item_cents, o.discount_cents, o.platform_subsidy_cents, o.shipping_cents, o.receiver, o.remark, o.paid_at, o.shipped_at, o.auto_confirm_at, o.closed_at, o.close_reason,
t.pay_cents, t.pay_deadline, (SELECT COUNT(*) FROM {shop_order} x WHERE x.trade_no=o.trade_no)
FROM {shop_order} o JOIN {trade} t ON t.trade_no=o.trade_no WHERE o.order_no=? AND o.buyer_id=? AND o.deleted_at IS NULL`, "shop_order", "trade"),
		req.GetOrderNo(), buyer).Scan,
		&detail.Price.ItemsCents, &detail.Price.ShopDiscountCents, &detail.Price.PlatformDiscountCents, &detail.Price.ShippingCents,
		&receiver, &remark, &paid, &shipped, &autoConfirm, &closed, &closeReason, &detail.TradePayCents, &deadline, &detail.TradeOrderCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("order: 查询订单: %w", err)
	}
	detail.Summary = sum
	detail.Price.PayableCents = sum.PayCents
	if sum.Status == statusPending {
		ms := deadline.UnixMilli()
		sum.PayDeadlineMs = &ms
	}
	if remark != "" {
		detail.Remark = &remark
	}
	if closeReason != "" {
		detail.CloseReason = &closeReason
	}
	detail.PaidAtMs, detail.ShippedAtMs, detail.AutoConfirmAtMs, detail.ClosedAtMs = msOf(paid), msOf(shipped), msOf(autoConfirm), msOf(closed)

	plain, err := s.Checkout.PII.Open(receiver, receiverAAD(buyer))
	if err != nil {
		return nil, fmt.Errorf("order: 解密收货地址 %s: %w", req.GetOrderNo(), err)
	}
	var addr struct{ Receiver, Phone, Region, Detail string }
	if err := json.Unmarshal([]byte(plain), &addr); err != nil {
		return nil, fmt.Errorf("order: 解析收货地址 %s: %w", req.GetOrderNo(), err)
	}
	detail.Address = &order.CheckoutAddress{Receiver: addr.Receiver, PhoneMasked: pii.MaskPhone(addr.Phone), Region: addr.Region, Detail: addr.Detail}

	if err := fillLines(ctx, shard, []string{sum.OrderNo}, map[string]*order.OrderSummary{sum.OrderNo: sum}); err != nil {
		return nil, err
	}
	rows, err := shard.DB.QueryContext(ctx, shard.SQL(`SELECT kind, amount_cents FROM {order_discount} WHERE order_no=? ORDER BY id`, "order_discount"), sum.OrderNo)
	if err != nil {
		return nil, fmt.Errorf("order: 查询优惠明细: %w", err)
	}
	for rows.Next() {
		var d order.OrderDiscount
		if err := rows.Scan(&d.Kind, &d.AmountCents); err != nil {
			rows.Close()
			return nil, err
		}
		detail.Discounts = append(detail.Discounts, &d)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	rows, err = shard.DB.QueryContext(ctx, shard.SQL(`SELECT to_status, created_at FROM {order_status_log} WHERE order_no=? ORDER BY created_at, id`, "order_status_log"), sum.OrderNo)
	if err != nil {
		return nil, fmt.Errorf("order: 查询状态记录: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var step order.OrderTimeline
		var at time.Time
		if err := rows.Scan(&step.Status, &at); err != nil {
			return nil, err
		}
		step.AtMs = at.UnixMilli()
		detail.Timeline = append(detail.Timeline, &step)
	}
	return detail, rows.Err()
}

// GetTrade B-PAY-01 收银台：交易单应付金额、截止时间与店铺单。
func (s *Service) GetTrade(ctx context.Context, req *order.GetTradeReq) (*order.TradeView, error) {
	shard, err := s.shardByNo(req.GetTradeNo())
	if err != nil {
		return nil, errs.NotFound
	}
	view := &order.TradeView{TradeNo: req.GetTradeNo()}
	var deadline time.Time
	err = shard.DB.QueryRowContext(ctx, shard.SQL(`SELECT status, pay_cents, pay_deadline FROM {trade} WHERE trade_no=? AND buyer_id=?`, "trade"),
		req.GetTradeNo(), req.GetBuyerId()).Scan(&view.Status, &view.PayCents, &deadline)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("order: 查询交易单: %w", err)
	}
	view.PayDeadlineMs = deadline.UnixMilli()
	if view.Orders, err = tradeOrders(ctx, shard.DB, shard, req.GetTradeNo()); err != nil {
		return nil, err
	}
	return view, nil
}

// RemindShip B-ORD-04：待发货订单每单每 24 小时可提醒一次；条件更新保证并发下只提醒一次，同事务产出 order.remind_ship 通知商家。
func (s *Service) RemindShip(ctx context.Context, req *order.OrderRef) (*order.EmptyResult_, error) {
	shard := s.router.ByBuyer(req.GetBuyerId())
	err := store.Tx(ctx, shard.DB, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, shard.SQL(`UPDATE {shop_order} SET reminded_at=UTC_TIMESTAMP(3)
WHERE order_no=? AND buyer_id=? AND status=? AND deleted_at IS NULL AND (reminded_at IS NULL OR reminded_at <= UTC_TIMESTAMP(3) - INTERVAL 1 DAY)`, "shop_order"),
			req.GetOrderNo(), req.GetBuyerId(), statusPaid)
		if err != nil {
			return fmt.Errorf("order: 记录催发货: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		var status, tradeNo string
		var shopID int64
		var reminded sql.NullTime
		err = tx.QueryRowContext(ctx, shard.SQL(`SELECT status, trade_no, shop_id, reminded_at FROM {shop_order} WHERE order_no=? AND buyer_id=? AND deleted_at IS NULL`, "shop_order"),
			req.GetOrderNo(), req.GetBuyerId()).Scan(&status, &tradeNo, &shopID, &reminded)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		if n == 0 {
			if status != statusPaid {
				return errs.Conflict(status)
			}
			return errs.Business("REMIND_TOO_FREQUENT", "今天已经提醒过商家了，明天可以再提醒").With("next_at_ms", reminded.Time.Add(24*time.Hour).UnixMilli())
		}
		_, err = s.events.Add(ctx, tx, outbox.Event{
			Topic: "vc_order", Tag: "remind_ship", Type: "order.remind_ship", ShardingKey: tradeNo,
			Data: map[string]any{"order_no": req.GetOrderNo(), "trade_no": tradeNo, "buyer_id": fmt.Sprint(req.GetBuyerId()), "shop_id": fmt.Sprint(shopID)},
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &order.EmptyResult_{Ok: true}, nil
}

// Rebuy B-ORD-06：返回订单里的商品与数量（同规格合并），由网关逐个加入购物车并核对是否仍可售。
func (s *Service) Rebuy(ctx context.Context, req *order.OrderRef) (*order.RebuyResp, error) {
	shard := s.router.ByBuyer(req.GetBuyerId())
	rows, err := shard.DB.QueryContext(ctx, shard.SQL(`SELECT i.sku_id, i.quantity, i.title FROM {shop_order} o JOIN {order_item} i ON i.order_no=o.order_no
WHERE o.order_no=? AND o.buyer_id=? AND o.deleted_at IS NULL ORDER BY i.id`, "shop_order", "order_item"), req.GetOrderNo(), req.GetBuyerId())
	if err != nil {
		return nil, fmt.Errorf("order: 查询订单行: %w", err)
	}
	defer rows.Close()
	resp := &order.RebuyResp{}
	bySku := map[int64]*order.RebuyItem{}
	for rows.Next() {
		var it order.RebuyItem
		if err := rows.Scan(&it.SkuId, &it.Quantity, &it.Title); err != nil {
			return nil, err
		}
		if prev := bySku[it.SkuId]; prev != nil {
			prev.Quantity += it.Quantity
			continue
		}
		bySku[it.SkuId] = &it
		resp.Items = append(resp.Items, &it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(resp.Items) == 0 {
		return nil, errs.NotFound
	}
	return resp, nil
}

// DeleteOrder B-ORD-07：已完成或已关闭的订单软删除，买家不可见；重复删除幂等。
func (s *Service) DeleteOrder(ctx context.Context, req *order.OrderRef) (*order.EmptyResult_, error) {
	shard := s.router.ByBuyer(req.GetBuyerId())
	res, err := shard.DB.ExecContext(ctx, shard.SQL(`UPDATE {shop_order} SET deleted_at=UTC_TIMESTAMP(3)
WHERE order_no=? AND buyer_id=? AND status IN (?, ?) AND deleted_at IS NULL`, "shop_order"), req.GetOrderNo(), req.GetBuyerId(), statusDone, statusClosed)
	if err != nil {
		return nil, fmt.Errorf("order: 删除订单: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 1 {
		return &order.EmptyResult_{Ok: true}, nil
	}
	var status string
	var deleted sql.NullTime
	err = shard.DB.QueryRowContext(ctx, shard.SQL(`SELECT status, deleted_at FROM {shop_order} WHERE order_no=? AND buyer_id=?`, "shop_order"),
		req.GetOrderNo(), req.GetBuyerId()).Scan(&status, &deleted)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, errs.NotFound
	case err != nil:
		return nil, fmt.Errorf("order: 查询订单: %w", err)
	case deleted.Valid:
		return &order.EmptyResult_{Ok: true}, nil
	}
	return nil, errs.Conflict(status)
}
