package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

func (s *Service) receiveReturn(ctx context.Context, e mq.Envelope) error {
	var d struct {
		AsNo     string `json:"as_no"`
		TradeNo  string `json:"trade_no"`
		Sku      int64  `json:"sku_id,string"`
		Shop     int64  `json:"shop_id,string"`
		Quantity int32  `json:"quantity"`
	}
	if err := json.Unmarshal(e.Data, &d); err != nil {
		return fmt.Errorf("%w: 入库事件: %v", mq.ErrPermanent, err)
	}
	if e.SchemaVersion != 1 || len(d.AsNo) == 0 || len(d.AsNo) > 32 || d.TradeNo == "" || d.Sku <= 0 || d.Shop <= 0 || d.Quantity <= 0 {
		return fmt.Errorf("%w: 入库载荷不合法", mq.ErrPermanent)
	}
	// 售后单号是业务幂等键，同一事实重新投递也只入库一次。
	_, err := outbox.Consume(ctx, s.db, "cg_inventory_return", d.AsNo, func(tx *sql.Tx) error {
		var qty, returned int32
		var status int
		var activity int64
		err := tx.QueryRowContext(ctx, `SELECT quantity,returned_quantity,status,act_sku_id FROM stock_reservation WHERE trade_no=? AND sku_id=? FOR UPDATE`, d.TradeNo, d.Sku).Scan(&qty, &returned, &status, &activity)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: 退货找不到预占", mq.ErrPermanent)
		}
		if err != nil {
			return err
		}
		if status == statusReserved {
			return fmt.Errorf("退货等待支付库存确认")
		}
		if status != statusConfirmed || d.Quantity > qty-returned {
			return fmt.Errorf("%w: 超出该交易已售未退数量", mq.ErrPermanent)
		}
		// 秒杀销售记在活动池，退回实物进入普通可售库存，不重新开放抢购名额。
		ds := -d.Quantity
		if activity != 0 {
			ds = 0
		}
		n, err := store.Affected(tx.ExecContext(ctx, `UPDATE sku_stock SET available=available+?,sold=sold+?,version=version+1 WHERE sku_id=? AND shop_id=? AND sold>=?`, d.Quantity, ds, d.Sku, d.Shop, -ds))
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("%w: 店铺库存归属或已售数量不符", mq.ErrPermanent)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE stock_reservation SET returned_quantity=returned_quantity+? WHERE trade_no=? AND sku_id=?`, d.Quantity, d.TradeNo, d.Sku); err != nil {
			return err
		}
		return s.writeLedger(ctx, tx, "aftersale_return", d.AsNo, d.Sku, d.Quantity, 0, ds)
	})
	if err == nil {
		s.invalidateAvail(d.Sku)
	}
	return err
}
