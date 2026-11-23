package ratelimit

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/redis/go-redis/v9"
)

func TestTokenBucketBurstThenRefill(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	l := New(rdb, prefix)
	ctx := context.Background()
	// 同一个 Redis 事务内连续执行六次，容器调度延迟不能给第五和第六次之间额外补充令牌。
	if err := tokenBucket.Load(ctx, rdb).Err(); err != nil {
		t.Fatal(err)
	}
	var calls []*redis.Cmd
	_, err := rdb.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		for range 6 {
			calls = append(calls, tokenBucket.EvalSha(ctx, pipe, []string{prefix + "rl:tb:order:u1"}, 10, 5, 1))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		values, err := calls[i].Int64Slice()
		if err != nil || values[0] != 1 {
			t.Fatalf("request %d = %v, %v", i, values, err)
		}
	}
	excess, err := calls[5].Int64Slice()
	if err != nil || excess[0] != 0 || excess[2] <= 0 || excess[2] > 100 {
		t.Fatalf("over burst = %v, %v", excess, err)
	}
	retryAfter := time.Duration(excess[2]) * time.Millisecond
	if d, _ := l.TokenBucket(ctx, "order:u2", 10, 5); !d.Allowed {
		t.Fatal("other user throttled")
	}
	time.Sleep(retryAfter + 20*time.Millisecond)
	if d, _ := l.TokenBucket(ctx, "order:u1", 10, 5); !d.Allowed {
		t.Fatalf("not refilled: %+v", d)
	}
}

func TestTokenBucketConcurrentAdmitsBurst(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	l := New(rdb, prefix)
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			d, err := l.TokenBucket(context.Background(), "hot", 0.001, 20)
			if err != nil {
				t.Error(err)
			}
			if d.Allowed {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if allowed.Load() != 20 {
		t.Fatalf("allowed = %d, want 20", allowed.Load())
	}
}

func TestSlidingWindow(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	l := New(rdb, prefix)
	ctx := context.Background()
	window := 300 * time.Millisecond
	for i := range 3 {
		d, err := l.SlidingWindow(ctx, "login:1.2.3.4", window, 3)
		if err != nil || !d.Allowed || d.Remaining != int64(2-i) {
			t.Fatalf("request %d = %+v, %v", i, d, err)
		}
	}
	d, _ := l.SlidingWindow(ctx, "login:1.2.3.4", window, 3)
	if d.Allowed || d.RetryAfter <= 0 || d.RetryAfter > window {
		t.Fatalf("4th = %+v", d)
	}
	time.Sleep(d.RetryAfter + 20*time.Millisecond)
	if d, _ := l.SlidingWindow(ctx, "login:1.2.3.4", window, 3); !d.Allowed {
		t.Fatalf("after window = %+v", d)
	}
}
