package mq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	rmq "github.com/apache/rocketmq-clients/golang/v5"
	"github.com/apache/rocketmq-clients/golang/v5/credentials"
)

// Delivery 是消费端收到的一条消息。Attempt 从 1 开始，便于区分首投与重投。
type Delivery struct {
	MessageID string
	Topic     string
	Tag       string
	Key       string
	Group     string
	Attempt   int32
	Body      []byte
}

// MaxAttempts 是可重试失败的最大投递次数：第 MaxAttempts 次投递仍失败时写入本服务死信并确认。
// 消费组的最大重投次数（deploy/compose/rocketmq/topics.sh 的 -r）取同一数值，由 TestTopicsRetryMatchesMaxAttempts 校验；
// 按 RocketMQ 5.3.3 源码（Proxy 下发 maxAttempts = -r + 1，未在真实 broker 上验证），写死信失败时还有一次投递，
// 再失败才进入无人消费的 %DLQ%{group}。
const MaxAttempts = 16

// ErrPermanent 包装“重试也不会成功”的错误（数据不存在、格式错误）：不再重试，直接交给 DeadLetter。
var ErrPermanent = errors.New("mq: 永久失败")

// DeadLetter 持久化一条永久失败的消息（例如写入服务的死信表供运营重放）。返回错误时消息不确认，稍后重投。
type DeadLetter func(ctx context.Context, d Delivery, cause error) error

// Handler 返回 nil 表示处理成功并确认；返回错误则不确认，消息在不可见时间（Invisible，默认 30 秒）后重投。
// 处理时长必须明显短于不可见时间，否则消息会在处理中被重投给其他实例（消费端幂等仍保证结果正确）。
type Handler func(ctx context.Context, d Delivery) error

// Consumer 基于 RocketMQ 5 SimpleConsumer：主动拉取、显式确认。
// 顺序主题要求消费组以 FIFO 方式创建，同一 message group 的下一条在上一条确认前不会投递。
// 可重试错误到第 MaxAttempts 次投递仍失败时，与永久失败一样写入本服务死信后确认。
type Consumer struct {
	c         rmq.SimpleConsumer
	log       *slog.Logger
	dead      DeadLetter
	pollers   int
	Batch     int32
	Invisible time.Duration
}

// FIFO 主题与 deploy/compose/rocketmq/topics.sh 一致，由 TestFIFOTopicsMatchCompose 校验。
var fifoTopics = map[string]struct{}{
	"vc_order": {}, "vc_payment": {}, "vc_aftersale": {}, "vc_logistics": {}, "vc_merchant": {},
}

func NewConsumer(endpoint, group string, topics map[string]string, pollers int, dead DeadLetter, log *slog.Logger) (*Consumer, error) {
	subs := make(map[string]*rmq.FilterExpression, len(topics))
	batch := int32(16)
	for topic, tags := range topics {
		subs[topic] = rmq.NewFilterExpression(tags)
		// 5.3.3 内嵌 Proxy 以同队列批次的最小重投次数回执，新消息会掩盖失败头消息的计数。
		if _, fifo := fifoTopics[topic]; fifo {
			batch = 1
		}
	}
	if pollers < 1 || pollers > 64 {
		return nil, fmt.Errorf("mq: 并行拉取数须在 1 至 64")
	}
	c, err := rmq.NewSimpleConsumer(&rmq.Config{Endpoint: endpoint, ConsumerGroup: group, Credentials: &credentials.SessionCredentials{}},
		rmq.WithSimpleAwaitDuration(5*time.Second), rmq.WithSimpleSubscriptionExpressions(subs), rmq.WithSimpleReceiveRateLimit(pollers))
	if err != nil {
		return nil, fmt.Errorf("mq: 创建消费者 %s: %w", group, err)
	}
	if err := c.Start(); err != nil {
		return nil, fmt.Errorf("mq: 启动消费者 %s: %w", group, err)
	}
	return &Consumer{c: c, log: log.With("consumer_group", group), dead: dead, pollers: pollers, Batch: batch, Invisible: 30 * time.Second}, nil
}

// Run 并行拉取，每批逐条处理，取消后等待全部循环退出。
// FIFO 主题保持单条拉取，由 broker 锁定队列中的未确认消息。同组回调不可依赖全局串行。
func (c *Consumer) Run(ctx context.Context, h Handler) error {
	var wg sync.WaitGroup
	for range c.pollers {
		wg.Go(func() { c.run(ctx, h) })
	}
	wg.Wait()
	return nil
}

