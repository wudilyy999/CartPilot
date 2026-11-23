package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	aftersale "github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

// ListByBuyer B-AS-07：本人的售后单按申请时间倒序，游标为 (created_at 毫秒, as_no)，每页 10 条。
func (s *Service) ListByBuyer(ctx context.Context, req *aftersale.ListByBuyerReq) (*aftersale.BuyerPage, error) {
	query, args := `SELECT `+aftersaleCols+` FROM aftersale WHERE buyer_id=?`, []any{req.GetBuyerId()}
	switch req.GetStatus() {
	case "all":
	case "active":
		query += ` AND status NOT IN (` + placeholders(len(terminal)) + `)`
		args = append(args, terminal...)
	case "finished":
		query += ` AND status IN (` + placeholders(len(terminal)) + `)`
		args = append(args, terminal...)
	default:
		return nil, errs.InvalidField("status", "售后状态只能是 all、active 或 finished")
	}
	if req.Cursor != nil {
		ms, asNo, ok := strings.Cut(req.GetCursor(), ".")
		at, err := strconv.ParseInt(ms, 10, 64)
		if !ok || err != nil || asNo == "" {
			return nil, errs.InvalidField("cursor", "游标不正确")
		}
		created := time.UnixMilli(at).UTC()
		query += ` AND (created_at < ? OR (created_at = ? AND as_no < ?))`
		args = append(args, created, created, asNo)
	}
	items, err := s.list(ctx, query+` ORDER BY created_at DESC, as_no DESC LIMIT ?`, append(args, buyerPageSize+1)...)
	if err != nil {
		return nil, err
	}
	page := &aftersale.BuyerPage{Items: items}
	if len(items) > buyerPageSize {
		page.Items, page.HasMore = items[:buyerPageSize], true
		last := page.Items[buyerPageSize-1]
		next := fmt.Sprintf("%d.%s", last.GetCreatedAtMs(), last.GetAsNo())
		page.NextCursor = &next
	}
	return page, nil
}

// ListByShop M-AS-01：本店售后单按状态过滤、页码分页；进行中的按处理截止时间升序排在前面，已结束的按申请时间倒序。
func (s *Service) ListByShop(ctx context.Context, req *aftersale.ListByShopReq) (*aftersale.ShopPage, error) {
	if req.GetPage() < 1 || req.GetPageSize() < 1 || req.GetPageSize() > 50 {
		return nil, errs.InvalidField("page", "页码从 1 开始，每页 1–50 条")
	}
	where, args := ` WHERE shop_id=?`, []any{req.GetShopId()}
	if statuses := req.GetStatuses(); len(statuses) > 0 {
		where += ` AND status IN (` + placeholders(len(statuses)) + `)`
		for _, status := range statuses {
			args = append(args, status)
		}
	}
	if req.IsSetDeadlineBeforeMs() {
		where += " AND deadline_at <= ?"
		args = append(args, time.UnixMilli(req.GetDeadlineBeforeMs()).UTC())
	}
	page := &aftersale.ShopPage{Counts: map[string]int64{}}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM aftersale`+where, args...).Scan(&page.Total); err != nil {
		return nil, fmt.Errorf("aftersale: 统计店铺售后: %w", err)
	}
	ended := `status IN (` + placeholders(len(terminal)) + `)`
	order := ` ORDER BY ` + ended + `, CASE WHEN ` + ended + ` THEN NULL ELSE deadline_at END, created_at DESC, as_no DESC LIMIT ? OFFSET ?`
	var err error
	page.Items, err = s.list(ctx, `SELECT `+aftersaleCols+` FROM aftersale`+where+order,
		append(append(append(args, terminal...), terminal...), req.GetPageSize(), (req.GetPage()-1)*req.GetPageSize())...)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM aftersale WHERE shop_id=? GROUP BY status`, req.GetShopId())
	if err != nil {
		return nil, fmt.Errorf("aftersale: 按状态统计店铺售后: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var n int64
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		page.Counts[status] = n
	}
	return page, rows.Err()
}

// LatestByItems 本人每个订单行最近的一张售后单（active_slot 最大），供订单行展示售后入口与资格判断。
func (s *Service) LatestByItems(ctx context.Context, req *aftersale.LatestByItemsReq) (*aftersale.AftersaleList, error) {
	ids := req.GetOrderItemIds()
	if len(ids) == 0 || len(ids) > 100 {
		return nil, errs.InvalidField("order_item_ids", "订单行数量为 1–100")
	}
	args := []any{req.GetBuyerId()}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.ReviewReadDB.QueryContext(ctx, `SELECT `+aftersaleCols+`,(SELECT COALESCE(SUM(b.quantity),0) FROM aftersale b WHERE b.order_item_id=a.order_item_id AND b.return_restock IS NOT NULL)
 FROM aftersale a WHERE buyer_id=? AND order_item_id IN (`+placeholders(len(ids))+`)
 AND active_slot=(SELECT MAX(active_slot) FROM aftersale b WHERE b.order_item_id=a.order_item_id)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := &aftersale.AftersaleList{Items: []*aftersale.Aftersale{}}
	for rows.Next() {
		var received int32
		a, err := scanAftersale(func(dst ...any) error { return rows.Scan(append(dst, &received)...) })
		if err != nil {
			return nil, err
		}
		a.ReceivedQuantity = &received
		result.Items = append(result.Items, a)
	}
	return result, rows.Err()
}
