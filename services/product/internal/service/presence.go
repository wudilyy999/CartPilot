package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const presenceEpochSQL = "SELECT HEX(stamp) FROM product_presence_epoch WHERE id=1"

var probePresence = redis.NewScript(`if redis.call('EXISTS',KEYS[1])==0 or redis.call('BF.EXISTS',KEYS[1],ARGV[1])==1 then return '' end
return redis.call('GET',KEYS[2]) or ''`)
var publishPresence = redis.NewScript(`redis.call('RENAME',KEYS[1],KEYS[2]);redis.call('SET',KEYS[3],ARGV[1],'EX',86400);return 1`)

// Bloom 命中、尚未就绪或版本过期都执行常规查询。只有数据库仍处于同一目录版本时才直接判空。
// 同时到达的陌生编号共用一次常量大小的版本查询，新商品提交后不能被旧快照遮挡。
func (s *Service) excludedByPresence(ctx context.Context, id int64) (bool, error) {
	if s.rdb == nil {
		return false, nil
	}
	key := s.prefix + "{product-presence}:ids"
	cache, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	stamp, err := probePresence.Run(cache, s.rdb, []string{key, key + ":epoch"}, id).Text()
	cancel()
	if err != nil {
		observe.CacheReads.WithLabelValues("product_presence", "unavailable").Inc()
		return false, nil
	}
	if stamp == "" {
		return false, nil
	}
	ready := s.productReads.DoChan("presence:epoch", func() (any, error) {
		read, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		var current string
		err := s.db.QueryRowContext(read, presenceEpochSQL).Scan(&current)
		return current, err
	})
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case result := <-ready:
		if result.Err != nil {
			return false, result.Err
		}
		excluded := result.Val.(string) == stamp
		if excluded {
			observe.CacheReads.WithLabelValues("product_presence", "excluded").Inc()
		}
		return excluded, nil
	}
}

// 在同一可重复读快照中取得版本和编号，完成后原子切换。中途退出仅留下自动到期的临时键。
func (s *Service) RefreshPresence(ctx context.Context) (err error) {
	key := s.prefix + "{product-presence}:ids"
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() {
		if rb := tx.Rollback(); rb != nil && !errors.Is(rb, sql.ErrTxDone) {
			err = errors.Join(err, rb)
		}
	}()
	var stamp string
	if err := tx.QueryRowContext(ctx, presenceEpochSQL).Scan(&stamp); err != nil {
		return err
	}
	epoch, err := s.rdb.Get(ctx, key+":epoch").Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return err
	}
	if epoch == stamp {
		ttl, err := s.rdb.TTL(ctx, key).Result()
		if err != nil {
			return err
		}
		if ttl > time.Minute {
			return tx.Commit()
		}
	}
	scratch := key + ":" + uuid.NewString()
	_, err = s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.BFReserve(ctx, scratch, .001, 20000)
		p.Expire(ctx, scratch, 24*time.Hour)
		return nil
	})
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id FROM spu ORDER BY id")
	if err != nil {
		return err
	}
	defer rows.Close()
	ids := make([]any, 0, 1024)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
		if len(ids) == cap(ids) {
			if err := s.rdb.BFMAdd(ctx, scratch, ids...).Err(); err != nil {
				return err
			}
			ids = ids[:0]
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if len(ids) > 0 {
		if err := s.rdb.BFMAdd(ctx, scratch, ids...).Err(); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return publishPresence.Run(ctx, s.rdb, []string{scratch, key, key + ":epoch"}, stamp).Err()
}
