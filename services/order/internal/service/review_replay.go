package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/bytedance/gopkg/cloud/metainfo"
	"github.com/google/uuid"
)

func validateReviewEventID(eventID string) error {
	n, err := strconv.ParseInt(eventID, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != eventID {
		return errs.InvalidField("event_id", "事件编号不合法")
	}
	return nil
}

// ListReviewProjectionFailures 只返回指定评价事件的投递元数据，供运营选择原投递号。
func (s *Service) ListReviewProjectionFailures(ctx context.Context, req *order.ReviewFailureQuery) ([]*order.ReviewProjectionFailure, error) {
	eventID := req.GetEventId()
	if err := validateReviewEventID(eventID); err != nil {
		return nil, err
	}
	rows, err := s.router.ByShard(0).DB.QueryContext(ctx, `SELECT message_id, SHA2(payload, 256), created_at
FROM mq_dead_letter WHERE message_key=? AND consumer_group='cg_order' AND topic='vc_review' AND tag='submitted'
ORDER BY created_at DESC, message_id DESC LIMIT 50`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []*order.ReviewProjectionFailure{}
	for rows.Next() {
		row := &order.ReviewProjectionFailure{}
		var at time.Time
		if err := rows.Scan(&row.MessageId, &row.ContentFingerprint, &at); err != nil {
			return nil, err
		}
		row.FailedAtMs = at.UnixMilli()
		items = append(items, row)
	}
	return items, rows.Err()
}

// ReplayReviewProjection 只重放本服务已保存的评价事件，保留原始死信和事件去重编号。
func (s *Service) ReplayReviewProjection(ctx context.Context, req *order.ReviewReplayReq) (*order.ReviewReplayReceipt, error) {
	// 先校验完整审计信息，再锁原投递；投影、去重、回执与处理状态一并提交。
	actorRaw, _ := metainfo.GetValue(ctx, "ops-review-actor")
	actor, err := strconv.ParseInt(actorRaw, 10, 64)
	if err != nil || actor <= 0 || strconv.FormatInt(actor, 10) != actorRaw {
		return nil, errs.InvalidField("actor", "评价重放需要有效运营人员")
	}
	requestID, _ := metainfo.GetValue(ctx, "ops-review-request")
	rid, err := uuid.Parse(requestID)
	if err != nil || rid == uuid.Nil || rid.String() != requestID {
		return nil, errs.InvalidField("request_id", "评价重放需要有效审计请求号")
	}
	encoded, _ := metainfo.GetValue(ctx, "ops-review-reason")
	reason, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil || !utf8.Valid(reason) || strings.TrimSpace(string(reason)) == "" || utf8.RuneCount(reason) > 500 {
		return nil, errs.InvalidField("reason", "请填写 1–500 字的重放原因")
	}
	eventID := req.GetEventId()
	if err := validateReviewEventID(eventID); err != nil {
		return nil, err
	}
	messageID := req.GetMessageId()
	if messageID == "" || len(messageID) > 64 {
		return nil, errs.InvalidField("message_id", "投递编号不合法")
	}
	var receipt *order.ReviewReplayReceipt
	err = store.Tx(ctx, s.router.ByShard(0).DB, func(tx *sql.Tx) error {
		var status string
		var raw []byte
		err := tx.QueryRowContext(ctx, `SELECT status,payload FROM mq_dead_letter WHERE consumer_group='cg_order' AND message_id=? AND message_key=BINARY ? AND topic='vc_review' AND tag='submitted' FOR UPDATE`, messageID, eventID).Scan(&status, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		if status == "discarded" {
			return errs.Conflict(status)
		}
		var conflict bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mq_dead_letter
WHERE consumer_group='cg_order' AND message_key=BINARY ? AND payload<>BINARY ?)`, eventID, raw).Scan(&conflict); err != nil {
			return err
		}
		if conflict {
			return errs.New(409, "REVIEW_EVENT_PAYLOAD_MISMATCH", "相同事件号的原始载荷不一致，请核对死信")
		}
		invalid := errs.Business("REVIEW_EVENT_NOT_REPLAYABLE", "原评价事件不符合投影要求，请核对原始记录")
		event, err := mq.DecodeEnvelope(raw, eventID)
		if err != nil || event.EventType != "review.submitted" {
			return invalid
		}
		if err := s.applyReviewSubmitted(ctx, event, tx); err != nil {
			if errors.Is(err, mq.ErrPermanent) {
				return invalid
			}
			return err
		}
		receipt = &order.ReviewReplayReceipt{ContentFingerprint: fmt.Sprintf("%x", sha256.Sum256(raw))}
		if status == "replayed" {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE mq_dead_letter SET status='replayed',handled_at=UTC_TIMESTAMP(3),handled_by=?,handle_request=?,handle_reason=? WHERE consumer_group='cg_order' AND message_id=?`, actor, requestID, string(reason), messageID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return receipt, nil
}
