// Package service 实现 notify 服务（docs/platform/04 §11、09 §12）：
// 站内信写入、游标列表、批量已读与未读计数。
package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
	"unicode/utf8"

	notify "github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

type Service struct {
	db          *sql.DB
	ids         *idgen.Generator
	buyerEvents bool
}

func New(db *sql.DB, ids *idgen.Generator) *Service {
	return &Service{db: db, ids: ids}
}

func validSide(side string) bool { return side == "buyer" || side == "merchant" }

// 类型按收件端区分，与前端消息页分类一致。
var messageTypes = map[string]map[string]bool{
	"buyer":    {"trade": true, "aftersale": true, "promotion": true, "assistant": true, "system": true},
	"merchant": {"order": true, "aftersale": true, "audit": true, "platform": true},
}

func validType(side, v string) bool { return messageTypes[side][v] }

func validText(v string, min, max int) bool {
	n := utf8.RuneCountInString(v)
	return utf8.ValidString(v) && n >= min && n <= max
}

func (s *Service) Send(ctx context.Context, req *notify.SendReq) (int64, error) {
	if !validSide(req.GetUserType()) || req.GetUserId() <= 0 || !validType(req.GetUserType(), req.GetType()) ||
		!validText(req.GetTitle(), 1, 200) || !validText(req.GetBody(), 1, 2000) || !validText(req.GetLink(), 0, 500) || !validText(req.GetIdempotencyKey(), 1, 128) {
		return 0, errs.Invalid("消息参数不合法")
	}
	payload, err := json.Marshal(struct{ Type, Title, Body, Link string }{req.GetType(), req.GetTitle(), req.GetBody(), req.GetLink()})
	if err != nil {
		return 0, err
	}
	fingerprint := sha256.Sum256(payload)
	id, err := s.ids.Next()
	if err != nil {
		return 0, err
	}
	err = store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO message (id, user_type, user_id, type, title, body, link, idempotency_key, fingerprint, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`, id, req.GetUserType(), req.GetUserId(), req.GetType(), req.GetTitle(), req.GetBody(), req.GetLink(), req.GetIdempotencyKey(), fingerprint[:])
		if err != nil || !s.buyerEvents || req.GetUserType() != "buyer" {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO buyer_event_outbox(id,buyer_id,event_type) VALUES (?,?,'message.created')`, id, req.GetUserId())
		return err
	})
	if store.IsDuplicate(err) {
		var existingID int64
		var existingFingerprint []byte
		if err := s.db.QueryRowContext(ctx, `SELECT id, fingerprint FROM message WHERE user_type=? AND user_id=? AND idempotency_key=?`, req.GetUserType(), req.GetUserId(), req.GetIdempotencyKey()).Scan(&existingID, &existingFingerprint); err != nil {
			return 0, fmt.Errorf("notify: 查询幂等消息: %w", err)
		}
		if !bytes.Equal(existingFingerprint, fingerprint[:]) {
			return 0, errs.IdempotencyReused
		}
		return existingID, nil
	}
	if err != nil {
		return 0, fmt.Errorf("notify: 写消息: %w", err)
	}
	return id, nil
}

func (s *Service) List(ctx context.Context, req *notify.ListReq) (*notify.ListResp, error) {
	if !validSide(req.GetUserType()) || req.GetUserId() <= 0 || req.GetLimit() <= 0 || req.GetLimit() > 50 || (req.GetType() != "" && !validType(req.GetUserType(), req.GetType())) {
		return nil, errs.Invalid("查询参数不合法")
	}
	query := `SELECT id, type, title, body, link, created_at, read_at FROM message WHERE user_type=? AND user_id=?`
	args := []any{req.GetUserType(), req.GetUserId()}
	if req.GetType() != "" {
		query += ` AND type=?`
		args = append(args, req.GetType())
	}
	if req.GetCursor() != "" {
		cursor, err := strconv.ParseInt(req.GetCursor(), 10, 64)
		if err != nil || cursor <= 0 {
			return nil, errs.InvalidField("cursor", "游标不合法")
		}
		query += ` AND id < ?`
		args = append(args, cursor)
	}
	query += ` ORDER BY id DESC LIMIT ?`
	args = append(args, int(req.GetLimit())+1)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("notify: 查询消息: %w", err)
	}
	defer rows.Close()
	items := []*notify.Message{}
	for rows.Next() {
		var m notify.Message
		var link sql.NullString
		var created time.Time
		var read sql.NullTime
		if err := rows.Scan(&m.Id, &m.Type, &m.Title, &m.Body, &link, &created, &read); err != nil {
			return nil, err
		}
		m.Link = nullStringPtr(link)
		m.CreatedAtMs = created.UnixMilli()
		if read.Valid {
			ms := read.Time.UnixMilli()
			m.ReadAtMs = &ms
		}
		items = append(items, &m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	resp := &notify.ListResp{Items: items}
	limit := int(req.GetLimit())
	if len(items) > limit {
		resp.HasMore = true
		next := strconv.FormatInt(items[limit-1].GetId(), 10)
		resp.NextCursor = &next
		resp.Items = items[:limit]
	}
	return resp, nil
}

func (s *Service) MarkRead(ctx context.Context, req *notify.MarkReadReq) (*notify.Empty, error) {
	if !validSide(req.GetUserType()) || req.GetUserId() <= 0 {
		return nil, errs.Invalid("参数不合法")
	}
	if len(req.GetIds()) > 200 {
		return nil, errs.Invalid("最多标记 200 条消息")
	}
	for _, id := range req.GetIds() {
		if id <= 0 {
			return nil, errs.Invalid("消息 ID 必须为正数")
		}
	}
	if req.Type != nil && (req.Ids != nil || !validType(req.GetUserType(), req.GetType())) {
		return nil, errs.Invalid("类型过滤只用于全部已读")
	}
	if req.Ids != nil && len(req.Ids) == 0 {
		return &notify.Empty{}, nil
	}
	query := `UPDATE message SET read_at=UTC_TIMESTAMP(3) WHERE user_type=? AND user_id=? AND read_at IS NULL`
	args := []any{req.GetUserType(), req.GetUserId()}
	if ids := req.GetIds(); len(ids) > 0 {
		query += ` AND id IN (`
		for i, id := range ids {
			if i > 0 {
				query += ","
			}
			query += "?"
			args = append(args, id)
		}
		query += ")"
	}
	if req.Type != nil {
		query += ` AND type=?`
		args = append(args, req.GetType())
	}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil || !s.buyerEvents || req.GetUserType() != "buyer" {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		id, err := s.ids.Next()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO buyer_event_outbox(id,buyer_id,event_type) VALUES (?,?,'message.read')`, id, req.GetUserId())
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("notify: 标记已读: %w", err)
	}
	return &notify.Empty{}, nil
}

func (s *Service) UnreadCount(ctx context.Context, req *notify.CountReq) (*notify.CountResp, error) {
	if !validSide(req.GetUserType()) || req.GetUserId() <= 0 {
		return nil, errs.Invalid("参数不合法")
	}
	var n int32
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM message WHERE user_type=? AND user_id=? AND read_at IS NULL`,
		req.GetUserType(), req.GetUserId()).Scan(&n); err != nil {
		return nil, fmt.Errorf("notify: 未读计数: %w", err)
	}
	return &notify.CountResp{Unread: n}, nil
}

func nullStringPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}
