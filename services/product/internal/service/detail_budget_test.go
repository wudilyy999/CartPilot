package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/redis/go-redis/v9"
)

// 未实现的 Redis 命令会使测试失败，包括未持锁时写入共享正文。
type busyDetailRedis struct {
	redis.Cmdable
	attempts atomic.Int32
}

func (*busyDetailRedis) Get(context.Context, string) *redis.StringCmd {
	return redis.NewStringResult("", redis.Nil)
}
func (r *busyDetailRedis) SetNX(context.Context, string, any, time.Duration) *redis.BoolCmd {
	r.attempts.Add(1)
	return redis.NewBoolResult(false, nil)
}

type detailConnector struct {
	driver.Connector
	queries *atomic.Int32
}

func (c detailConnector) Connect(context.Context) (driver.Conn, error) {
	return detailConn{queries: c.queries}, nil
}

type detailConn struct {
	driver.Conn
	queries *atomic.Int32
}

func (detailConn) Close() error { return nil }
func (c detailConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(q, "FROM spu_detail"):
		if c.queries != nil {
			c.queries.Add(1)
		}
		return &detailRows{cols: []string{"images", "description", "highlights", "attributes", "spec_dims"}, record: []driver.Value{"[]", "主库商品", "[]", "[]", "[]"}}, nil
	case strings.Contains(q, "FROM sku"):
		return &detailRows{cols: []string{"id", "spec", "price_cents", "original_price_cents", "available"}}, nil
	default:
		return nil, errors.New("意外查询 " + q)
	}
}

type detailRows struct {
	cols   []string
	record []driver.Value
}

func (r *detailRows) Columns() []string { return r.cols }
func (*detailRows) Close() error        { return nil }
func (r *detailRows) Next(dest []driver.Value) error {
	if r.record == nil {
		return io.EOF
	}
	copy(dest, r.record)
	r.record = nil
	return nil
}

func TestDetailContendedLockLeavesDatabaseBudget(t *testing.T) {
	for _, limit := range []time.Duration{2 * time.Second, 180 * time.Millisecond} {
		t.Run(limit.String(), func(t *testing.T) {
			db := sql.OpenDB(detailConnector{})
			defer db.Close()
			cache := &busyDetailRedis{}
			s := New(db, cache, "test:", nil)
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			start := time.Now()
			got, err := s.cachedBody(ctx, 100, "v1")
			if err != nil {
				t.Fatal(err)
			}
			if got.Description != "主库商品" || cache.attempts.Load() < 2 || time.Since(start) > 500*time.Millisecond {
				t.Fatalf("正文 %q，等锁 %d 次，用时 %s", got.Description, cache.attempts.Load(), time.Since(start))
			}
			attempts := cache.attempts.Load()
			if _, err := s.cachedBody(ctx, 100, "v1"); err != nil || cache.attempts.Load() != attempts {
				t.Fatal("本地缓存没有回填", err)
			}
		})
	}
}

type blockedDetailRedis struct {
	busyDetailRedis
	started chan struct{}
	resume  chan struct{}
}

func (r *blockedDetailRedis) Get(context.Context, string) *redis.StringCmd {
	close(r.started)
	<-r.resume // 模拟正在读套接字，已设置的读截止时间无法被新等待者缩短。
	return redis.NewStringResult("", redis.Nil)
}

func TestDetailLateShortCallerTriggersSharedOrigin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var queries atomic.Int32
		db := sql.OpenDB(detailConnector{queries: &queries})
		defer db.Close()
		cache := &blockedDetailRedis{started: make(chan struct{}), resume: make(chan struct{})}
		s := New(db, cache, "mixed:", nil)
		long, cancelLong := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancelLong()
		result := make(chan error, 2)
		read := func(ctx context.Context) {
			body, err := s.cachedBody(ctx, 17, "v2")
			if err == nil && body.Description != "主库商品" {
				err = errors.New("正文不符")
			}
			result <- err
		}
		go read(long)
		<-cache.started
		short, cancelShort := context.WithTimeout(t.Context(), 80*time.Millisecond)
		defer cancelShort()
		go read(short)
		for range 2 {
			if err := <-result; err != nil {
				t.Error(err)
			}
		}
		if short.Err() != nil || queries.Load() != 1 {
			t.Errorf("短请求状态 %v，正文查询 %d", short.Err(), queries.Load())
		}
		close(cache.resume)
		synctest.Wait()
		if queries.Load() != 1 || cache.attempts.Load() != 0 {
			t.Errorf("迟到的 Redis 结果重复抢锁或读库")
		}
	})
}
