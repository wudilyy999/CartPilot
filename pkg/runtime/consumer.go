package runtime

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"go.opentelemetry.io/otel/trace"
	"log/slog"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/config"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func StartConsumer(log *slog.Logger, db *sql.DB, app *lifecycle.App, env *config.Env, group string,
	topics map[string]string, pollers int, handle func(context.Context, mq.Envelope) error) error {
	return StartConsumerWithBatch(log, db, app, env, group, topics, pollers, 16, 30*time.Second, handle)
}

// StartConsumerWithBatch 限制单次拉取数量，FIFO 主题仍由 mq 强制单条拉取。
func StartConsumerWithBatch(log *slog.Logger, db *sql.DB, app *lifecycle.App, env *config.Env, group string,
	topics map[string]string, pollers int, maxBatch int32, invisible time.Duration, handle func(context.Context, mq.Envelope) error) error {
	tls := env.Bool("MQ_TLS", false)
	if err := env.Err(); err != nil {
		return err
	}
	if err := mq.Configure(tls); err != nil {
		return err
	}
	dead := func(ctx context.Context, delivery mq.Delivery, cause error) error {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_, err := db.ExecContext(ctx, `INSERT INTO mq_dead_letter
(consumer_group, message_id, message_key, topic, tag, payload, cause, attempts, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE cause=VALUES(cause), attempts=VALUES(attempts)`,
			group, delivery.MessageID, delivery.Key, delivery.Topic, delivery.Tag, delivery.Body, cause.Error(), delivery.Attempt)
		if err == nil {
			observe.DeadLetters.WithLabelValues(group).Inc()
		}
		return err
	}
	consumer, err := mq.NewConsumer(env.String("MQ_ENDPOINT", "127.0.0.1:8081"), group, topics, pollers, dead, log)
	if err != nil {
		return err
	}
	Queues.RegisterConsumer(db, group, topics, handle)
	observe.DeadLetters.WithLabelValues(group).Add(0)
	queueSampler(app, log, group, func(ctx context.Context) error {
		var n int
		err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mq_dead_letter WHERE consumer_group=? AND status='open'", group).Scan(&n)
		if err == nil {
			deadStored.WithLabelValues(group).Set(float64(n))
		}
		return err
	})
	consumer.Batch = min(consumer.Batch, maxBatch)
	consumer.Invisible = invisible
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := consumer.Run(ctx, eventHandler(handle)); err != nil {
			log.Error("消费者退出", "group", group, "err", err)
		}
	}()
	app.OnStop("consumer-"+group, func(stopCtx context.Context) error {
		cancel()
		select {
		case <-done:
			return consumer.Close()
		case <-stopCtx.Done():
			return stopCtx.Err()
		}
	})
	return nil
}

func eventHandler(handle func(context.Context, mq.Envelope) error) mq.Handler {
	return func(ctx context.Context, delivery mq.Delivery) error {
		event, err := mq.DecodeEnvelope(delivery.Body, delivery.Key)
		if err != nil {
			return err
		}
		callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		callCtx, finish := observe.Begin(observe.RemoteParent(callCtx, event.TraceParent), "consumer", delivery.Topic, trace.SpanKindConsumer)
		err = handle(callCtx, event)
		if err == nil {
			finish("ok")
		} else {
			finish("error")
		}
		// 不可重试的业务错误（参数非法、不存在、状态矛盾、载荷不一致）重投也是同样结果，直接转入死信。
		if e, ok := errs.As(err); ok && !e.Retryable && e.Status < 500 {
			return fmt.Errorf("%w: %w", mq.ErrPermanent, err)
		}
		return err
	}
}
