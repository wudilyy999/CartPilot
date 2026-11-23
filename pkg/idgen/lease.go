package idgen

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync/atomic"
	"time"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// MachineLease 在 etcd 中独占一个全平台唯一的机器号（所有服务共用同一编号空间，
// 否则不同服务的首个实例会拿到相同机器号并生成相同的事件 ID，导致消费端误判重复）。
//
// 租约到期时间按“发出续约请求的时刻 + 服务端返回的 TTL”在本地保守计算，
// 确认租约不存在，或距到期不足 margin 仍未续约成功时关闭 Lost，绑定的 Generator 随即拒绝发号。
// 这保证本实例停止发号早于 etcd 删除键、其他实例才可能重新拿到该机器号。
type MachineLease struct {
	Machine  int
	Lost     <-chan struct{}
	stop     context.CancelFunc
	done     chan struct{}
	release  func(context.Context) error
	deadline atomic.Pointer[time.Time]
}

var ErrNoFreeMachine = errors.New("idgen: 机器号已全部占用")

const leaseMargin = time.Second

// AcquireMachine 用事务“键不存在才创建”抢占 /voyacart/idgen/{n}，holder 写入服务名与实例名便于排查。
func AcquireMachine(ctx context.Context, cli *clientv3.Client, holder string, ttl time.Duration) (*MachineLease, error) {
	if ttl <= 3*leaseMargin {
		return nil, fmt.Errorf("idgen: 租约 %v 过短", ttl)
	}
	start := time.Now()
	grant, err := cli.Grant(ctx, int64(ttl/time.Second))
	if err != nil {
		return nil, fmt.Errorf("idgen: 申请租约: %w", err)
	}
	for n := 0; n <= MaxMachine; n++ {
		key := "/voyacart/idgen/" + strconv.Itoa(n)
		resp, err := cli.Txn(ctx).
			If(clientv3.Compare(clientv3.CreateRevision(key), "=", 0)).
			Then(clientv3.OpPut(key, holder, clientv3.WithLease(grant.ID))).
			Commit()
		if err != nil {
			return nil, fmt.Errorf("idgen: 抢占机器号: %w", err)
		}
		if !resp.Succeeded {
			continue
		}
		loopCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
		lost := make(chan struct{})
		l := &MachineLease{Machine: n, Lost: lost, stop: stop, done: make(chan struct{}),
			release: func(ctx context.Context) error {
				_, err := cli.Revoke(ctx, grant.ID)
				return err
			}}
		deadline := start.Add(time.Duration(grant.TTL) * time.Second)
		l.deadline.Store(&deadline)
		go l.keepAlive(loopCtx, cli.KeepAliveOnce, grant.ID, deadline, lost)
		return l, nil
	}
	return nil, ErrNoFreeMachine
}

func (l *MachineLease) keepAlive(ctx context.Context, renew func(context.Context, clientv3.LeaseID) (*clientv3.LeaseKeepAliveResponse, error),
	id clientv3.LeaseID, deadline time.Time, lost chan struct{}) {
	defer close(l.done)
	defer close(lost)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(deadline) / 3):
		}
		start := time.Now()
		rctx, cancel := context.WithDeadline(ctx, deadline.Add(-leaseMargin))
		resp, err := renew(rctx, id)
		cancel()
		if errors.Is(err, rpctypes.ErrLeaseNotFound) || (err == nil && resp.TTL <= 0) {
			return
		}
		if err == nil {
			next := start.Add(time.Duration(resp.TTL) * time.Second)
			l.deadline.Store(&next)
			deadline = next
			continue
		}
		if time.Until(deadline) <= leaseMargin {
			return
		}
	}
}

// Check 同时核对撤销信号和保守截止时间。进程暂停后，即使续约协程还没恢复，也不允许继续发号。
func (l *MachineLease) Check(context.Context) error {
	select {
	case <-l.Lost:
		return ErrLeaseLost
	default:
	}
	now, deadline := time.Now(), l.deadline.Load()
	if deadline.Sub(now) <= leaseMargin || deadline.Round(0).Sub(now.Round(0)) <= leaseMargin {
		return ErrLeaseLost
	}
	return nil
}

// Release 停止续约并撤销租约，在优雅停机的最后一步调用。
func (l *MachineLease) Release(ctx context.Context) error {
	l.stop()
	<-l.done
	return l.release(ctx)
}
