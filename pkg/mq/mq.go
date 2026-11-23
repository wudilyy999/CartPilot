// Package mq 定义消息格式（docs/platform/10 §2）与发布接口，RocketMQ 实现见 rocketmq.go。
package mq

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"
)

// Envelope 是所有业务事件的统一外壳；EventID 等于 outbox.id，是消费端去重键。
type Envelope struct {
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	OccurredAt    time.Time       `json:"occurred_at"`
	TraceParent   string          `json:"trace_parent,omitempty"` // W3C traceparent，消费端据此延续同一链路
	Producer      string          `json:"producer"`
	SchemaVersion int             `json:"schema_version"`
	Data          json.RawMessage `json:"data"`
}

// DecodeEnvelope 校验原投递的事件编号、格式与版本，实时消费和死信重放共用。
func DecodeEnvelope(raw []byte, key string) (Envelope, error) {
	var event Envelope
	if err := json.Unmarshal(raw, &event); err != nil {
		return Envelope{}, fmt.Errorf("%w: 消息格式: %v", ErrPermanent, err)
	}
	if event.EventID == "" || len(event.EventID) > 64 || event.EventID != key || event.EventType == "" || event.SchemaVersion != 1 || event.OccurredAt.IsZero() {
		return Envelope{}, fmt.Errorf("%w: 消息身份或版本不合法", ErrPermanent)
	}
	return event, nil
}

// ContentFingerprint 按消费端的信封编码计算内容回执；原始投递字节另行比对。
func (e Envelope) ContentFingerprint() ([sha256.Size]byte, error) {
	raw, err := json.Marshal(e)
	return sha256.Sum256(raw), err
}

// Message 是一次投递。Group 非空表示顺序消息（同组有序，对应 RocketMQ FIFO 主题的 message group）；
// DeliverAt 非零表示定时消息（对应 DELAY 主题）。两者互斥，由生产方按主题类型设置。
type Message struct {
	Topic     string
	Tag       string
	Key       string
	Group     string
	DeliverAt time.Time
	Body      []byte
}

type Publisher interface {
	Publish(ctx context.Context, m Message) error
}
