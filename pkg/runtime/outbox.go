// Package runtime 提供服务进程的通用接线（outbox 投递等）。
package runtime

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
)

// StartOutbox 连接 RocketMQ 并启动 outbox 投递器，注册到停机流程。
// 调用方需在写完事件的事务提交后调用返回的 notify（可选，降低延迟）。
func StartOutbox(log *slog.Logger, db *sql.DB, app *lifecycle.App, env *config.Env, topics ...string) (notify func(), err error) {
	endpoint := env.String("MQ_ENDPOINT", "127.0.0.1:8081")
	tls := env.Bool("MQ_TLS", false)
	if err := env.Err(); err != nil {
		return nil, err
	}
	if err := mq.Configure(tls); err != nil {
		return nil, fmt.Errorf("runtime: 配置 MQ: %w", err)
	}
	pub, err := mq.NewRocketMQ(endpoint, topics...)
	if err != nil {
		return nil, err
	}
	Queues.outbox = db
	outboxSampler(app, log, db)
	dispatcher := outbox.NewDispatcher(db, pub, log)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if e := dispatcher.Run(ctx); e != nil {
			log.Error("outbox 投递器退出", "err", e)
		}
	}()
	app.OnStop("mq", func(context.Context) error { return pub.Close() })
	app.OnStop("dispatcher", func(stopCtx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-stopCtx.Done():
			return stopCtx.Err()
		}
	})
	return dispatcher.Notify, nil
}
