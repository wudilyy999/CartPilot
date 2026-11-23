package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/redis/go-redis/v9"
)

const flashTransferTxSize = 16

// TransferFlash 先认领未确认消息再读新消息；数据库提交预约与 outbox 后才 ACK。
// 认领允许重复处理，活动行锁及预约主键保证多转运器不重复占用配额或发送事件。
func (f *Flash) TransferFlash(ctx context.Context, id int64, consumer string, batch int64) (int, error) {
	if id <= 0 || consumer == "" || len(consumer) > 64 || batch < 1 || batch > 100 {
		return 0, errs.Invalid("转运批次参数不合法")
	}
	stream := f.keys(id)[5]
	messages, _, err := f.rdb.XAutoClaim(ctx, &redis.XAutoClaimArgs{Stream: stream, Group: "marketing", Consumer: consumer, MinIdle: 0, Start: "0-0", Count: batch}).Result()
	if err != nil {
		return 0, err
	}
	if len(messages) == 0 {
		streams, err := f.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{Group: "marketing", Consumer: consumer, Streams: []string{stream, ">"}, Count: batch, Block: -1}).Result()
		if errors.Is(err, redis.Nil) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		for _, s := range streams {
			messages = append(messages, s.Messages...)
		}
	}
	for offset := 0; offset < len(messages); offset += flashTransferTxSize {
		chunk := messages[offset:min(offset+flashTransferTxSize, len(messages))]
		payloads := make([]flashPayload, 0, len(chunk))
		ackIDs := make([]string, 0, len(chunk))
		for _, m := range chunk {
			raw, ok := m.Values["p"].(string)
			if !ok {
				return offset, errors.Join(fmt.Errorf("marketing: 预约流缺少有效快照: %s", m.ID), f.freezeStream(ctx, id, "STREAM_INVALID"))
			}
			var p flashPayload
			if err := json.Unmarshal([]byte(raw), &p); err != nil {
				return offset, errors.Join(fmt.Errorf("marketing: 预约流快照 %s: %w", m.ID, err), f.freezeStream(ctx, id, "STREAM_INVALID"))
			}
			if p.ActivitySKUID != id || p.ReservationID != m.Values["rid"] || !validToken(p.ReservationID) || p.UserID <= 0 || p.AddressID <= 0 || p.Qty <= 0 || p.StockSource != "flash" || p.PaymentTimeoutSeconds != 300 {
				return offset, errors.Join(fmt.Errorf("marketing: 预约流 %s: %w", m.ID, errs.Invalid("预约流快照不合法")), f.freezeStream(ctx, id, "STREAM_INVALID"))
			}
			payloads = append(payloads, p)
			ackIDs = append(ackIDs, m.ID)
		}
		// 原始预约与 Stream 同一 Lua 写入。批量核对原始快照，避免异常流产生错误建单。
		rids := make([]string, len(payloads))
		for i, p := range payloads {
			rids[i] = p.ReservationID
		}
		records, err := f.rdb.HMGet(ctx, f.keys(id)[3], rids...).Result()
		if err != nil {
			return offset, err
		}
		for i, record := range records {
			if record != chunk[i].Values["p"] {
				return offset, errors.Join(fmt.Errorf("marketing: 预约流与原始记录不一致: %s", ackIDs[i]), f.freezeStream(ctx, id, "STREAM_INVALID"))
			}
		}
		if err := f.persistReservations(ctx, id, payloads); err != nil {
			if errs.Is(err, errs.Invalid("")) || errs.Is(err, errs.IdempotencyReused) {
				return offset, errors.Join(fmt.Errorf("marketing: 预约流批次 %v: %w", ackIDs, err), f.freezeStream(ctx, id, "STREAM_INVALID"))
			}
			return offset, err
		}
		if err := f.rdb.XAck(ctx, stream, "marketing", ackIDs...).Err(); err != nil {
			return offset, err
		}
	}
	if err := f.ReleasePending(ctx, id); err != nil {
		return len(messages), err
	}
	return len(messages), nil
}

func (f *Flash) persistReservations(ctx context.Context, id int64, payloads []flashPayload) error {
	return store.Tx(ctx, f.db, func(tx *sql.Tx) error {
		v, _, _, err := f.activity(ctx, tx, id, true)
		if err != nil {
			return err
		}
		// 活动行锁保护预约、活动配额及买家计数；在事务内累计，最后统一写回。
		reserved := v.Reserved
		boughtByUser := make(map[int64]int32, len(payloads))
		for _, p := range payloads {
			if v.Input.SkuId != p.SKUID || v.Input.ShopId != p.ShopID || v.Input.FlashPriceCents != p.PriceCents {
				return errs.Invalid("预约商品快照不一致")
			}
			var activityID, uid, addr int64
			var qty int32
			err := tx.QueryRowContext(ctx, `SELECT act_sku_id,user_id,address_id,qty FROM flash_reservation WHERE reservation_id=?`, p.ReservationID).Scan(&activityID, &uid, &addr, &qty)
			if err == nil {
				if activityID != id || uid != p.UserID || addr != p.AddressID || qty != p.Qty {
					return errs.IdempotencyReused
				}
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			bought, seen := boughtByUser[p.UserID]
			if !seen {
				err := tx.QueryRowContext(ctx, `SELECT qty FROM flash_buyer WHERE act_sku_id=? AND user_id=?`, id, p.UserID).Scan(&bought)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				boughtByUser[p.UserID] = bought
			}
			status, reason := "queued", ""
			if int64(reserved)+int64(p.Qty) > int64(v.Input.Total)-safety(v.Input.Total) {
				status, reason = "failed", "STOCK_GATE"
			}
			if int64(bought)+int64(p.Qty) > int64(v.Input.PerUserLimit) {
				status, reason = "failed", "LIMIT_GATE"
			}
			if v.Status == "ended" || v.Status == "returning" {
				status, reason = "failed", "SESSION_CLOSED"
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO flash_reservation (reservation_id,act_sku_id,user_id,address_id,qty,status,reason,release_pending) VALUES (?,?,?,?,?,?,?,?)`, p.ReservationID, id, p.UserID, p.AddressID, p.Qty, status, reason, status == "failed"); err != nil {
				return err
			}
			if status == "failed" {
				continue
			}
			reserved += p.Qty
			boughtByUser[p.UserID] = bought + p.Qty
			if _, err := f.events.Add(ctx, tx, outbox.Event{Topic: "vc_flash", Tag: "reserved", Type: "flashsale.reserved", Data: p}); err != nil {
				return err
			}
		}
		if reserved != v.Reserved {
			if _, err := tx.ExecContext(ctx, `UPDATE flash_activity_sku SET reserved=reserved+? WHERE id=?`, reserved-v.Reserved, id); err != nil {
				return err
			}
		}
		for uid, bought := range boughtByUser {
			if _, err := tx.ExecContext(ctx, `INSERT INTO flash_buyer (act_sku_id,user_id,qty) VALUES (?,?,?) ON DUPLICATE KEY UPDATE qty=VALUES(qty)`, id, uid, bought); err != nil {
				return err
			}
		}
		return nil
	})
}
