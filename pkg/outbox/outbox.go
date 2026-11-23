// Package outbox 实现本地消息表（docs/platform/08 §1.1）：
// 业务写入与事件写入同一事务；投递器把待投递记录发到消息队列；消费端用 consumed_message 去重。
package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"strconv"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// Event 是待发布的业务事件。ShardingKey 非空表示顺序消息：同一键的事件按 outbox.seq（插入顺序）投递。
// 调用方必须在持有该键对应业务行锁（例如已对订单行执行条件更新）之后再写入事件，
// 使同键事件的插入顺序与提交顺序一致；否则未提交的较早事件可能被已提交的较晚事件越过。
// DeliverAt 非零表示定时投递（如 30 分钟关单）。
type Event struct {
	Topic       string
	Tag         string
	Type        string
	ShardingKey string
	DeliverAt   time.Time
	Data        any
}

type Writer struct {
	ids      *idgen.Generator
	producer string
	now      func() time.Time
}

func NewWriter(ids *idgen.Generator, producer string) *Writer {
	return &Writer{ids: ids, producer: producer, now: time.Now}
}

// Add 在调用方的事务 q 内写入一条事件，返回事件 ID（即消息键）。
func (w *Writer) Add(ctx context.Context, q store.Querier, e Event) (int64, error) {
	if e.ShardingKey != "" && !e.DeliverAt.IsZero() {
		return 0, fmt.Errorf("outbox: %s 不能同时是顺序消息和定时消息", e.Type)
	}
	id, err := w.ids.Next()
	if err != nil {
		return 0, err
	}
	data, err := json.Marshal(e.Data)
	if err != nil {
		return 0, fmt.Errorf("outbox: 序列化 %s: %w", e.Type, err)
	}
	now := w.now().UTC()
	payload, err := json.Marshal(mq.Envelope{
		EventID: strconv.FormatInt(id, 10), EventType: e.Type, OccurredAt: now.Truncate(time.Millisecond),
		TraceParent: observe.TraceParent(ctx), Producer: w.producer, SchemaVersion: 1, Data: data,
	})
	if err != nil {
		return 0, err
	}
	var deliverAt sql.NullTime
	if !e.DeliverAt.IsZero() {
		deliverAt = sql.NullTime{Time: e.DeliverAt.UTC(), Valid: true}
	}
	// 调度用的时间一律取数据库时钟：投递器用 UTC_TIMESTAMP(3) 判断到期，应用与数据库时钟哪怕差几毫秒也会让新事件被跳过。
	_, err = q.ExecContext(ctx, `INSERT INTO outbox (id, topic, tag, sharding_key, payload, deliver_at, next_retry_at, created_at)
VALUES (?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`, id, e.Topic, e.Tag, e.ShardingKey, string(payload), deliverAt)
	if err != nil {
		return 0, fmt.Errorf("outbox: 写入 %s: %w", e.Type, err)
	}
	return id, nil
}
