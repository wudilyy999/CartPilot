package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	inventory "github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

var errFlashExists = errors.New("inventory: 秒杀活动已划拨")

// AllocateFlash 报名时从普通可售划拨 total 件到活动池（docs/platform/08 §4.5）。按活动编号幂等：
// 先插活动池行占住主键，并发的同号请求在唯一键上排队，等前者提交后按已有记录比对内容。
func (s *Service) AllocateFlash(ctx context.Context, req *inventory.FlashAllocateReq) (*inventory.Empty, error) {
	if req.GetActSkuId() <= 0 || req.GetSkuId() <= 0 || req.GetShopId() <= 0 || req.GetTotal() <= 0 {
		return nil, errs.Invalid("秒杀划拨参数不合法")
	}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO flash_stock (act_sku_id, sku_id, shop_id, total, created_at) VALUES (?, ?, ?, ?, UTC_TIMESTAMP(3))`,
			req.GetActSkuId(), req.GetSkuId(), req.GetShopId(), req.GetTotal())
		if store.IsDuplicate(err) {
			return errFlashExists
		}
		if err != nil {
			return fmt.Errorf("inventory: 登记秒杀库存: %w", err)
		}
		var shop int64
		var available int32
		if err := tx.QueryRowContext(ctx, `SELECT shop_id, available FROM sku_stock WHERE sku_id=? FOR UPDATE`, req.GetSkuId()).Scan(&shop, &available); errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		} else if err != nil {
			return err
		}
		if shop != req.GetShopId() {
			return errs.NotFound
		}
		if available < req.GetTotal() {
			return errs.Business("INVENTORY_INSUFFICIENT", "可售库存不够划拨这么多秒杀名额").With("available", available)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sku_stock SET available=available-?, version=version+1 WHERE sku_id=?`, req.GetTotal(), req.GetSkuId()); err != nil {
			return err
		}
		return s.writeLedger(ctx, tx, "flash_allocate", strconv.FormatInt(req.GetActSkuId(), 10), req.GetSkuId(), -req.GetTotal(), 0, 0)
	})
	if errors.Is(err, errFlashExists) {
		var sku, shop int64
		var total int32
		if err := s.db.QueryRowContext(ctx, `SELECT sku_id, shop_id, total FROM flash_stock WHERE act_sku_id=?`, req.GetActSkuId()).Scan(&sku, &shop, &total); err != nil {
			return nil, err
		}
		if sku != req.GetSkuId() || shop != req.GetShopId() || total != req.GetTotal() {
			return nil, errs.IdempotencyReused
		}
		return &inventory.Empty{}, nil
	}
	if err != nil {
		return nil, err
	}
	s.invalidateAvail(req.GetSkuId())
	return &inventory.Empty{}, nil
}

// CloseFlash 活动结束后把未售出的名额还回普通可售。还有未决的秒杀预占（订单待付款、或支付/关单事件尚未处理）时返回可重试冲突；
// 归还后活动池关闭，不再接受秒杀预占，重复调用返回同一结果。
func (s *Service) CloseFlash(ctx context.Context, req *inventory.FlashCloseReq) (*inventory.FlashCloseResp, error) {
	var sku int64
	resp := &inventory.FlashCloseResp{}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var total, reserved int32
		var closed bool
		if err := tx.QueryRowContext(ctx, `SELECT sku_id, total, reserved, sold, returned, closed FROM flash_stock WHERE act_sku_id=? FOR UPDATE`, req.GetActSkuId()).
			Scan(&sku, &total, &reserved, &resp.Sold, &resp.Returned, &closed); errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		} else if err != nil {
			return err
		}
		if closed {
			return nil
		}
		if reserved > 0 {
			return errs.IdempotencyInFlight.With("reserved", reserved)
		}
		resp.Returned = total - resp.Sold
		if _, err := tx.ExecContext(ctx, `UPDATE flash_stock SET closed=TRUE, returned=? WHERE act_sku_id=?`, resp.Returned, req.GetActSkuId()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sku_stock SET available=available+?, version=version+1 WHERE sku_id=?`, resp.Returned, sku); err != nil {
			return err
		}
		return s.writeLedger(ctx, tx, "flash_return", strconv.FormatInt(req.GetActSkuId(), 10), sku, resp.Returned, 0, 0)
	})
	if err != nil {
		return nil, err
	}
	s.invalidateAvail(sku)
	return resp, nil
}
