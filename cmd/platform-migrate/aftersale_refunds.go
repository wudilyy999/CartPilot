package main

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
)

// 在写入迁移版本标记前修复。按售后记录的买家分片同时核对店铺单和订单行，任何一笔无法核对即整批回滚。
func reconcileAftersaleRefunds(ctx context.Context, conn *sql.Conn, orderSchema string) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT as_no,order_no,order_item_id,buyer_id,shop_id,amount_cents FROM aftersale WHERE trade_no='' AND status='refunded' ORDER BY as_no FOR UPDATE`)
	if err != nil {
		return err
	}
	type legacy struct {
		no, order                 string
		item, buyer, shop, amount int64
	}
	var pending []legacy
	for rows.Next() {
		var v legacy
		if err := rows.Scan(&v.no, &v.order, &v.item, &v.buyer, &v.shop, &v.amount); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, v)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, v := range pending {
		shard := idgen.Gene(v.buyer)
		query := fmt.Sprintf(`SELECT o.trade_no FROM %s.shop_order_%02d o JOIN %s.order_item_%02d i ON i.order_no=o.order_no AND i.buyer_id=o.buyer_id
 WHERE o.order_no=? AND o.buyer_id=? AND o.shop_id=? AND i.id=? AND o.trade_no<>'' FOR SHARE`, orderSchema, shard, orderSchema, shard)
		var trade string
		if err := tx.QueryRowContext(ctx, query, v.order, v.buyer, v.shop, v.item).Scan(&trade); err != nil {
			return fmt.Errorf("历史已退款售后 %s 无法核对真实订单行，迁移已阻断: %w", v.no, err)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE aftersale SET trade_no=? WHERE as_no=?", trade, v.no); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO trade_refund_total(trade_no,refunded_cents) VALUES (?,?) ON DUPLICATE KEY UPDATE refunded_cents=refunded_cents+?`, trade, v.amount, v.amount); err != nil {
			return err
		}
	}
	return tx.Commit()
}
