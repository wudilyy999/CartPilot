// Package service 实现 payment 服务（docs/platform/08 §3）：
// 同一交易仅一个支付中单；回调验签 + 金额校验 + 条件状态迁移，全部幂等。
package service

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	payment "github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
)

const replayWindow = 5 * time.Minute

type Service struct {
	db      *sql.DB
	ids     *idgen.Generator
	events  *outbox.Writer
	pub     ed25519.PublicKey
	payURL  func(no string) string
	channel *MockChannel
}

func New(db *sql.DB, ids *idgen.Generator, pub ed25519.PublicKey, payURL func(string) string) *Service {
	return &Service{db: db, ids: ids, events: outbox.NewWriter(ids, "payment"), pub: pub, payURL: payURL}
}

// CreatePayment 同一 trade 已有 paying 单时返回原单（换渠道需先关闭原单）；已关单的交易返回 TRADE_CLOSED，
// 已有成功支付的交易拒绝再付，防止重复扣款。
func (s *Service) CreatePayment(ctx context.Context, req *payment.CreatePaymentReq) (*payment.CreatedPayment, error) {
	if req.GetChannel() != "mockpay_wallet" && req.GetChannel() != "mockpay_card" {
		return nil, errs.InvalidField("channel", "不支持的支付方式")
	}
	if req.GetAmountCents() <= 0 {
		return nil, errs.InvalidField("amount_cents", "金额必须为正")
	}
	if req.GetTradeNo() == "" || len(req.GetTradeNo()) > 32 || req.GetBuyerId() <= 0 {
		return nil, errs.Invalid("交易单号与买家不能为空")
	}
	var no string
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := lockTradePayment(ctx, tx, req.GetTradeNo()); err != nil {
			return err
		}
		var closed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM trade_closed WHERE trade_no=?)`, req.GetTradeNo()).Scan(&closed); err != nil {
			return err
		}
		if closed {
			return errs.Business("TRADE_CLOSED", "该订单已关闭")
		}
		var status string
		var buyer, amount int64
		err := tx.QueryRowContext(ctx, `SELECT payment_no, status, buyer_id, amount_cents FROM payment
WHERE trade_no=? ORDER BY status='succeeded' DESC, status='paying' DESC, created_at DESC, payment_no DESC LIMIT 1`, req.GetTradeNo()).
			Scan(&no, &status, &buyer, &amount)
		if err == nil {
			if buyer != req.BuyerId || amount != req.AmountCents {
				return errs.Business("PAYLOAD_MISMATCH", "交易单对应的买家或支付金额不一致")
			}
			if status == "succeeded" {
				return errs.Business("TRADE_ALREADY_PAID", "该订单已支付")
			}
			if status == "paying" {
				return nil // 已有支付中单，返回原单
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		id, err := s.ids.Next()
		if err != nil {
			return err
		}
		no = idgen.BizNo('P', id, idgen.Gene(req.GetBuyerId()))
		now := time.Now().UTC()
		_, err = tx.ExecContext(ctx, `INSERT INTO payment
