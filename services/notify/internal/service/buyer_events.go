package service

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/pkg/buyerevents"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// EnableBuyerEvents 在进程启动时启用，与 Redis 投递循环同时安装。
func (s *Service) EnableBuyerEvents() { s.buyerEvents = true }

func (s *Service) PublishBuyerEvents(ctx context.Context, rdb redis.Cmdable, prefix string) error {
	return store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id,buyer_id,event_type FROM buyer_event_outbox ORDER BY id LIMIT 100 FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return err
		}
		type pending struct {
			id, uid int64
			typ     string
		}
		var events []pending
		for rows.Next() {
			var e pending
			if err := rows.Scan(&e.id, &e.uid, &e.typ); err != nil {
				return errors.Join(err, rows.Close())
			}
			events = append(events, e)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, e := range events {
			if err := buyerevents.Publish(ctx, rdb, prefix, e.uid, "notify:"+strconv.FormatInt(e.id, 10), e.typ); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM buyer_event_outbox WHERE id=?`, e.id); err != nil {
				return err
			}
		}
		return nil
	})
}
