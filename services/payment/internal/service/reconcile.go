package service

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
)

// PollMockCharges 先登记下次查询时间。某笔通道失败时仍能继续扫描其他支付单。
func (s *Service) PollMockCharges(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT payment_no FROM payment
WHERE status='paying' AND next_query_at<=UTC_TIMESTAMP(3) AND created_at<=UTC_TIMESTAMP(3)-INTERVAL 1 MINUTE
ORDER BY next_query_at, payment_no LIMIT 100`)
	if err != nil {
		return err
	}
	var pending []string
	for rows.Next() {
		var no string
		if err := rows.Scan(&no); err != nil {
			return errors.Join(err, rows.Close())
		}
		pending = append(pending, no)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var failures []error
	for _, no := range pending {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE payment SET next_query_at=DATE_ADD(UTC_TIMESTAMP(3),
INTERVAL LEAST(TIMESTAMPDIFF(SECOND, created_at, UTC_TIMESTAMP(3)), 300) SECOND)
WHERE payment_no=? AND status='paying'`, no); err != nil {
			return errors.Join(append(failures, err)...)
		}
		if err := s.refreshCharge(ctx, no); err != nil {
			failures = append(failures, fmt.Errorf("支付单 %s: %w", no, err))
		}
	}
	return errors.Join(failures...)
}

func readBill(body []byte, start time.Time) (map[string]mockchannel.Fact, []string, error) {
	reader := csv.NewReader(bytes.NewReader(body))
	reader.FieldsPerRecord = 5
	header, err := reader.Read()
	if err != nil || strings.Join(header, ",") != mockchannel.BillHeader {
		return nil, nil, fmt.Errorf("payment: 模拟通道账单表头不合法")
	}
	end := start.AddDate(0, 0, 1).UnixMilli()
	first := start.UnixMilli()
	facts := make(map[string]mockchannel.Fact)
	var numbers []string
	for line := 2; ; line++ {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return facts, numbers, nil
		}
		if err != nil {
			return nil, nil, fmt.Errorf("payment: 模拟通道账单第 %d 行: %w", line, err)
		}
		amount, amountErr := strconv.ParseInt(row[2], 10, 64)
		paidAt, timeErr := strconv.ParseInt(row[3], 10, 64)
		reversed, reverseErr := strconv.ParseBool(row[4])
		fact := mockchannel.Fact{PaymentNo: row[0], Transaction: row[1], AmountCents: amount, PaidAtMS: paidAt, Reversed: reversed}
		_, exists := facts[fact.PaymentNo]
		if amountErr != nil || timeErr != nil || reverseErr != nil || !fact.Valid() || paidAt < first || paidAt >= end || exists {
			return nil, nil, fmt.Errorf("payment: 模拟通道账单第 %d 行的流水无效或重复", line)
		}
		facts[fact.PaymentNo] = fact
		numbers = append(numbers, fact.PaymentNo)
	}
}

// ReconcileMockDay 按北京时间比较已结束交易日的模拟扣款，重跑不会重复记账或冲正。
func (s *Service) ReconcileMockDay(ctx context.Context, day time.Time) (map[string]int, error) {
	date := day.Format(time.DateOnly)
	body, err := s.channel.request(ctx, http.MethodGet, "/internal/paymock/bills/"+date, s.channel.readKey, nil, mockchannel.MaxBillBytes)
	if err != nil {
		return nil, err
	}
	facts, numbers, err := readBill(body, day)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int)
	for _, no := range numbers {
		result, err := s.applyCharge(ctx, facts[no], true)
		if err != nil {
			return nil, err
		}
		if result == "payment_missing" {
			detail := fmt.Sprintf("%s 通道有流水但平台无支付单，金额 %d", date, facts[no].AmountCents)
			if err := s.anomaly(ctx, s.db, no, "channel_only", detail); err != nil {
				return nil, err
			}
		}
		counts[result]++
	}
	rows, err := s.db.QueryContext(ctx, `SELECT payment_no FROM payment WHERE status='succeeded' AND paid_at>=? AND paid_at<?`, day.UTC(), day.AddDate(0, 0, 1).UTC())
	if err != nil {
		return nil, err
	}
	var missing []string
	for rows.Next() {
		var no string
		if err := rows.Scan(&no); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		if _, exists := facts[no]; !exists {
			missing = append(missing, no)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for _, no := range missing {
		if err := s.anomaly(ctx, s.db, no, "platform_only", date+" 平台已支付但通道账单无此流水"); err != nil {
			return nil, err
		}
		counts["platform_only"]++
	}
	return counts, nil
}

// ReconcileNextMockDay 每次核对一个已出账的日期。成功后才前移游标，跨日或重启后继续补跑。
func (s *Service) ReconcileNextMockDay(ctx context.Context, now time.Time) (string, map[string]int, error) {
	var date string
	if err := s.db.QueryRowContext(ctx, `SELECT DATE_FORMAT(next_day, '%Y-%m-%d') FROM mock_reconcile_cursor WHERE id=1`).Scan(&date); err != nil {
		return "", nil, err
	}
	day, err := mockchannel.Day(date)
	if err != nil {
		return "", nil, err
	}
	if now.Before(day.AddDate(0, 0, 1).Add(2*time.Hour + 30*time.Minute)) {
		return "", nil, nil
	}
	counts, err := s.ReconcileMockDay(ctx, day)
	if err != nil {
		return "", nil, err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE mock_reconcile_cursor SET next_day=next_day+INTERVAL 1 DAY WHERE id=1 AND next_day=?`, date)
	return date, counts, err
}
