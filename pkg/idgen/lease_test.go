package idgen

import (
	"context"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func TestLeaseStopsOnConfirmedRevocation(t *testing.T) {
	lost := make(chan struct{})
	lease := &MachineLease{Lost: lost, done: make(chan struct{})}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	renewed := make(chan struct{}, 8)
	deadline := time.Now().Add(6 * time.Second)
	go lease.keepAlive(ctx, func(context.Context, clientv3.LeaseID) (*clientv3.LeaseKeepAliveResponse, error) {
		renewed <- struct{}{}
		return nil, rpctypes.ErrLeaseNotFound
	}, 1, deadline, lost)
	select {
	case <-renewed:
	case <-ctx.Done():
		t.Fatal("续约请求没有发出")
	}
	select {
	case <-lease.Lost:
		if ctx.Err() != nil {
			t.Fatal("已知撤销应在本地截止前停止")
		}
	case <-time.After(800 * time.Millisecond):
		t.Fatal("已知撤销应立即关闭失效信号")
	}
}

func TestExpiredLeaseStopsBeforeRenewalLoopNotices(t *testing.T) {
	lost := make(chan struct{})
	lease := &MachineLease{Machine: 5, Lost: lost}
	deadline := time.Now().Add(-time.Second)
	lease.deadline.Store(&deadline)
	if err := lease.Check(t.Context()); err != ErrLeaseLost {
		t.Fatalf("过期租约不能保持就绪：%v", err)
	}
	if id, err := FromLease(lease).Next(); id != 0 || err != ErrLeaseLost {
		t.Fatalf("即使续约协程没运行也不能发号：id=%d err=%v", id, err)
	}
}

func TestRejectedCandidateDoesNotResetSequence(t *testing.T) {
	lease := &MachineLease{Machine: 5, Lost: make(chan struct{})}
	deadline := time.Now().Add(time.Hour)
	expired := time.Now().Add(-time.Second)
	lease.deadline.Store(&deadline)
	g := FromLease(lease)
	tick := Epoch.Add(time.Hour)
	g.lastMs, g.seq = tick.Sub(Epoch).Milliseconds(), 1
	g.now = func() time.Time {
		lease.deadline.Store(&expired)
		return tick.Add(time.Millisecond)
	}
	if id, err := g.Next(); id != 0 || err != ErrLeaseLost {
		t.Fatalf("末次检查应拒绝：id=%d err=%v", id, err)
	}
	lease.deadline.Store(&deadline)
	g.now = func() time.Time { return tick }
	id, err := g.Next()
	at, _, seq := Parts(id)
	if err != nil || !at.Equal(tick) || seq != 2 {
		t.Fatalf("恢复后应延续已发序列：time=%v seq=%d err=%v", at, seq, err)
	}
}
