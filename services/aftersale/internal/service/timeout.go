package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// SweepTimeouts 由定时任务每分钟执行（05 §6）：商家 48 小时未处理的仅退款自动同意；买家 7 天未寄回自动关闭；
// 商家收到退货 7 天未确认自动确认；到达续跑时间（next_retry_at，失败按次数指数退避）的退款 Saga 续跑，
// 达到重试上限的 Saga 已置 failed 转人工，不再扫描；退款中却没有 Saga 的单据补建 Saga。每类最多处理 limit 张，返回处理数。
// 单张失败不影响其余单据，错误合并返回；扫描与处理之间状态已被买家或商家推进（冲突）属于正常竞争，跳过。
func (s *Service) SweepTimeouts(ctx context.Context, limit int) (int, error) {
	type sweep struct {
		query string
		args  []any
		apply func(asNo string) error
	}
	const due = `SELECT as_no FROM aftersale WHERE `
	sweeps := []sweep{
		{due + `status=? AND type=? AND deadline_at<=UTC_TIMESTAMP(3) ORDER BY deadline_at LIMIT ?`, []any{stRequested, typeRefundOnly}, func(asNo string) error {
			_, err := s.startRefund(ctx, asNo, "", 0, change{from: []string{stRequested}, to: stApproved, actor: "system",
				action: "商家超时未处理，自动同意退款", tag: "approved"})
			return err
		}},
		{due + `status=? AND deadline_at<=UTC_TIMESTAMP(3) ORDER BY deadline_at LIMIT ?`, []any{stReturning}, func(asNo string) error {
			_, err := s.move(ctx, asNo, "", 0, change{from: []string{stReturning}, to: stClosed, actor: "system",
				action: "买家超时未寄回，售后关闭", tag: "closed", also: func(tx *sql.Tx, a *aftersale.Aftersale) error {
					var signed bool
					if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM return_delivery WHERE as_no=? AND delivered_at IS NOT NULL)", a.AsNo).Scan(&signed); err != nil {
						return err
					}
					if signed || a.DeadlineAtMs > time.Now().UnixMilli() {
						return errs.Conflict(a.Status)
					}
					return nil
				}})
			return err
		}},
		{due + `status=? AND deadline_at<=UTC_TIMESTAMP(3) ORDER BY deadline_at LIMIT ?`, []any{stReturned}, func(asNo string) error {
			_, err := s.confirmReturn(ctx, asNo, "", 0, "system", "商家超时未确认收货，自动确认", true)
			return err
		}},
		{`SELECT as_no FROM refund_saga WHERE status='running' AND next_retry_at<=UTC_TIMESTAMP(3) ORDER BY next_retry_at LIMIT ?`, nil, func(asNo string) error {
			return s.beginRefund(ctx, asNo, false)
		}},
		// 当前代码在同一事务内迁移状态并创建 Saga；旧版本在两步之间崩溃会留下没有 Saga 的退款中单据，补建后按退避续跑。
		{`SELECT a.as_no FROM aftersale a LEFT JOIN refund_saga r ON r.as_no=a.as_no WHERE a.status IN (?,?) AND r.id IS NULL
AND a.updated_at<=UTC_TIMESTAMP(3) - INTERVAL 1 MINUTE ORDER BY a.updated_at LIMIT ?`, []any{stApproved, stRefunding}, func(asNo string) error {
			return s.beginRefund(ctx, asNo, false)
		}},
	}
	var handled int
	var failures []error
	for _, sw := range sweeps {
		rows, err := s.db.QueryContext(ctx, sw.query, append(sw.args, limit)...)
		if err != nil {
			return handled, fmt.Errorf("aftersale: 扫描超时售后: %w", err)
		}
		var due []string
		for rows.Next() {
			var asNo string
			if err := rows.Scan(&asNo); err != nil {
				return handled, errors.Join(err, rows.Close())
			}
			due = append(due, asNo)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return handled, fmt.Errorf("aftersale: 读取超时售后: %w", err)
		}
		for _, asNo := range due {
			err := sw.apply(asNo)
			switch {
			case err == nil:
				handled++
			case errs.Is(err, errs.Conflict("")):
			default:
				failures = append(failures, fmt.Errorf("%s: %w", asNo, err))
			}
		}
	}
	return handled, errors.Join(failures...)
}
