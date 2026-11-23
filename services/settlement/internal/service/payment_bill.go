package service

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

const maxBillRows = 3000

var billChannel = regexp.MustCompile(`^[a-z0-9_-]{1,24}$`)

// ReconcilePaymentBill 在一条快照查询中比对支付主库及账本。传入的通道明细只用于计算差异。
func (s *Service) ReconcilePaymentBill(ctx context.Context, req *settlement.PaymentBillReq) (*settlement.PaymentBillReport, error) {
	const layout = "2006-01-02"
	day := req.GetBusinessDay()
	start, err := time.ParseInLocation(layout, day, shanghai)
	if err != nil || start.Format(layout) != day || start.Year() < 1000 || !billChannel.MatchString(req.GetChannel()) || len(req.Rows) > maxBillRows {
		return nil, errs.Invalid("需要有效的北京时间账单日期、支付通道及整日账单（最多 3000 行）")
	}
	source := make(map[string]*settlement.PaymentBillRow, len(req.Rows))
	channelIDs := make(map[string]bool, len(req.Rows))
	for _, row := range req.Rows {
		if row == nil || !validBillID(row.PaymentNo, 32) || !validBillID(row.ChannelTxnNo, 64) ||
			row.AmountCents <= 0 || row.AmountCents > maxEntryAmount {
			return nil, errs.Invalid("账单行的支付单号、通道流水号或金额不合法")
		}
		if source[row.PaymentNo] != nil || channelIDs[row.ChannelTxnNo] {
			return nil, errs.Invalid("账单内支付号或通道流水号重复")
		}
		source[row.PaymentNo] = row
		channelIDs[row.ChannelTxnNo] = true
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	end := start.AddDate(0, 0, 1).UTC()
	var now time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(3)`).Scan(&now); err != nil {
		return nil, err
	}
	if end.After(now) {
		return nil, errs.InvalidField("business_day", "只能核对已结束的账单日")
	}
	paymentSchema := "payment_db"
	if s.cycleSources != nil {
		paymentSchema = s.cycleSources.payment
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.payment_no, p.channel_txn_no, p.amount_cents,
EXISTS (SELECT 1 FROM journal_batch b WHERE b.biz_type='payment_received' AND b.biz_no=p.payment_no)
AND (SELECT COUNT(*) FROM journal_entry e WHERE e.biz_type='payment_received' AND e.biz_no=p.payment_no)=1
AND EXISTS (SELECT 1 FROM journal_entry e
 JOIN account d ON d.id=e.debit_account JOIN account c ON c.id=e.credit_account
 WHERE e.biz_type='payment_received' AND e.biz_no=p.payment_no AND e.amount_cents=p.amount_cents
 AND d.owner_type='platform' AND d.owner_id=0 AND d.type='channel_clearing'
 AND c.owner_type='platform' AND c.owner_id=0 AND c.type='buyer_paid_clearing')
FROM `+paymentSchema+`.payment p WHERE p.channel=? AND p.status='succeeded' AND p.paid_at>=? AND p.paid_at<?
LIMIT ?`, req.GetChannel(), start.UTC(), end, maxBillRows+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &settlement.PaymentBillReport{ChannelCount: int32(len(source)), Differences: []*settlement.PaymentBillDifference{}}
	for rows.Next() {
		var no, txn string
		var amount int64
		var posted bool
		if err := rows.Scan(&no, &txn, &amount, &posted); err != nil {
			return nil, err
		}
		out.PlatformCount++
		if out.PlatformCount > maxBillRows {
			return nil, errs.Business("PAYMENT_BILL_LIMIT", "平台支付单超过整日核对上限，需另行对账")
		}
		row := source[no]
		delete(source, no)
		switch {
		case row == nil:
			out.Differences = append(out.Differences, billDifference(no, "platform_only", &amount, nil))
		case row.AmountCents != amount:
			out.Differences = append(out.Differences, billDifference(no, "amount_mismatch", &amount, &row.AmountCents))
		}
		if row != nil && row.ChannelTxnNo != txn {
			out.Differences = append(out.Differences, billDifference(no, "channel_txn_mismatch", &amount, &row.AmountCents))
		}
		if !posted {
			out.Differences = append(out.Differences, billDifference(no, "ledger_mismatch", &amount, nil))
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for no, row := range source {
		out.Differences = append(out.Differences, billDifference(no, "channel_only", nil, &row.AmountCents))
	}
	slices.SortFunc(out.Differences, func(a, b *settlement.PaymentBillDifference) int {
		if byNo := strings.Compare(a.PaymentNo, b.PaymentNo); byNo != 0 {
			return byNo
		}
		return strings.Compare(a.Kind, b.Kind)
	})
	return out, nil
}

func billDifference(no, kind string, platform, channel *int64) *settlement.PaymentBillDifference {
	return &settlement.PaymentBillDifference{PaymentNo: no, Kind: kind, PlatformAmountCents: platform, ChannelAmountCents: channel}
}

func validBillID(id string, width int) bool {
	return id != "" && len(id) <= width && id == strings.TrimSpace(id) && utf8.ValidString(id)
}
