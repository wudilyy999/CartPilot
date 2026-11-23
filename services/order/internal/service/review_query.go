package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// GetOrderByItem 用订单行主键读取评价所需的订单摘要。
func (s *Service) GetOrderByItem(ctx context.Context, req *order.OrderItemRef) (*order.OrderSummary, error) {
	if req.BuyerId <= 0 {
		return nil, errs.InvalidField("buyer_id", "买家编号不正确")
	}
	if req.OrderItemId <= 0 {
		return nil, errs.InvalidField("order_item_id", "订单行编号不正确")
	}
	shard := s.ReadRouter.ByBuyer(req.BuyerId)
	var line order.OrderLine
	row := shard.DB.QueryRowContext(ctx, shard.SQL(`SELECT `+summaryCols+`,
i.id, i.sku_id, i.spu_id, i.title, i.image, i.spec, i.price_cents, i.quantity, i.pay_cents, i.refunded_cents, i.reviewed_at IS NOT NULL
FROM {order_item} i JOIN {shop_order} o ON o.order_no=i.order_no AND o.buyer_id=i.buyer_id
WHERE i.id=? AND i.buyer_id=? AND o.deleted_at IS NULL`, "order_item", "shop_order"), req.OrderItemId, req.BuyerId)
	sum, _, err := scanSummary(row.Scan, &line.Id, &line.SkuId, &line.SpuId, &line.Title, &line.Image, &line.SpecLabel,
		&line.PriceCents, &line.Quantity, &line.PayCents, &line.RefundedCents, &line.Reviewed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("order: 按行查询买家订单: %w", err)
	}
	sum.Lines = []*order.OrderLine{&line}
	return sum, nil
}
