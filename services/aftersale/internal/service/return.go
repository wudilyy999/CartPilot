package service

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/logistics/mockcarrier"
)

func (s *Service) confirmReturn(ctx context.Context, no, owner string, id int64, actor, action string, restock bool) (*aftersale.Aftersale, error) {
	c := change{from: []string{stReturned}, to: stRefunding, actor: actor, action: action, set: ", return_restock=?", args: []any{restock}}
	if restock {
		c.tag = "return_received"
	}
	a, err := s.startRefund(ctx, no, owner, id, c)
	if err != nil && !errs.Is(err, errs.Conflict("")) {
		return nil, err
	}
	// 已退款的重复确认也返回原结果，同时拒绝用新选择覆盖已提交的入库决定。
	var prior sql.NullBool
	if readErr := s.db.QueryRowContext(ctx, "SELECT return_restock FROM aftersale WHERE as_no=?", no).Scan(&prior); readErr != nil {
		return nil, readErr
	}
	if !prior.Valid {
		if err != nil {
			return nil, err
		}
		return nil, errs.Conflict("未确认实物")
	}
	if prior.Bool != restock {
		return nil, errs.IdempotencyReused
	}
	if a != nil {
		return a, nil
	}
	return s.detail(ctx, no, owner, id)
}

// 买家填单和签收回执都先锁售后单。两种到达顺序共享同一绑定。
func bindReturn(ctx context.Context, tx *sql.Tx, asNo, carrier, waybill string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO return_delivery(as_no,carrier,waybill_no) VALUES (?,?,?)`, asNo, carrier, waybill)
	if !store.IsDuplicate(err) {
		return err
	}
	var c, w string
	err = tx.QueryRowContext(ctx, `SELECT carrier,waybill_no FROM return_delivery WHERE as_no=?`, asNo).Scan(&c, &w)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (c != carrier || w != waybill) {
		return errs.IdempotencyReused
	}
	return err
}

func (s *Service) RecordReturnDelivery(ctx context.Context, r *aftersale.ReturnDeliveryReq) (*aftersale.Empty, error) {
	now := time.Now()
	if len(s.CarrierKey) == 0 {
		return nil, errs.Degraded("carrier_callback")
	}
	if r.GetTimestampMs() < now.Add(-5*time.Minute).UnixMilli() || r.GetTimestampMs() > now.Add(5*time.Minute).UnixMilli() {
		return nil, errs.PermissionDenied
	}
	msg, err := mockcarrier.ReturnMessage(r)
	if err != nil {
		return nil, err
	}
	sig, err := hex.DecodeString(r.Signature)
	if err != nil || !ed25519.Verify(s.CarrierKey, msg, sig) {
		return nil, errs.PermissionDenied
	}
	if r.AsNo == "" || len(r.AsNo) > 32 || r.Carrier == "" || utf8.RuneCountInString(r.Carrier) > 32 || !waybillPattern.MatchString(r.WaybillNo) || r.DeliveredAtMs <= 0 || r.DeliveredAtMs > now.Add(5*time.Minute).UnixMilli() {
		return nil, errs.Invalid("退货签收参数不合法")
	}
	err = store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		a, err := load(ctx, tx, r.AsNo, "", 0, true)
		if err != nil {
			return err
		}
		if a.Type != typeReturn || (a.Status != stReturning && a.ReturnWaybillNo == nil) {
			return errs.Conflict(a.Status)
		}
		if a.ReturnWaybillNo != nil && (a.GetReturnCarrier() != r.Carrier || a.GetReturnWaybillNo() != r.WaybillNo) {
			return errs.IdempotencyReused
		}
		if r.DeliveredAtMs < a.CreatedAtMs {
			return errs.Invalid("签收时间早于售后申请")
		}
		if err := bindReturn(ctx, tx, a.AsNo, r.Carrier, r.WaybillNo); err != nil {
			return err
		}
		at := time.UnixMilli(r.DeliveredAtMs).UTC()
		n, err := store.Affected(tx.ExecContext(ctx, `UPDATE return_delivery SET delivered_at=? WHERE as_no=? AND (delivered_at IS NULL OR delivered_at>?)`, at, a.AsNo, at))
		if err != nil || n == 0 {
			return err
		}
		if a.Status == stReturning {
			return s.moveTx(ctx, tx, a.AsNo, "", 0, change{from: []string{stReturning}, to: stReturned, actor: "carrier", action: "退货物流签收", note: at.Format(time.RFC3339Nano), set: ", return_carrier=?, return_waybill_no=?, deadline_at=?", args: []any{r.Carrier, r.WaybillNo, at.Add(returnWindow)}})
		}
		if a.Status == stReturned {
			if _, err := tx.ExecContext(ctx, `UPDATE aftersale SET deadline_at=? WHERE as_no=?`, at.Add(returnWindow), a.AsNo); err != nil {
				return err
			}
		}
		return s.appendLog(ctx, tx, a.AsNo, a.Status, a.Status, "carrier", "退货物流签收", at.Format(time.RFC3339Nano))
	})
	if err != nil {
		return nil, err
	}
	return &aftersale.Empty{}, nil
}
