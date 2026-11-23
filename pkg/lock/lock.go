// Package lock 是 Redis 互斥锁（docs/platform/09 §14 lock:{res}）：
// 值为随机令牌，只有持有者能释放（Lua 比较后删除）；持有期间由看门狗协程定期续期。
// 这是“尽力而为”的互斥，用于缓存回源等防击穿场景；正确性必须另由数据库条件更新或唯一索引保证。
package lock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

var ErrNotAcquired = errors.New("lock: 未获得锁")

var (
	release = redis.NewScript(`if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end return 0`)
	extend  = redis.NewScript(`if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('PEXPIRE', KEYS[1], ARGV[2]) end return 0`)
)

type Lock struct {
	rdb   redis.Cmdable
	key   string
	token string
	ttl   time.Duration
	// Lost 在续期发现锁已不属于自己时关闭，持有者应尽快放弃临界区。
	Lost <-chan struct{}
	lost chan struct{}
	stop context.CancelFunc
	done chan struct{}
	once sync.Once
}

// TryAcquire 立即尝试获取 key 的锁，失败返回 ErrNotAcquired。获取成功后每 ttl/3 续期一次。
func TryAcquire(ctx context.Context, rdb redis.Cmdable, key string, ttl time.Duration) (*Lock, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(b)
	ok, err := rdb.SetNX(ctx, key, token, ttl).Result()
	if err != nil {
		return nil, fmt.Errorf("lock: 获取 %s: %w", key, err)
	}
	if !ok {
		return nil, ErrNotAcquired
	}
	wctx, stop := context.WithCancel(context.WithoutCancel(ctx))
	l := &Lock{rdb: rdb, key: key, token: token, ttl: ttl, lost: make(chan struct{}), stop: stop, done: make(chan struct{})}
	l.Lost = l.lost
	go l.watchdog(wctx)
	return l, nil
}

func (l *Lock) watchdog(ctx context.Context) {
	defer close(l.done)
	t := time.NewTicker(l.ttl / 3)
	defer t.Stop()
	lastOK := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := extend.Run(ctx, l.rdb, []string{l.key}, l.token, l.ttl.Milliseconds()).Int()
			if ctx.Err() != nil {
				return
			}
			// 续期确认锁已不属于自己，或续期持续失败到锁必然已过期，都宣告丢失；
			// 偶发失败时锁可能仍在，下一周期再试。
			if err == nil && n == 1 {
				lastOK = time.Now()
				continue
			}
			if err == nil || time.Since(lastOK) >= l.ttl {
				close(l.lost)
				return
			}
		}
	}
}

// Release 停止续期并释放锁；锁已过期或被他人持有时返回 ErrNotAcquired。
func (l *Lock) Release(ctx context.Context) error {
	var err error
	l.once.Do(func() {
		l.stop()
		<-l.done
		var n int
		n, err = release.Run(ctx, l.rdb, []string{l.key}, l.token).Int()
		if err == nil && n == 0 {
			err = ErrNotAcquired
		}
	})
	return err
}