(payment_no, trade_no, buyer_id, channel, amount_cents, status, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, 'paying', ?, ?)`, no, req.GetTradeNo(), req.GetBuyerId(), req.GetChannel(), req.GetAmountCents(), now, now)
		return err
	})
	if e, ok := errs.As(err); ok {
		return nil, e
	}
	if err != nil {
		return nil, fmt.Errorf("payment: 创建支付单: %w", err)
	}
	return &payment.CreatedPayment{PaymentNo: no, RedirectUrl: s.payURL(no)}, nil
}

func (s *Service) getPayment(ctx context.Context, cond string, arg any) (*payment.PaymentView, time.Time, error) {
	var p payment.PaymentView
	var paid sql.NullTime
	var created time.Time
	err := s.db.QueryRowContext(ctx, `SELECT payment_no, trade_no, status, amount_cents, paid_at, created_at FROM payment WHERE `+cond, arg).
		Scan(&p.PaymentNo, &p.TradeNo, &p.Status, &p.AmountCents, &paid, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, errs.NotFound
	}
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("payment: 查询支付单: %w", err)
	}
	if paid.Valid {
		ms := paid.Time.UnixMilli()
		p.PaidAtMs = &ms
	}
	return &p, created, nil
}

func (s *Service) GetPayment(ctx context.Context, req *payment.ByNoReq) (*payment.PaymentView, error) {
	p, _, err := s.getPayment(ctx, "payment_no=?", req.GetNo())
	return p, err
}

func (s *Service) GetActiveByTrade(ctx context.Context, req *payment.ByNoReq) (*payment.PaymentView, error) {
	p, created, err := s.getPayment(ctx, "trade_no=? ORDER BY status='paying' DESC, status='succeeded' DESC, created_at DESC, payment_no DESC LIMIT 1", req.GetNo())
	if err != nil || s.channel == nil || p.Status != "paying" || time.Since(created) < 10*time.Second {
		return p, err
	}
	if err := s.refreshCharge(ctx, p.PaymentNo); err != nil {
		return nil, err
	}
	return s.GetPayment(ctx, &payment.ByNoReq{No: p.PaymentNo})
}

// Notify 验签并检查时效，使用与主动查询及对账相同的支付状态机。
func (s *Service) Notify(ctx context.Context, req *payment.NotifyReq) (*payment.NotifyResult_, error) {
	no, txn := req.GetPaymentNo(), req.GetChannelTxnNo()
	if !mockchannel.ValidPaymentNo(no) || len(txn) == 0 || len(txn) > 64 || !utf8.ValidString(txn) || strings.Contains(txn, "|") ||
		req.GetAmountCents() <= 0 || req.GetTimestampMs() <= 0 || len(req.GetSignature()) > 128 {
		return nil, errs.Invalid("模拟通道回调格式不正确")
	}
	now := time.Now()
	fact := mockchannel.Fact{PaymentNo: no, AmountCents: req.GetAmountCents(), Transaction: txn, PaidAtMS: now.UnixMilli()}
	if req.IsSetPaidAtMs() {
		fact.PaidAtMS = req.GetPaidAtMs()
		if !fact.Valid() || fact.PaidAtMS > now.Add(replayWindow).UnixMilli() {
			return nil, errs.Invalid("模拟通道到账时间或流水号不合法")
		}
	}
	sig, err := hex.DecodeString(req.GetSignature())
	delta := now.Sub(time.UnixMilli(req.GetTimestampMs()))
	if err != nil || len(sig) != ed25519.SignatureSize || delta > replayWindow || delta < -replayWindow ||
		!ed25519.Verify(s.pub, mockchannel.NotifyMessage(req), sig) {
		return s.logNotify(ctx, no, req)
	}
	result, err := s.applyCharge(ctx, fact, req.IsSetPaidAtMs())
	if err != nil {
		return nil, err
	}
	if result == "payment_missing" {
		return &payment.NotifyResult_{Reason: ptr("支付单不存在")}, nil
	}
	return &payment.NotifyResult_{Accepted: true}, nil
}

func (s *Service) applyCharge(ctx context.Context, fact mockchannel.Fact, independent bool) (string, error) {
	var result string
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var tradeNo, status, recorded string
		var amount int64
		// 先定位交易，再按与关单相同的顺序锁交易和支付单。
		err := tx.QueryRowContext(ctx, `SELECT trade_no FROM payment WHERE payment_no=? AND BINARY payment_no=?`, fact.PaymentNo, fact.PaymentNo).Scan(&tradeNo)
		if errors.Is(err, sql.ErrNoRows) {
			result = "payment_missing"
			return nil
		}
		if err != nil {
			return err
		}
		if err := lockTradePayment(ctx, tx, tradeNo); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT amount_cents, status, channel_txn_no FROM payment WHERE payment_no=? FOR UPDATE`, fact.PaymentNo).
			Scan(&amount, &status, &recorded); err != nil {
			return err
		}
		record := func(kind, detail string) error {
			result = kind
			return s.anomaly(ctx, tx, fact.PaymentNo, kind, fmt.Sprintf("%s，流水 %s，通道金额 %d", detail, fact.Transaction, fact.AmountCents))
		}
		if amount != fact.AmountCents {
			return record("amount_mismatch", "到账金额不符")
		}
		if status == "succeeded" {
			switch {
			case recorded != fact.Transaction:
				return record("duplicate_charge", "成功后再次扣款")
			case fact.Reversed:
				return record("channel_reversed", "平台成功但通道已冲正")
			}
			result = "matched"
			return nil
		}
		if status == "paying" {
			// 兼容旧版本关单并发留下的支付中单。
			var closed bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM trade_closed WHERE trade_no=?)`, tradeNo).Scan(&closed); err != nil {
				return err
			}
			if closed {
				if _, err := tx.ExecContext(ctx, `UPDATE payment SET status='closed', updated_at=UTC_TIMESTAMP(3) WHERE payment_no=?`, fact.PaymentNo); err != nil {
					return err
				}
				status = "closed"
			}
		}
		if status == "closed" {
			if err := record("late_credit", "关单后到账"); err != nil || !independent {
				return err
			}
			result = "late_credit_pending"
			var reversedAt *time.Time
			if fact.Reversed {
				now := time.Now().UTC()
				reversedAt = &now
			}
			// 保留首次可信流水，已确认的冲正只允许补记，回调重放不能重开任务。
			if _, err := tx.ExecContext(ctx, `INSERT INTO mock_reversal (payment_no, amount_cents, paid_at_ms, reversed_at)
