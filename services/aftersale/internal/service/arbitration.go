package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/google/uuid"
)

func (s *Service) Rule(ctx context.Context, req *aftersale.RulingReq) (*aftersale.Aftersale, error) {
	decision, reason := req.GetDecision(), strings.TrimSpace(req.GetReason())
	if _, err := uuid.Parse(req.GetOperationId()); err != nil || utf8.RuneCountInString(reason) == 0 || utf8.RuneCountInString(reason) > 500 {
		return nil, errs.Invalid("缺少有效的裁决原因或操作编号")
	}
	amount := req.GetAmountCents()
	if decision != "buyer_full" && decision != "buyer_partial" && decision != "merchant" ||
		decision == "buyer_partial" && amount <= 0 || decision != "buyer_partial" && amount != 0 {
		return nil, errs.InvalidField("decision", "裁决结果或金额不正确")
	}
	var refund *aftersale.Aftersale
	var sagaID int64
	asNo := req.GetAsNo()
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		row, err := load(ctx, tx, asNo, "", 0, true)
		if err != nil {
			return err
		}
		var priorID, priorDecision, priorReason string
		var priorAmount int64
		err = tx.QueryRowContext(ctx, `SELECT operation_id,decision,reason,ruled_cents FROM aftersale_ruling WHERE as_no=?`, asNo).
			Scan(&priorID, &priorDecision, &priorReason, &priorAmount)
		if err == nil {
			if priorID != req.GetOperationId() || priorDecision != decision || priorReason != reason ||
				decision == "buyer_partial" && priorAmount != amount {
				return errs.Conflict("ruled")
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if row.GetStatus() != stEscalated {
			return errs.Conflict(row.GetStatus())
		}
		ruled := amount
		switch decision {
		case "buyer_full":
			ruled = row.AmountCents
		case "buyer_partial":
			if ruled >= row.AmountCents {
				return errs.InvalidField("amount_cents", "部分退款须小于申请金额")
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO aftersale_ruling (as_no,operation_id,decision,requested_cents,ruled_cents,reason) VALUES (?,?,?,?,?,?)`,
			asNo, req.GetOperationId(), decision, row.AmountCents, ruled, reason); err != nil {
			return err
		}
		c := change{from: []string{stEscalated}, actor: "platform", note: reason}
		if decision == "merchant" {
			c.to, c.tag, c.action = stClosed, "closed", "平台裁决支持商家"
			return s.moveTx(ctx, tx, asNo, "", 0, c)
		}
		c.to, c.tag, c.action = stRefunding, "approved", "平台裁决退还指定金额"
		c.set, c.args = ", amount_cents=?", []any{ruled}
		c.also = func(_ *sql.Tx, a *aftersale.Aftersale) error {
			a.AmountCents = ruled // 同事务事件也携带裁决后的金额。
			return nil
		}
		if err := s.moveTx(ctx, tx, asNo, "", 0, c); err != nil {
			return err
		}
		if refund, err = s.lockRefunding(ctx, tx, asNo); err != nil {
			return err
		}
		sagaID, _, _, err = s.ensureSaga(ctx, tx, refund)
		return err
	})
	if err != nil {
		return nil, err
	}
	if refund != nil {
		if err := s.runSaga(ctx, refund, sagaID); err != nil {
			s.log.ErrorContext(ctx, "售后裁决已登记，退款交由定时任务续跑", "as_no", asNo, "err", err)
		}
	}
	return s.detail(ctx, asNo, "", 0)
}

func (s *Service) ListArbitrations(ctx context.Context, req *aftersale.ArbitrationReq) (*aftersale.ArbitrationPage, error) {
	page, size := int(req.GetPage()), int(req.GetPageSize())
	if page < 1 || size < 1 || size > 50 || page > 10000/size {
		return nil, errs.InvalidField("page", "售后分页超出范围")
	}
	where := " WHERE "
	switch req.GetStatus() {
	case "pending":
		where += "a.status='escalated'"
	case "ruled":
		where += "r.as_no IS NOT NULL"
	case "all", "":
		where += "(a.status='escalated' OR r.as_no IS NOT NULL)"
	default:
		return nil, errs.InvalidField("status", "售后裁决状态不合法")
	}
	const from = " FROM aftersale a LEFT JOIN aftersale_ruling r ON r.as_no=a.as_no"
	v := &aftersale.ArbitrationPage{Items: []*aftersale.ArbitrationRow{}}
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*)"+from+where).Scan(&v.Total); err != nil {
		return nil, err
	}
	cols := strings.Split(aftersaleCols, ",")
	for i := range cols {
		cols[i] = "a." + strings.TrimSpace(cols[i])
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+strings.Join(cols, ",")+`,
COALESCE((SELECT l.created_at FROM aftersale_log l WHERE l.as_no=a.as_no AND l.to_status='escalated' ORDER BY l.id DESC LIMIT 1),a.updated_at) AS escalated_at,
COALESCE((SELECT l.reason FROM aftersale_log l WHERE l.as_no=a.as_no AND l.to_status='rejected' ORDER BY l.id DESC LIMIT 1),''),
r.decision,r.requested_cents,r.ruled_cents,r.reason,r.operation_id,
(SELECT l.reason FROM aftersale_log l WHERE l.as_no=a.as_no AND l.to_status='escalated' ORDER BY l.id DESC LIMIT 1)`+from+where+" ORDER BY escalated_at,a.as_no LIMIT ? OFFSET ?", size, (page-1)*size)
	if err != nil {
		return nil, fmt.Errorf("aftersale: 读取仲裁列表: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row aftersale.ArbitrationRow
		var at time.Time
		row.Application, err = scanAftersale(func(dst ...any) error {
			return rows.Scan(append(dst, &at, &row.MerchantClaim, &row.Ruling, &row.RequestedCents, &row.RuledCents, &row.RulingReason, &row.OperationId, &row.EscalationReason)...)
		})
		if err != nil {
			return nil, err
		}
		row.EscalatedAtMs = at.UnixMilli()
		v.Items = append(v.Items, &row)
	}
	return v, rows.Err()
}
