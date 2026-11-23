package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
)

// RetryMockReversals 与交易日解耦。先登记重试时间，进程退出或响应丢失后仍能重跑同一笔。
func (s *Service) RetryMockReversals(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT payment_no, amount_cents, paid_at_ms FROM mock_reversal
WHERE reversed_at IS NULL AND next_attempt_at<=UTC_TIMESTAMP(3) ORDER BY next_attempt_at, payment_no LIMIT 100`)
	if err != nil {
		return err
	}
	var pending []mockchannel.Fact
	for rows.Next() {
		var fact mockchannel.Fact
		if err := rows.Scan(&fact.PaymentNo, &fact.AmountCents, &fact.PaidAtMS); err != nil {
			return errors.Join(err, rows.Close())
		}
		fact.Transaction = "mock-" + fact.PaymentNo
		pending = append(pending, fact)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var failures []error
	for _, fact := range pending {
		n, err := store.Affected(s.db.ExecContext(ctx, `UPDATE mock_reversal SET next_attempt_at=UTC_TIMESTAMP(3)+INTERVAL 1 MINUTE
WHERE payment_no=? AND reversed_at IS NULL AND next_attempt_at<=UTC_TIMESTAMP(3)`, fact.PaymentNo))
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
		if n == 0 {
			continue
		}
		if err := s.channel.reverse(ctx, fact); err != nil {
			failures = append(failures, fmt.Errorf("支付单 %s 冲正: %w", fact.PaymentNo, err))
			continue
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE mock_reversal SET reversed_at=COALESCE(reversed_at, UTC_TIMESTAMP(3)) WHERE payment_no=?`, fact.PaymentNo); err != nil {
			return errors.Join(append(failures, err)...)
		}
	}
	return errors.Join(failures...)
}