VALUES (?, ?, ?, ?) AS incoming ON DUPLICATE KEY UPDATE reversed_at=IF(mock_reversal.amount_cents=incoming.amount_cents AND
mock_reversal.paid_at_ms=incoming.paid_at_ms, COALESCE(mock_reversal.reversed_at, incoming.reversed_at), mock_reversal.reversed_at)`,
				fact.PaymentNo, fact.AmountCents, fact.PaidAtMS, reversedAt); err != nil {
				return err
			}
			var reversed bool
			if err := tx.QueryRowContext(ctx, `SELECT reversed_at IS NOT NULL FROM mock_reversal WHERE payment_no=?`, fact.PaymentNo).Scan(&reversed); err != nil {
				return err
			}
			if reversed {
				result = "late_credit_reversed"
			}
			return nil
		}
		if status != "paying" || fact.Reversed {
			return record("status_mismatch", "通道流水不能推进当前支付状态")
		}
		paidAt := time.UnixMilli(fact.PaidAtMS).UTC()
		res, err := tx.ExecContext(ctx, `UPDATE payment SET status='succeeded', channel_txn_no=?, paid_at=?, updated_at=UTC_TIMESTAMP(3)
WHERE payment_no=? AND status='paying'`, fact.Transaction, paidAt, fact.PaymentNo)
		if store.IsDuplicate(err) {
			return record("txn_reused", "渠道流水号复用")
		}
		n, err := store.Affected(res, err)
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("payment: 状态迁移影响 %d 行", n)
		}
		result = "recovered"
		_, err = s.events.Add(ctx, tx, outbox.Event{
			Topic: "vc_payment", Tag: "succeeded", Type: "payment.succeeded", ShardingKey: tradeNo,
			Data: map[string]any{"payment_no": fact.PaymentNo, "trade_no": tradeNo, "amount_cents": fact.AmountCents, "paid_at_ms": fact.PaidAtMS},
		})
		return err
	})
	if err != nil {
		return "", fmt.Errorf("payment: 应用通道流水: %w", err)
	}
	return result, nil
}

func (s *Service) anomaly(ctx context.Context, tx store.Querier, no, kind, detail string) error {
	id, err := s.ids.Next()
	if err != nil {
		return err
	}
	fingerprint := sha256.Sum256([]byte(no + "\x00" + kind + "\x00" + detail))
	if _, err := tx.ExecContext(ctx, `INSERT INTO payment_anomaly (id, payment_no, kind, detail, created_at, fingerprint)
VALUES (?, ?, ?, ?, UTC_TIMESTAMP(3), ?) ON DUPLICATE KEY UPDATE fingerprint=fingerprint`, id, no, kind, detail, fingerprint[:]); err != nil {
		return err
	}
	if kind == "late_credit" {
		_, err = tx.ExecContext(ctx, `UPDATE payment SET late_credit=1 WHERE payment_no=? AND late_credit=0`, no)
	}
	return err
}

func (s *Service) logNotify(ctx context.Context, no string, req *payment.NotifyReq) (*payment.NotifyResult_, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	id, err := s.ids.Next()
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO payment_notify_log (id, payment_no, raw, verified, created_at) VALUES (?, ?, ?, ?, UTC_TIMESTAMP(3))`,
		id, no, string(data), false); err != nil {
		return nil, fmt.Errorf("payment: 记录回调: %w", err)
	}
	return &payment.NotifyResult_{Accepted: false, Reason: ptr("验签失败或已过期")}, nil
}

func (s *Service) MarkLateCredit(ctx context.Context, req *payment.ByNoReq) (*payment.Empty, error) {
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var late bool
		err := tx.QueryRowContext(ctx, `SELECT late_credit FROM payment WHERE payment_no=? AND status='closed' FOR UPDATE`, req.GetNo()).Scan(&late)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil || late {
			return err
		}
		return s.anomaly(ctx, tx, req.GetNo(), "late_credit", "关单后到账")
	})
	if err != nil {
		return nil, fmt.Errorf("payment: 标记关单后到账: %w", err)
	}
	return &payment.Empty{}, nil
}

