// Package leader 用 etcd 选主，保证同一定时任务在多个实例中同一时刻只有一个在执行（docs/platform/10 §4）。
package leader

import (
	"context"
	"log/slog"
	"os"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/client/v3/concurrency"
)

// sessionTTL 是领导者租约秒数：实例崩溃后最多这么久由其他实例接任。
const sessionTTL = 10

// revokeTimeout 是退出领导期时撤销租约的等待上限；超时则留给租约自然过期。
const revokeTimeout = 2 * time.Second

type revisionKey struct{}

// Revision 返回当前 etcd 领导期的选举修订号，供外部写入拒绝旧领导期。
func Revision(ctx context.Context) int64 {
	revision, _ := ctx.Value(revisionKey{}).(int64)
	return revision
}

// Run 竞选 /voyacart/leader/{name}，当选后每隔 every 执行一次 job，直到 ctx 结束；
// 租约丢失（网络分区、etcd 不可达）时立即停止执行并重新竞选。job 失败只记录告警，下个周期再试。
func Run(ctx context.Context, cli *clientv3.Client, name string, every time.Duration, log *slog.Logger, job func(context.Context) error) {
	log = log.With("job", name)
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
		log.Warn("leader: 读取主机名失败", "err", err)
	}
	for ctx.Err() == nil {
		// 会话绑定 ctx：etcd 不可达时建立会话会一直等待，停机取消须能立即返回；撤销租约另用独立超时。
		session, err := concurrency.NewSession(cli, concurrency.WithTTL(sessionTTL), concurrency.WithContext(ctx))
		if err != nil {
			if ctx.Err() == nil {
				log.Warn("leader: 建立选主会话失败", "err", err)
				sleep(ctx, time.Second)
			}
			continue
		}
		election := concurrency.NewElection(session, "/voyacart/leader/"+name)
		if err := election.Campaign(ctx, host); err != nil {
			if ctx.Err() == nil {
				log.Warn("leader: 竞选失败", "err", err)
				sleep(ctx, time.Second)
			}
			closeSession(cli, session, log)
			continue
		}
		log.Info("leader: 当选，开始执行定时任务")
		// 领导期在停机或租约丢失（网络分区、etcd 不可达）任一发生时结束。
		leadCtx, cancel := context.WithCancel(context.WithValue(ctx, revisionKey{}, election.Rev()))
		stop := context.AfterFunc(session.Ctx(), cancel)
		lead(leadCtx, every, log, job)
		stop()
		cancel()
		if ctx.Err() == nil {
			log.Warn("leader: 租约丢失，停止执行并重新竞选")
		}
		closeSession(cli, session, log)
	}
}

// lead 在领导期内按周期执行；领导上下文随租约丢失或进程停机取消。
func lead(ctx context.Context, every time.Duration, log *slog.Logger, job func(context.Context) error) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := job(ctx); err != nil && ctx.Err() == nil {
				log.Warn("leader: 定时任务失败", "err", err)
			}
		}
	}
}

// closeSession 停止续约并撤销租约，使其他实例立即接任，而不必等租约过期。
// 会话的 ctx 在停机时已取消，session.Close 会放弃撤销，因此撤销用独立的短超时。
func closeSession(cli *clientv3.Client, session *concurrency.Session, log *slog.Logger) {
	session.Orphan()
	ctx, cancel := context.WithTimeout(context.Background(), revokeTimeout)
	defer cancel()
	if _, err := cli.Revoke(ctx, session.Lease()); err != nil {
		log.Warn("leader: 撤销选主租约失败，等待自然过期", "err", err)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
