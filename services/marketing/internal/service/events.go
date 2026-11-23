package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// flashByTradeQuery 订单 paid/closed 事件按交易号找秒杀预约。唯一索引建在生成列 trade_key（trade_no 为空串时取 NULL）上，
// 等值查 trade_no 用不上索引；查 trade_key 走 uk_trade，传入空串时 NULLIF 后为 NULL，等值比较不会命中任何行。
const flashByTradeQuery = `SELECT act_sku_id,reservation_id FROM flash_reservation WHERE trade_key=?`

type orderEvent struct {
	TradeNo       string `json:"trade_no"`
	ReservationID string `json:"reservation_id"`
	Reason        string `json:"reason"`
}

// HandleEvent 供 cg_marketing 消费：参数非法、状态矛盾、记录不存在重试也不会成功，按永久失败转入死信；
// 其余错误（数据库、Redis、降级）返回后由消息重投。
func (s *Service) HandleEvent(ctx context.Context, e mq.Envelope) error {
	err := s.handleEvent(ctx, e)
	if errs.Is(err, errs.Invalid("")) || errs.Is(err, errs.Conflict("")) || errs.Is(err, errs.NotFound) || errs.Is(err, errs.IdempotencyReused) {
		return fmt.Errorf("%w: %w", mq.ErrPermanent, err)
	}
	return err
}

