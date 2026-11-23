package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (s *Service) ListPendingReviews(ctx context.Context, req *product.PendingReviewsReq) (*product.PendingReviews, error) {
	if req.Limit < 1 || req.Limit > 100 || req.GetAfterId() < 0 {
		return nil, errs.Invalid("分页参数不正确")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,spu_id,rating,content,created_at FROM review
WHERE status='pending' AND order_item_id IS NOT NULL AND id>? ORDER BY id LIMIT ?`, req.GetAfterId(), req.Limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := &product.PendingReviews{Items: []*product.PendingReview{}}
	for rows.Next() {
		row := &product.PendingReview{}
		var created time.Time
		if err := rows.Scan(&row.Id, &row.SpuId, &row.Rating, &row.Content, &created); err != nil {
			return nil, err
		}
		row.CreatedAtMs = created.UnixMilli()
		res.Items = append(res.Items, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(res.Items) > int(req.Limit) {
		res.Items = res.Items[:req.Limit]
		res.NextId = &res.Items[len(res.Items)-1].Id
	}
	return res, nil
}

func (s *Service) DecideReview(ctx context.Context, req *product.ReviewDecisionReq) (*product.ReviewSubmission, error) {
	if req.Id <= 0 || req.ReviewerId <= 0 || req.RequestId == "" || len(req.RequestId) > 64 {
		return nil, errs.Invalid("审核编号或审核人不正确")
	}
	reason := strings.TrimSpace(req.Reason)
	var decision string
	switch req.Decision {
	case "approve":
		if reason != "" {
			return nil, errs.InvalidField("reason", "审核通过不填写驳回理由")
		}
		decision = "visible"
	case "reject":
		if reason == "" || !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > 500 {
			return nil, errs.InvalidField("reason", "请填写 1–500 字的驳回理由")
		}
		decision = "rejected"
	default:
		return nil, errs.InvalidField("decision", "需要 approve 或 reject")
	}

	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		var status, oldReason string
		var reviewer sql.NullInt64
		var requestID sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT IF(status='hidden' AND appeal_status='accepted','visible',status),reviewer_id,decision_request_id,decision_reason FROM review
WHERE id=? AND order_item_id IS NOT NULL FOR UPDATE`, req.Id).Scan(&status, &reviewer, &requestID, &oldReason)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		if requestID.Valid && requestID.String == req.RequestId {
			if reviewer.Int64 != req.ReviewerId || status != decision || oldReason != reason {
				return errs.IdempotencyReused
			}
			return nil
		}
		if status != "pending" {
			return errs.Conflict(status)
		}
		_, err = tx.ExecContext(ctx, `UPDATE review SET status=?,reviewer_id=?,decision_request_id=?,decision_reason=?,reviewed_at=UTC_TIMESTAMP(3) WHERE id=?`,
			decision, req.ReviewerId, req.RequestId, reason, req.Id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &product.ReviewSubmission{Id: req.Id, Status: decision}, nil
}
