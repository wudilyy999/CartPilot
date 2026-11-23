package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// agentRemoveLines 在 cart 主库取整行移除会影响的事实。执行时锁定行，普通购物车写入也受同一行锁约束。
func agentRemoveLines(ctx context.Context, q store.Querier, uid int64, ids []int64, lock string) ([]*cart.AgentRemoveLine, error) {
	args := make([]any, 1, len(ids)+1)
	args[0] = uid
	for _, id := range ids {
		args = append(args, id)
	}
	query := fmt.Sprintf(`SELECT sku_id,title,quantity,selected,valid,price_at_add_cents,added_at FROM %s WHERE user_id=?`, table(uid))
	if len(ids) > 0 {
		query += " AND sku_id IN (" + strings.Repeat("?,", len(ids)-1) + "?)"
	}
	rows, err := q.QueryContext(ctx, query+" ORDER BY sku_id"+lock, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lines := make([]*cart.AgentRemoveLine, 0, len(ids))
	for rows.Next() {
		l := new(cart.AgentRemoveLine)
		var added time.Time
		if err := rows.Scan(&l.SkuId, &l.Title, &l.Quantity, &l.Selected, &l.Valid, &l.PriceAtAddCents, &added); err != nil {
			return nil, err
		}
		l.AddedAt = added.UTC().Format(time.RFC3339Nano)
		lines = append(lines, l)
	}
	return lines, rows.Err()
}

func (s *Service) PreviewAgentRemove(ctx context.Context, req *cart.RemoveReq) (*cart.AgentRemoveSnapshot, error) {
	uid, ids := req.GetUserId(), req.GetSkuIds()
	if err := validUser(uid); err != nil {
		return nil, err
	}
	if err := validSkus(ids); err != nil {
		return nil, err
	}
	lines, err := agentRemoveLines(ctx, s.db, uid, ids, "")
	if err != nil {
		return nil, err
	}
	if len(lines) != len(ids) {
		return nil, errs.Business("CART_LINE_NOT_FOUND", "购物车中缺少待移除的商品，不能生成整批预览")
	}
	return &cart.AgentRemoveSnapshot{Lines: lines}, nil
}

func (s *Service) ExecuteAgentRemove(ctx context.Context, req *cart.AgentRemoveReq) (*cart.AgentRemoveReceipt, error) {
	uid, proposal := req.GetRef().GetUserId(), req.GetRef().GetProposalId()
	if uid <= 0 || proposal <= 0 || len(req.GetFingerprint()) != 64 {
		return nil, errs.Invalid("购物车预览请求不正确")
	}
	want := req.GetLines()
	ids := make([]int64, len(want))
	for i, l := range want {
		ids[i] = l.GetSkuId()
		if i > 0 && ids[i-1] >= ids[i] {
			return nil, errs.Invalid("购物车快照规格应唯一且有序")
		}
	}
	if err := validSkus(ids); err != nil {
		return nil, err
	}
	var out cart.AgentRemoveReceipt
	removed := false
	err := s.withUserLock(ctx, uid, func(tx *sql.Tx) error {
		var fingerprint, mode string
		err := tx.QueryRowContext(ctx, `SELECT fingerprint,status,mode FROM cart_agent_remove_receipt WHERE user_id=? AND proposal_id=?`,
			uid, proposal).Scan(&fingerprint, &out.Status, &mode)
		if err == nil {
			if fingerprint != req.GetFingerprint() || mode != "remove_only_v1" {
				return errs.IdempotencyReused
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		current, err := agentRemoveLines(ctx, tx, uid, ids, " FOR UPDATE")
		if err != nil {
			return err
		}
		out.Status = "stale"
		if slices.EqualFunc(current, want, func(a, b *cart.AgentRemoveLine) bool { return *a == *b }) {
			args := make([]any, 1, len(ids)+1)
			args[0] = uid
			for _, id := range ids {
				args = append(args, id)
			}
			marks := strings.Repeat("?,", len(ids)-1) + "?"
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE user_id=? AND sku_id IN (%s)`, table(uid), marks), args...); err != nil {
				return err
			}
			out.Status, removed = "executed", true
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cart_agent_remove_receipt(user_id,proposal_id,fingerprint,status) VALUES (?,?,?,?)`,
			uid, proposal, req.GetFingerprint(), out.Status)
		return err
	})
	if errs.Is(err, errCartBusy) {
		// 用同一回执唯一键裁决并发：若失败回执先写入，在途移除即使已删行也会随事务回滚。
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_, err = s.db.ExecContext(saveCtx, `INSERT INTO cart_agent_remove_receipt(user_id,proposal_id,fingerprint,status) VALUES (?,?,?,'failed')`,
			uid, proposal, req.GetFingerprint())
		if err == nil {
			return &cart.AgentRemoveReceipt{Status: "failed"}, nil
		}
		if store.IsDuplicate(err) {
			var fingerprint, mode string
			err = s.db.QueryRowContext(saveCtx, `SELECT fingerprint,status,mode FROM cart_agent_remove_receipt WHERE user_id=? AND proposal_id=?`,
				uid, proposal).Scan(&fingerprint, &out.Status, &mode)
			if err == nil && (fingerprint != req.GetFingerprint() || mode != "remove_only_v1") {
				return nil, errs.IdempotencyReused
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("cart: 执行助手购物车移除: %w", err)
	}
	if removed {
		s.invalidate(ctx, uid)
	}
	return &out, nil
}

func (s *Service) GetAgentRemoveReceipt(ctx context.Context, req *cart.AgentRemoveRef) (*cart.AgentRemoveReceipt, error) {
	var out cart.AgentRemoveReceipt
	err := s.db.QueryRowContext(ctx, `SELECT status,mode,fingerprint FROM cart_agent_remove_receipt WHERE user_id=? AND proposal_id=?`,
		req.GetUserId(), req.GetProposalId()).Scan(&out.Status, &out.Mode, &out.Fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return &cart.AgentRemoveReceipt{Status: "not_found"}, nil
	}
	return &out, err
}
