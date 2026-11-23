package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/sharding"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

func (s *Service) scheduleAutoReceipt(ctx context.Context, raw json.RawMessage) error {
	var event struct {
		OrderNo     string `json:"order_no"`
		Carrier     string `json:"carrier"`
		WaybillNo   string `json:"waybill_no"`
		EventTimeMS int64  `json:"event_time_ms"`
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		return fmt.Errorf("%w: 签收事件载荷: %w", mq.ErrPermanent, err)
	}
	at := time.UnixMilli(event.EventTimeMS).UTC()
	shard, err := s.shardByNo(event.OrderNo)
	if err != nil || event.Carrier == "" || !shipWaybill.MatchString(event.WaybillNo) ||
		event.EventTimeMS <= 0 || at.After(time.Now().Add(5*time.Minute)) {
		return fmt.Errorf("%w: 签收事件缺少有效订单、运单或时间", mq.ErrPermanent)
	}
	return store.Tx(ctx, shard.DB, func(tx *sql.Tx) error {
		var status, carrier, waybill string
		var scheduled sql.NullTime
		err := tx.QueryRowContext(ctx, shard.SQL(`SELECT o.status, o.auto_confirm_at, m.carrier, m.waybill_no
FROM {shop_order} o JOIN merchant_shipment m ON m.order_no=o.order_no AND m.shop_id=o.shop_id
WHERE o.order_no=? FOR UPDATE`, "shop_order"), event.OrderNo).Scan(&status, &scheduled, &carrier, &waybill)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: 签收事件缺少订单的发货记录", mq.ErrPermanent)
		}
		if err != nil {
			return err
		}
		if carrier != event.Carrier || waybill != event.WaybillNo {
			return fmt.Errorf("%w: 签收事件与订单运单不匹配", mq.ErrPermanent)
		}
		if status != statusShipped || scheduled.Valid {
			return nil
		}
		_, err = tx.ExecContext(ctx, shard.SQL(`UPDATE {shop_order} SET auto_confirm_at=? WHERE order_no=?`, "shop_order"),
			at.Add(7*24*time.Hour), event.OrderNo)
		return err
	})
}

// ConfirmDueReceipts 每个分片处理一批到期订单，失败的单留待下轮，进行中售后顺延一小时。
func (s *Service) ConfirmDueReceipts(ctx context.Context, limit int) (int, error) {
	completed := 0
	var failures []error
	for _, shard := range s.router.All() {
		rows, err := shard.DB.QueryContext(ctx, shard.SQL(`SELECT order_no FROM {shop_order}
WHERE status='shipped' AND auto_confirm_at<=UTC_TIMESTAMP(3) ORDER BY auto_confirm_at, order_no LIMIT ?`, "shop_order"), limit)
		if err != nil {
			return completed, errors.Join(append(failures, err)...)
		}
		var due []string
		for rows.Next() {
			var no string
			if err := rows.Scan(&no); err != nil {
				return completed, errors.Join(append(failures, err, rows.Close())...)
			}
			due = append(due, no)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return completed, errors.Join(append(failures, err)...)
		}
		for _, no := range due {
			confirmed, err := s.confirmDueReceipt(ctx, shard, no)
			if err != nil {
				failures = append(failures, fmt.Errorf("自动确认订单 %s: %w", no, err))
			} else if confirmed {
				completed++
			}
		}
	}
	return completed, errors.Join(failures...)
}

func (s *Service) confirmDueReceipt(ctx context.Context, shard sharding.Shard, no string) (bool, error) {
	if err := s.crossService.Acquire(ctx, 1); err != nil {
		return false, err
	}
	defer s.crossService.Release(1)
	completed := false
	err := store.Tx(ctx, shard.DB, func(tx *sql.Tx) error {
		var buyer int64
		var active int
		err := tx.QueryRowContext(ctx, shard.SQL(`SELECT buyer_id, aftersale_active FROM {shop_order}
WHERE order_no=? AND status='shipped' AND auto_confirm_at<=UTC_TIMESTAMP(3) FOR UPDATE`, "shop_order"), no).Scan(&buyer, &active)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // 已手动或自动确认，或由另一个执行者顺延。
		}
		if err != nil {
			return err
		}
		blocked := active > 0
		if !blocked {
			// 售后投影可能尚未收到 opened。持有订单行锁时向售后服务复核全部类型。
			blocked, err = s.hasActiveOrderAftersale(ctx, tx, shard, no, buyer, false)
			if err != nil {
				return err
			}
		}
		if blocked {
			_, err := tx.ExecContext(ctx, shard.SQL(`UPDATE {shop_order} SET auto_confirm_at=UTC_TIMESTAMP(3)+INTERVAL 1 HOUR WHERE order_no=?`, "shop_order"), no)
			return err
		}
		if _, err := tx.ExecContext(ctx, shard.SQL(`UPDATE {shop_order}
SET status='completed', completed_at=UTC_TIMESTAMP(3), auto_confirm_at=NULL WHERE order_no=?`, "shop_order"), no); err != nil {
			return err
		}
		completed = true
		return s.recordOrderTransition(ctx, tx, shard, no, buyer, statusShipped, statusDone, "system", "completed")
	})
	return completed && err == nil, err
}