func (c *Consumer) run(ctx context.Context, h Handler) {
	for ctx.Err() == nil {
		views, err := c.c.Receive(ctx, c.Batch, c.Invisible)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if st, ok := rmq.AsErrRpcStatus(err); ok && st.GetCode() == 40401 {
				continue
			}
			c.log.ErrorContext(ctx, "mq: 拉取失败", "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		blocked := map[string]bool{}
		for _, v := range views {
			d := Delivery{MessageID: v.GetMessageId(), Topic: v.GetTopic(), Body: v.GetBody(), Attempt: v.GetDeliveryAttempt()}
			if t := v.GetTag(); t != nil {
				d.Tag = *t
			}
			if ks := v.GetKeys(); len(ks) > 0 {
				d.Key = ks[0]
			}
			if g := v.GetMessageGroup(); g != nil {
				d.Group = *g
			}
			// 顺序消息：同组前一条未确认时，本批同组后续消息也不处理，等待整组按序重投。
			if d.Group != "" && blocked[d.Group] {
				continue
			}
			start := time.Now()
			herr := h(ctx, d)
			// 停机：处理被取消不算失败，不改不可见时间也不确认，本批剩余消息按原不可见时间重投（消费端幂等）。
			if ctx.Err() != nil {
				return
			}
			if took := time.Since(start); took > 5*time.Second {
				c.log.WarnContext(ctx, "mq: 慢消费", "topic", d.Topic, "key", d.Key, "took", took)
			}
			switch {
			case herr == nil:
			case errors.Is(herr, ErrPermanent), d.Attempt >= MaxAttempts:
				// 重试耗尽的消息不确认就会被 RocketMQ 转入无人消费的 %DLQ%{group}：同样写本服务死信，供告警与运营处理。
				cause := herr
				if !errors.Is(herr, ErrPermanent) {
					cause = fmt.Errorf("重试耗尽（第 %d 次投递）: %w", d.Attempt, herr)
				}
				if err := c.dead(ctx, d, cause); err != nil {
					c.log.ErrorContext(ctx, "mq: 写入死信失败，等待重投", "topic", d.Topic, "key", d.Key, "attempt", d.Attempt, "err", errors.Join(cause, err))
					blocked[d.Group] = d.Group != ""
					continue
				}
				c.log.ErrorContext(ctx, "mq: 已转入死信", "topic", d.Topic, "key", d.Key, "attempt", d.Attempt, "err", cause)
			default:
				wait := Backoff(d.Attempt, d.Group != "")
				c.log.WarnContext(ctx, "mq: 处理失败，等待重投", "topic", d.Topic, "key", d.Key, "attempt", d.Attempt, "retry_in", wait, "err", herr)
				blocked[d.Group] = d.Group != ""
				// 按投递次数拉长不可见时间；改不成功时消息仍按原不可见时间重投，只记录告警。
				if err := c.c.ChangeInvisibleDuration(v, wait); err != nil {
					c.log.WarnContext(ctx, "mq: 设置重投间隔失败", "topic", d.Topic, "key", d.Key, "err", err)
				}
				continue
			}
			if err := c.c.Ack(ctx, v); err != nil {
				c.log.ErrorContext(ctx, "mq: 确认失败，消息将重投", "topic", d.Topic, "key", d.Key, "err", err)
				blocked[d.Group] = d.Group != ""
			}
		}
	}
}

// Backoff 是第 attempt 次投递失败后的重投间隔：10s 起翻倍，封顶 30 分钟；到 MaxAttempts 共等待约 4.2 小时。
// 顺序消息（ordered）的重投间隔封顶 60 秒，累计退避约 13 分钟；实际到达死信阈值还受拉取与处理耗时影响。
func Backoff(attempt int32, ordered bool) time.Duration {
	limit := 30 * time.Minute
	if ordered {
		limit = time.Minute
	}
	wait := 10 * time.Second
	for i := int32(1); i < attempt && wait < limit; i++ {
		wait *= 2
	}
	return min(wait, limit)
}

func (c *Consumer) Close() error { return c.c.GracefulStop() }
