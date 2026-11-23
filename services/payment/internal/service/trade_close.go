package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// lockTradePayment 序列化创建支付、成功回调与交易关单；即使没有支付单也有可锁的主键行。
func lockTradePayment(ctx context.Context, tx *sql.Tx, tradeNo string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO trade_payment_lock (trade_no) VALUES (?) ON DUPLICATE KEY UPDATE trade_no=trade_no`, tradeNo)
	return err
}

// FenceTradeClose 与支付成功互斥；只有确认没有成功支付并提交关单标记后，order 才能关单。
func (s *Service) FenceTradeClose(ctx context.Context, req *payment.ByNoReq) (*payment.TradeCloseResult_, error) {
	tradeNo := req.GetNo()
	if tradeNo == "" || len(tradeNo) > 32 {
		return nil, errs.Invalid("交易单号不合法")
	}
	if s.channel != nil {
		active, _, err := s.getPayment(ctx, "trade_no=? AND status='paying'", tradeNo)
		if err != nil && !errs.Is(err, errs.NotFound) {
			return nil, err
		}
		if active != nil {
			if err := s.refreshCharge(ctx, active.PaymentNo); err != nil {
				return nil, err
			}
		}
	}
	result := &payment.TradeCloseResult_{}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := lockTradePayment(ctx, tx, tradeNo); err != nil {
			return err
		}
		paid := &payment.PaymentView{TradeNo: tradeNo, Status: "succeeded"}
		var paidAt time.Time
		err := tx.QueryRowContext(ctx, `SELECT payment_no, amount_cents, paid_at FROM payment
WHERE trade_no=? AND status='succeeded' ORDER BY paid_at, payment_no LIMIT 1`, tradeNo).Scan(&paid.PaymentNo, &paid.AmountCents, &paidAt)
		if err == nil {
			ms := paidAt.UnixMilli()
			paid.PaidAtMs = &ms
			result.PaidPayment = paid
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return recordTradeClosed(ctx, tx, tradeNo)
	})
	if err != nil {
		return nil, fmt.Errorf("payment: 确认交易可关单: %w", err)
	}
	return result, nil
}

// recordTradeClosed 在交易锁下持久化关单时间并关闭支付中单。
func recordTradeClosed(ctx context.Context, tx *sql.Tx, tradeNo string) error {
	// 重试保留首次关单时间。
	if _, err := tx.ExecContext(ctx, `INSERT INTO trade_closed (trade_no, closed_at) VALUES (?, UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE trade_no=trade_no`, tradeNo); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE payment SET status='closed', updated_at=UTC_TIMESTAMP(3) WHERE trade_no=? AND status='paying'`, tradeNo)
	return err
}
