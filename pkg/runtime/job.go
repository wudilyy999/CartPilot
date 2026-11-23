package runtime

import (
	"context"
	"log/slog"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/Zesadv7/voyacart-agent/pkg/leader"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
)

// StartJob 以 etcd 选主方式运行定时任务并注册到停机流程：停机时取消领导期并等待当前一轮结束。
// 需在 etcd 客户端的 OnStop 之后调用，保证撤销租约时 etcd 连接仍可用。
func StartJob(log *slog.Logger, app *lifecycle.App, etcd *clientv3.Client, name string, every time.Duration, job func(context.Context) error) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	observed := Queues.ObserveJob(name, every, job)
	go func() {
		defer close(done)
		leader.Run(ctx, etcd, name, every, log, observed)
	}()
	app.OnStop("job-"+name, func(stopCtx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-stopCtx.Done():
			return stopCtx.Err()
		}
	})
}
