package leader

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// 需要本地编排中的 etcd：VC_TEST_ETCD_ENDPOINT=127.0.0.1:2379 go test ./pkg/leader
func client(t *testing.T) *clientv3.Client {
	t.Helper()
	ep := os.Getenv("VC_TEST_ETCD_ENDPOINT")
	if ep == "" {
		t.Skip("未设置 VC_TEST_ETCD_ENDPOINT")
	}
	cli, err := clientv3.New(clientv3.Config{Endpoints: []string{ep}, DialTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	return cli
}

// 三个实例竞选同一任务：任一时刻只有一个在执行；领导者停机后其余实例接任。
func TestSingleLeaderAndFailover(t *testing.T) {
	cli := client(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	name := "test-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	var running, overlap atomic.Int32
	runs := make([]atomic.Int32, 3)
	revisions := make([]atomic.Int64, 3)
	cancels := make([]context.CancelFunc, 3)
	var group sync.WaitGroup
	for i := range 3 {
		ctx, cancel := context.WithCancel(context.Background())
		cancels[i] = cancel
		group.Go(func() {
			Run(ctx, cli, name, 20*time.Millisecond, log, func(leadCtx context.Context) error {
				revisions[i].Store(Revision(leadCtx))
				if running.Add(1) > 1 {
					overlap.Add(1)
				}
				runs[i].Add(1)
				time.Sleep(5 * time.Millisecond)
				running.Add(-1)
				return nil
			})
		})
	}
	first := waitLeader(t, runs, -1)
	cancels[first]()
	second := waitLeader(t, runs, first)
	for i := range cancels {
		cancels[i]()
	}
	group.Wait()
	if overlap.Load() > 0 {
		t.Fatalf("出现 %d 次多实例同时执行", overlap.Load())
	}
	if revisions[first].Load() <= 0 || revisions[second].Load() <= revisions[first].Load() {
		t.Fatalf("领导修订号未递增: %d, %d", revisions[first].Load(), revisions[second].Load())
	}
	if second == first {
		t.Fatal("领导者停机后未换人")
	}
}

// waitLeader 等到除 skip 外某个实例开始执行，返回其下标。
func waitLeader(t *testing.T, runs []atomic.Int32, skip int) int {
	t.Helper()
	before := make([]int32, len(runs))
	for i := range runs {
		before[i] = runs[i].Load()
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		for i := range runs {
			if i != skip && runs[i].Load() > before[i]+2 {
				return i
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("15 秒内没有实例当选")
	return -1
}

// etcd 不可达时建立会话会一直等待连接：停机取消 ctx 后 Run 必须及时返回，不依赖关闭客户端。
func TestRunReturnsOnCancelWhenEtcdUnreachable(t *testing.T) {
	cli, err := clientv3.New(clientv3.Config{Endpoints: []string{"127.0.0.1:1"}, DialTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, cli, "unreachable", time.Second, log, func(context.Context) error { return nil })
	}()
	time.Sleep(300 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 取消 3 秒后 Run 仍未返回")
	}
}
