package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// HandleEvent 供 cg_payment 消费 order.closed：同一事务内写关单标记、关闭仍在支付中的支付单，
// 并把关单时已成功的支付单记为关单后到账（待退款）。之后到达的回调与发起支付都会看到关单标记。
func (s *Service) HandleEvent(ctx context.Context, event mq.Envelope) error {
	if event.EventType != "order.closed" {
		return fmt.Errorf("%w: 不支持的支付事件 %s", mq.ErrPermanent, event.EventType)
	}
	var data struct {
		TradeNo string `json:"trade_no"`
	}
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return fmt.Errorf("%w: 关单事件载荷: %v", mq.ErrPermanent, err)
	}
	if data.TradeNo == "" || len(data.TradeNo) > 32 {
		return fmt.Errorf("%w: 关单事件缺少有效交易号", mq.ErrPermanent)
	}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := lockTradePayment(ctx, tx, data.TradeNo); err != nil {
			return err
		}
		if err := recordTradeClosed(ctx, tx, data.TradeNo); err != nil {
			return err
		}
		// 已到账但交易已关闭：记关单后到账等待退款；late_credit 置位后重复消息不再重复记录。
		rows, err := tx.QueryContext(ctx, `SELECT payment_no FROM payment WHERE trade_no=? AND status='succeeded' AND late_credit=0 FOR UPDATE`, data.TradeNo)
		if err != nil {
			return err
		}
		var paid []string
		for rows.Next() {
			var no string
			if err := rows.Scan(&no); err != nil {
				rows.Close()
				return err
			}
			paid = append(paid, no)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, no := range paid {
			if err := s.anomaly(ctx, tx, no, "late_credit", "关单时已到账，待退款"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("payment: 处理关单: %w", err)
	}
	return nil
}
