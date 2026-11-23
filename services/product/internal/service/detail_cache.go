package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/lock"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/redis/go-redis/v9"
)

// 仅缓存与规格或详情正文一起提交版本的公开数据。上架、店铺冻结、评分及收藏每次单独核对。
type detailBody struct {
	Images      []string
	Description string
	Highlights  []*product.Highlight
	Attributes  []*product.Attr
	SpecDims    []*product.SpecDim
	Skus        []*product.Sku
}
type detailEntry struct {
	id    int64
	key   string
	data  []byte
	until time.Time
}

func (s *Service) cachedBody(ctx context.Context, id int64, stamp string) (*detailBody, error) {
	if s.rdb == nil || stamp == "" {
		return s.loadBody(ctx, id)
	}
	key := fmt.Sprintf("%sproduct:detail:v1:%d:%s", s.prefix, id, stamp)
	slot := &s.detailSlots[uint64(id)%uint64(len(s.detailSlots))]
	entry := slot.Load()
	if entry != nil && entry.key == key && time.Now().Before(entry.until) {
		observe.CacheReads.WithLabelValues("product_detail", "local_hit").Inc()
		return decodeDetail(entry.data)
	}
	read := s.joinDetailRead(ctx, id, key)
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline) / 2; remaining < 200*time.Millisecond {
			timer := time.AfterFunc(remaining, read.startOrigin)
			defer timer.Stop()
		}
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-read.done:
		if read.err != nil {
			return nil, read.err
		}
		return decodeDetail(read.data)
	}
}

type detailRead struct {
	done        chan struct{}
	startOrigin func()
	data        []byte
	err         error
}

// 同版本只读一次主库。每个等候者均可提前触发回源，包括在 Redis I/O 进行中才加入的短请求。
func (s *Service) joinDetailRead(ctx context.Context, id int64, key string) *detailRead {
	s.detailMu.Lock()
	defer s.detailMu.Unlock()
	if read := s.detailReads[key]; read != nil {
		return read
	}

	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	wait, stopWait := context.WithTimeout(work, 200*time.Millisecond)
	read := &detailRead{done: make(chan struct{})}
	var complete sync.Once
	finish := func(data []byte, err error) {
		complete.Do(func() {
			if err == nil && len(data) <= 128<<10 {
				slot := &s.detailSlots[uint64(id)%uint64(len(s.detailSlots))]
				slot.Store(&detailEntry{id: id, key: key, data: data, until: time.Now().Add(30 * time.Second)})
			}
			read.data, read.err = data, err
			close(read.done)
		})
	}
	origin := sync.OnceValues(func() ([]byte, error) {
		select {
		case s.bodyLoads <- struct{}{}:
		case <-work.Done():
			return nil, work.Err()
		}
		defer func() { <-s.bodyLoads }()
		observe.CacheReads.WithLabelValues("product_detail", "miss").Inc()
		body, err := s.loadBody(work, id)
		if err != nil {
			return nil, err
		}
		return json.Marshal(body)
	})
	read.startOrigin = sync.OnceFunc(func() {
		select {
		case <-read.done:
			return
		default:
		}
		stopWait()
		go func() { finish(origin()) }()
	})
	s.detailReads[key] = read
	go func() {
		defer cancel()
		defer stopWait()
		data, err := s.readThroughDetail(work, wait, key, origin)
		s.detailMu.Lock()
		finish(data, err)
		delete(s.detailReads, key)
		s.detailMu.Unlock()
	}()
	return read
}

func decodeDetail(data []byte) (*detailBody, error) {
	var body detailBody
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, fmt.Errorf("product: 解析详情缓存: %w", err)
	}
	return &body, nil
}

func (s *Service) readThroughDetail(ctx, wait context.Context, key string, origin func() ([]byte, error)) ([]byte, error) {
	// 仅锁缓存回填；锁和 Redis 本身失效时仍由数据库决定正确结果。
	var data []byte
	var fillLock *lock.Lock
	for wait.Err() == nil {
		op, cancel := context.WithTimeout(wait, 80*time.Millisecond)
		raw, err := s.rdb.Get(op, key).Bytes()
		cancel()
		if err == nil {
			if _, decodeErr := decodeDetail(raw); decodeErr == nil {
				observe.CacheReads.WithLabelValues("product_detail", "redis_hit").Inc()
				data = raw
				break
			} else {
				slog.WarnContext(ctx, "商品缓存已损坏，从主库恢复", "err", decodeErr)
			}
		} else if !errors.Is(err, redis.Nil) {
			observe.CacheReads.WithLabelValues("product_detail", "unavailable").Inc()
			slog.WarnContext(ctx, "读取商品缓存失败，使用主库", "err", err)
			break
		}
		if fillLock != nil || wait.Err() != nil {
			break
		}
		op, cancel = context.WithTimeout(wait, 80*time.Millisecond)
		fillLock, err = lock.TryAcquire(op, s.rdb, key+":fill", 3*time.Second)
		cancel()
		if err == nil {
			defer func() {
				release, stop := context.WithTimeout(context.WithoutCancel(ctx), 80*time.Millisecond)
				defer stop()
				if err := fillLock.Release(release); err != nil {
					slog.WarnContext(ctx, "缓存回填锁释放失败", "err", err)
				}
			}()
			continue // 获取锁前可能已有其他实例完成回填。
		}
		if !errors.Is(err, lock.ErrNotAcquired) {
			slog.WarnContext(ctx, "回填锁暂不可用", "err", err)
			break
		}
		select {
		case <-wait.Done():
		case <-time.After(35 * time.Millisecond):
		}
	}
	if data == nil {
		var err error
		data, err = origin()
		if err != nil {
			return nil, err
		}
		if len(data) > 128<<10 {
			return data, nil
		}
		if fillLock != nil {
			ttl := 25*time.Minute + time.Duration(rand.Int64N(int64(10*time.Minute)))
			write, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
			err = s.rdb.Set(write, key, data, ttl).Err()
			cancel()
			if err != nil {
				slog.WarnContext(ctx, "商品缓存写入失败", "err", err)
			}
		}
	}
	return data, nil
}
