package service

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
)

// 创建 Saga 时冻结资金载荷。订单读锁与商家发货串行；本地累计行与 Saga 创建同事务。
func (s *Service) allocateShipping(ctx context.Context, tx *sql.Tx, a *aftersale.Aftersale) error {
	table := fmt.Sprintf("%sshop_order_%02d", s.orderSchemaPrefix, idgen.Gene(a.BuyerId))
	var pay, shipping int64
	var unshipped bool
	if err := tx.QueryRowContext(ctx, `SELECT pay_cents,shipping_cents,(status='paid' AND shipped_at IS NULL) FROM `+table+` WHERE order_no=? AND trade_no=? AND shop_id=? AND buyer_id=? FOR SHARE`, a.OrderNo, a.TradeNo, a.ShopId, a.BuyerId).Scan(&pay, &shipping, &unshipped); err != nil {
		return fmt.Errorf("读取店铺单原运费: %w", err)
	}
	if !unshipped || shipping == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO order_refund_goods(order_no,goods_cents) VALUES (?,?) ON DUPLICATE KEY UPDATE goods_cents=goods_cents+?`, a.OrderNo, a.AmountCents, a.AmountCents); err != nil {
		return err
	}
	var goods int64
	if err := tx.QueryRowContext(ctx, "SELECT goods_cents FROM order_refund_goods WHERE order_no=?", a.OrderNo).Scan(&goods); err != nil {
		return err
	}
	if goods > pay-shipping {
		return fmt.Errorf("店铺单 %s 累计商品退款超过商品实付", a.OrderNo)
	}
	if goods < pay-shipping {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE aftersale SET shipping_refund_cents=?,amount_cents=amount_cents+? WHERE as_no=?`, shipping, shipping, a.AsNo); err != nil {
		return err
	}
	a.ShippingRefundCents = &shipping
	a.AmountCents += shipping
	return nil
}