// ClosePayment paying → closed，释放 uk_trade_active；已终态幂等返回成功。
func (s *Service) ClosePayment(ctx context.Context, req *payment.ByNoReq) (*payment.Empty, error) {
	_, err := s.db.ExecContext(ctx, `UPDATE payment SET status='closed', updated_at=UTC_TIMESTAMP(3) WHERE payment_no=? AND status='paying'`, req.GetNo())
	if err != nil {
		return nil, fmt.Errorf("payment: 关闭支付单: %w", err)
	}
	return &payment.Empty{}, nil
}

// Refund 原路退款（docs/platform/08 §5）：锁住交易的成功支付单使同一交易的退款串行；
// 同一 refund_no 重复请求返回原结果，内容不一致拒绝；累计退款超过实付拒绝。
// 模拟通道同步成功：同一事务写退款单与 payment.refunded（分区键 trade_no）。
func (s *Service) Refund(ctx context.Context, req *payment.RefundReq) (*payment.RefundView, error) {
	if req.GetTradeNo() == "" || len(req.GetTradeNo()) > 32 || req.GetAftersaleNo() == "" || len(req.GetAftersaleNo()) > 32 || req.GetRefundNo() == "" || len(req.GetRefundNo()) > 40 || req.GetAmountCents() <= 0 {
		return nil, errs.Invalid("退款参数不合法")
	}
	view := &payment.RefundView{RefundNo: req.GetRefundNo()}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var paid int64
		err := tx.QueryRowContext(ctx, `SELECT payment_no, amount_cents FROM payment WHERE trade_no=? AND status='succeeded' FOR UPDATE`, req.GetTradeNo()).
			Scan(&view.PaymentNo, &paid)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.Business("TRADE_NOT_PAID", "该交易没有成功的支付")
		}
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT trade_no, aftersale_no, amount_cents, status, channel_refund_no FROM refund WHERE refund_no=?`, req.GetRefundNo()).
			Scan(&view.TradeNo, &view.AftersaleNo, &view.AmountCents, &view.Status, &view.ChannelRefundNo)
		if err == nil {
			if view.TradeNo != req.GetTradeNo() || view.AftersaleNo != req.GetAftersaleNo() || view.AmountCents != req.GetAmountCents() {
				return errs.Business("PAYLOAD_MISMATCH", "同一退款单号的内容不一致")
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var refunded int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(amount_cents),0) FROM refund WHERE payment_no=?`, view.PaymentNo).Scan(&refunded); err != nil {
			return err
		}
		if req.GetAmountCents() > paid-refunded {
			return errs.Business("REFUND_EXCEEDED", "退款金额超过可退金额").With("refundable_cents", paid-refunded)
		}
		view.TradeNo, view.AftersaleNo, view.AmountCents = req.GetTradeNo(), req.GetAftersaleNo(), req.GetAmountCents()
		view.Status, view.ChannelRefundNo = "succeeded", "MOCKRF-"+req.GetRefundNo()
		if _, err := tx.ExecContext(ctx, `INSERT INTO refund (refund_no, payment_no, trade_no, aftersale_no, amount_cents, status, channel_refund_no, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`, view.RefundNo, view.PaymentNo, view.TradeNo, view.AftersaleNo, view.AmountCents, view.Status, view.ChannelRefundNo); err != nil {
			if store.IsDuplicate(err) {
				return errs.Business("PAYLOAD_MISMATCH", "同一退款单号的内容不一致")
			}
			return err
		}
		_, err = s.events.Add(ctx, tx, outbox.Event{
			Topic: "vc_payment", Tag: "refunded", Type: "payment.refunded", ShardingKey: view.TradeNo,
			Data: map[string]any{"refund_no": view.RefundNo, "payment_no": view.PaymentNo, "trade_no": view.TradeNo,
				"aftersale_no": view.AftersaleNo, "amount_cents": view.AmountCents},
		})
		return err
	})
	if e, ok := errs.As(err); ok {
		return nil, e
	}
	if err != nil {
		return nil, fmt.Errorf("payment: 退款 %s: %w", req.GetRefundNo(), err)
	}
	return view, nil
}

func ptr(v string) *string { return &v }