// handleEvent 的去重标记与本地业务同事务；回补失败保留意图并返回错误供消费重试。
func (s *Service) handleEvent(ctx context.Context, e mq.Envelope) error {
	if e.EventID == "" || len(e.EventID) > 64 || e.SchemaVersion != 1 {
		return errs.Invalid("营销事件版本或标识不合法")
	}
	if e.EventType == "aftersale.refund_total" {
		return s.returnCoupons(ctx, e)
	}
	var data orderEvent
	if err := json.Unmarshal(e.Data, &data); err != nil {
		return fmt.Errorf("%w: 营销事件数据: %v", mq.ErrPermanent, err)
	}
	switch e.EventType {
	case "order.paid", "order.closed":
		if data.TradeNo == "" || len(data.TradeNo) > 32 {
			return errs.Invalid("订单事件缺少有效交易号")
		}
	case "flashsale.created", "flashsale.failed":
		if !validToken(data.ReservationID) || len(data.TradeNo) > 32 || len(data.Reason) > 256 || (e.EventType == "flashsale.created" && data.TradeNo == "") {
			return errs.Invalid("秒杀结果事件不合法")
		}
	default:
		return errs.Invalid("营销不支持该事件类型")
	}
	if data.ReservationID != "" && !validToken(data.ReservationID) {
		return errs.Invalid("秒杀预约号不合法")
	}
	if strings.HasPrefix(e.EventType, "flashsale.") && s.Flash == nil {
		return errs.Degraded("flash")
	}
	var activityID int64
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		// 建单与终态来自不同主题。先按交易号获取同一行锁，再查询预约，
		// 防止终态先查不到绑定、建单同时查不到终态，两边都提交去重标记。
		if e.EventType == "flashsale.created" || e.EventType == "order.paid" || e.EventType == "order.closed" {
			if err := lockOrderResult(ctx, tx, data.TradeNo); err != nil {
				return err
			}
		}
		// 活动 ID 查找在去重前执行，使已处理事件的回补仍可重试。
		if data.ReservationID != "" {
			if err := tx.QueryRowContext(ctx, `SELECT act_sku_id FROM flash_reservation WHERE reservation_id=?`, data.ReservationID).Scan(&activityID); errors.Is(err, sql.ErrNoRows) {
				return errs.NotFound
			} else if err != nil {
				return err
			}
		} else if e.EventType == "order.paid" || e.EventType == "order.closed" {
			err := tx.QueryRowContext(ctx, flashByTradeQuery, data.TradeNo).Scan(&activityID, &data.ReservationID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if activityID != 0 {
			if s.Flash == nil {
				return errs.Degraded("flash")
			}
			if _, _, _, err := s.Flash.activity(ctx, tx, activityID, true); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO consumed_message (consumer_group,message_key,consumed_at) VALUES ('cg_marketing',?,UTC_TIMESTAMP(3))`, e.EventID)
		if store.IsDuplicate(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if e.EventType == "order.paid" || e.EventType == "order.closed" {
			state := strings.TrimPrefix(e.EventType, "order.")
			if _, err := tx.ExecContext(ctx, `UPDATE marketing_order_result SET status=? WHERE trade_no=? AND status='pending'`, state, data.TradeNo); err != nil {
				return err
			}
			var existing string
			if err := tx.QueryRowContext(ctx, `SELECT status FROM marketing_order_result WHERE trade_no=? FOR UPDATE`, data.TradeNo).Scan(&existing); err != nil {
				return err
			}
			if existing != state {
				return errs.Conflict(existing)
			}
		}
		if activityID != 0 {
			if err := s.flashResult(ctx, tx, activityID, e.EventType, data); err != nil {
				return err
			}
		}
		switch e.EventType {
		case "order.paid":
			_, err = tx.ExecContext(ctx, `UPDATE user_coupon SET status='used',used_order_no=lock_trade_no,lock_expires_at=NULL,updated_at=UTC_TIMESTAMP(3) WHERE lock_trade_no=? AND status='locked'`, data.TradeNo)
		case "order.closed":
			_, err = tx.ExecContext(ctx, `UPDATE user_coupon SET status=IF(expires_at>UTC_TIMESTAMP(3),'unused','expired'),lock_trade_no='',lock_expires_at=NULL,updated_at=UTC_TIMESTAMP(3) WHERE lock_trade_no=? AND status='locked'`, data.TradeNo)
		}
		return err
	})
	if err != nil {
		return err
	}
	if activityID != 0 {
		return s.Flash.ReleasePending(ctx, activityID)
	}
	return nil
}

func lockOrderResult(ctx context.Context, tx *sql.Tx, trade string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO marketing_order_result (trade_no,status) VALUES (?,'pending') ON DUPLICATE KEY UPDATE trade_no=VALUES(trade_no)`, trade)
	return err
}

func (s *Service) flashResult(ctx context.Context, tx *sql.Tx, id int64, event string, data orderEvent) error {
	var status, trade string
	var uid int64
	var qty int32
	if err := tx.QueryRowContext(ctx, `SELECT status,trade_no,user_id,qty FROM flash_reservation WHERE reservation_id=? FOR UPDATE`, data.ReservationID).Scan(&status, &trade, &uid, &qty); err != nil {
		return err
	}
	if trade != "" && data.TradeNo != "" && trade != data.TradeNo {
		return errs.IdempotencyReused
	}
	target := ""
	switch event {
	case "flashsale.created":
		if status == "created" || status == "paid" || status == "closed" {
			return nil
		}
		if status != "queued" {
			return errs.Conflict(status)
		}
		target = "created"
		var terminal string
		err := tx.QueryRowContext(ctx, `SELECT status FROM marketing_order_result WHERE trade_no=?`, data.TradeNo).Scan(&terminal)
		if err == nil {
			if terminal != "pending" {
				target = terminal
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	case "flashsale.failed":
		if status == "failed" {
			return nil
		}
		if status != "queued" {
			return errs.Conflict(status)
		}
		target = "failed"
	case "order.paid":
		if status == "paid" {
			return nil
		}
		if status != "queued" && status != "created" {
			return errs.Conflict(status)
		}
		target = "paid"
	case "order.closed":
		if status == "closed" {
			return nil
		}
		if status != "queued" && status != "created" {
			return errs.Conflict(status)
		}
		target = "closed"
	}
	release := target == "failed" || target == "closed"
	if _, err := tx.ExecContext(ctx, `UPDATE flash_reservation SET status=?,trade_no=IF(?='',trade_no,?),reason=?,release_pending=? WHERE reservation_id=?`, target, data.TradeNo, data.TradeNo, data.Reason, release, data.ReservationID); err != nil {
		return err
	}
	if release {
		if _, err := tx.ExecContext(ctx, `UPDATE flash_activity_sku SET reserved=reserved-? WHERE id=?`, qty, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE flash_buyer SET qty=qty-? WHERE act_sku_id=? AND user_id=?`, qty, id, uid); err != nil {
			return err
		}
	}
	return nil
}
