package service

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/google/uuid"
)

const opsWithdrawalSelect = `SELECT id, shop_id, amount_cents, status, created_at, review_request_id, reviewer_id, reviewed_at, reject_reason FROM withdrawal`

func scanOpsWithdrawal(row interface{ Scan(...any) error }) (*settlement.OpsWithdrawal, error) {
	var out settlement.OpsWithdrawal
	var created time.Time
	var reviewed sql.NullTime
	var reason string
	err := row.Scan(&out.Id, &out.ShopId, &out.AmountCents, &out.Status, &created,
		&out.ReviewRequestId, &out.ReviewerId, &reviewed, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, err
	}
	out.CreatedAtMs = created.UnixMilli()
	if reviewed.Valid {
		ms := reviewed.Time.UnixMilli()
		out.ReviewedAtMs = &ms
	}
	if reason != "" {
		out.RejectReason = &reason
	}
	return &out, nil
}

func (s *Service) ListOpsWithdrawals(ctx context.Context, req *settlement.OpsWithdrawalsReq) (*settlement.OpsWithdrawals, error) {
	page, size := req.GetPage(), req.GetPageSize()
	if page < 1 || page > 10000 || size < 1 || size > 100 {
		return nil, errs.Invalid("分页参数不合法")
	}
	where := " WHERE 1=1"
	var args []any
	switch status := req.GetStatus(); status {
	case "frozen", "approved", "paying", "failed", "rejected", "paid":
		where += " AND status=?"
		args = append(args, status)
	case "":
	default:
		return nil, errs.InvalidField("status", "提现状态不合法")
	}
	if req.IsSetShopId() {
		if req.GetShopId() <= 0 {
			return nil, errs.InvalidField("shop_id", "店铺 ID 不合法")
		}
		where += " AND shop_id=?"
		args = append(args, req.GetShopId())
	}

	out := &settlement.OpsWithdrawals{Items: []*settlement.OpsWithdrawal{}}
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM withdrawal"+where, args...).Scan(&out.Total); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, opsWithdrawalSelect+where+" ORDER BY id DESC LIMIT ? OFFSET ?", append(args, size, (page-1)*size)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanOpsWithdrawal(rows)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}

func validReviewRequestID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id.String() == value && id.Version() == 4 && id.Variant() == uuid.RFC4122
}

func (s *Service) GetWithdrawalByReview(ctx context.Context, req *settlement.WithdrawalReviewReq) (*settlement.OpsWithdrawal, error) {
	if !validReviewRequestID(req.GetReviewRequestId()) {
		return nil, errs.InvalidField("review_request_id", "需要原审计请求号（UUIDv4）")
	}
	return scanOpsWithdrawal(s.db.QueryRowContext(ctx, opsWithdrawalSelect+" WHERE review_request_id=?", req.GetReviewRequestId()))
}

func (s *Service) DecideWithdrawal(ctx context.Context, req *settlement.WithdrawalDecisionReq) (*settlement.OpsWithdrawal, error) {
	if req.GetId() <= 0 || req.GetShopId() <= 0 || req.GetReviewerId() <= 0 || !validReviewRequestID(req.GetReviewRequestId()) {
		return nil, errs.Invalid("提现审核标识不合法")
	}
	reason := strings.TrimSpace(req.GetRejectReason())
	var next string
	switch req.GetDecision() {
	case "approve":
		next = "approved"
		if req.IsSetRejectReason() {
			return nil, errs.InvalidField("reason", "审核通过不使用驳回原因")
		}
	case "reject":
		next = "rejected"
		if reason == "" || utf8.RuneCountInString(req.GetRejectReason()) > 512 {
			return nil, errs.InvalidField("reason", "请提供 1–512 字符的驳回原因")
		}
	default:
		return nil, errs.InvalidField("decision", "需要 approve 或 reject")
	}
	var out *settlement.OpsWithdrawal
	err := s.ledgerTx(ctx, func(tx *sql.Tx) error {
		out = nil
		id, shop := req.GetId(), req.GetShopId()
		current, err := scanOpsWithdrawal(tx.QueryRowContext(ctx, opsWithdrawalSelect+" WHERE id=? AND shop_id=? FOR UPDATE", id, shop))
		if err != nil {
			return err
		}
		if current.GetReviewRequestId() == req.GetReviewRequestId() {
			sameDecision := current.Status == next || next == "approved" && (current.Status == "paying" || current.Status == "paid" || current.Status == "failed")
			if !sameDecision || current.GetReviewerId() != req.GetReviewerId() || current.GetRejectReason() != reason {
				return errs.IdempotencyReused
			}
			out = current
			return nil
		}
		if current.Status != "frozen" {
			return errs.Conflict(current.Status)
		}
		if next == "approved" {
			if err := lockLocalActiveShop(ctx, tx, shop); err != nil {
				return err
			}
			if sources := s.cycleSources; sources != nil {
				if err := sources.lockActiveShop(ctx, tx, shop); err != nil {
					return err
				}
			}
		} else {
			available := accountRef{ownerMerchant, shop, accMerchantAvail}
			// 与申请提现同方向取账户锁，即使退回分录的资金方向相反。
			var accountID int64
			if err := tx.QueryRowContext(ctx, "SELECT id FROM account WHERE owner_type=? AND owner_id=? AND type=? FOR UPDATE",
				available.ownerType, available.ownerID, available.typ).Scan(&accountID); err != nil {
				return err
			}
			list := []entry{{debit: accountRef{ownerMerchant, shop, accMerchantFrozen}, credit: available, amount: current.AmountCents}}
			if _, err := s.applyInTx(ctx, tx, "withdrawal_reject", strconv.FormatInt(id, 10), entriesFingerprint(list), list); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE withdrawal SET status=?, review_request_id=?, reviewer_id=?, reviewed_at=UTC_TIMESTAMP(3), reject_reason=? WHERE id=?`,
			next, req.GetReviewRequestId(), req.GetReviewerId(), reason, id)
		if store.IsDuplicate(err) {
			return errs.IdempotencyReused
		}
		if err != nil {
			return err
		}
		out, err = scanOpsWithdrawal(tx.QueryRowContext(ctx, opsWithdrawalSelect+" WHERE id=?", id))
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
