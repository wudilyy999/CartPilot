package mq

import (
	"context"
	"fmt"
	"os"
	"sync"

	rmq "github.com/apache/rocketmq-clients/golang/v5"
	"github.com/apache/rocketmq-clients/golang/v5/credentials"
)

type RocketMQ struct{ p rmq.Producer }

var configureOnce sync.Once
var configuredTLS bool
var configureErr error

// Configure 在创建任何生产者或消费者之前调用一次：
// 显式设定是否使用 TLS（客户端库默认开启，本地 Proxy 为明文），并把客户端库日志改到标准输出（只读根文件系统下无法写日志文件）。
func Configure(tls bool) error {
	configureOnce.Do(func() {
		configuredTLS = tls
		rmq.EnableSsl = tls
		configureErr = os.Setenv(rmq.ENABLE_CONSOLE_APPENDER, "true")
		if configureErr != nil {
			return
		}
		configureErr = os.Setenv(rmq.CLIENT_LOG_LEVEL, "warn")
		if configureErr == nil {
			rmq.ResetLogger()
		}
	})
	if configuredTLS != tls {
		return fmt.Errorf("mq: 进程内 TLS 配置不能改变")
	}
	return configureErr
}

// NewRocketMQ 连接 RocketMQ 5 Proxy（gRPC 端点）。topics 预先声明以便启动时拉取路由，未声明的主题首次发送时再拉取。
func NewRocketMQ(endpoint string, topics ...string) (*RocketMQ, error) {
	p, err := rmq.NewProducer(&rmq.Config{Endpoint: endpoint, Credentials: &credentials.SessionCredentials{}}, rmq.WithTopics(topics...))
	if err != nil {
		return nil, fmt.Errorf("mq: 创建生产者: %w", err)
	}
	if err := p.Start(); err != nil {
		return nil, fmt.Errorf("mq: 启动生产者: %w", err)
	}
	return &RocketMQ{p: p}, nil
}

func (r *RocketMQ) Publish(ctx context.Context, m Message) error {
	msg := &rmq.Message{Topic: m.Topic, Body: m.Body}
	msg.SetTag(m.Tag)
	msg.SetKeys(m.Key)
	if m.Group != "" {
		msg.SetMessageGroup(m.Group)
	}
	if !m.DeliverAt.IsZero() {
		msg.SetDelayTimestamp(m.DeliverAt)
	}
	if _, err := r.p.Send(ctx, msg); err != nil {
		return fmt.Errorf("mq: 发送 %s/%s key=%s: %w", m.Topic, m.Tag, m.Key, err)
	}
	return nil
}

func (r *RocketMQ) Close() error { return r.p.GracefulStop() }
