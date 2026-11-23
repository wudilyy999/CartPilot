package lock

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestMutualExclusionAndOwnerOnlyRelease(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	ctx := context.Background()
	key := prefix + "lock:spu:1"
	a, err := TryAcquire(ctx, rdb, key, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryAcquire(ctx, rdb, key, time.Second); !errors.Is(err, ErrNotAcquired) {
		t.Fatalf("second acquire err = %v", err)
	}
	if err := a.Release(ctx); err != nil {
		t.Fatal(err)
	}
	b, err := TryAcquire(ctx, rdb, key, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Release(ctx); err != nil {
		t.Fatalf("second release of a must be a no-op, got %v", err)
	}
	if rdb.Get(ctx, key).Val() != b.token {
		t.Fatal("a released b's lock")
	}
	if err := b.Release(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestWatchdogDetectsUnreachableRedis(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	ctx := context.Background()
	l, err := TryAcquire(ctx, rdb, prefix+"lock:down", 300*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	rdb.Close()
	select {
	case <-l.Lost:
	case <-time.After(2 * time.Second):
		t.Fatal("loss not detected while redis unreachable")
	}
}

func TestWatchdogExtendsAndDetectsLoss(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	ctx := context.Background()
	key := prefix + "lock:wd"
	l, err := TryAcquire(ctx, rdb, key, 300*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(700 * time.Millisecond)
	if rdb.Get(ctx, key).Val() != l.token {
		t.Fatal("lock expired despite watchdog")
	}
	rdb.Set(ctx, key, "intruder", time.Second)
	select {
	case <-l.Lost:
	case <-time.After(time.Second):
		t.Fatal("loss not detected")
	}
	if err := l.Release(ctx); !errors.Is(err, ErrNotAcquired) {
		t.Fatalf("release after loss err = %v", err)
	}
	if rdb.Get(ctx, key).Val() != "intruder" {
		t.Fatal("released someone else's lock")
	}
}
