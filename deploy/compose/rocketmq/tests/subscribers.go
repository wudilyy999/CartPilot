// 在一次性 Broker 上使用 Agent 的订阅表及正式 Go 客户端注册三个消费者，标准输入关闭时退出。
package main

import (
	"errors"
	"io"
	"log"
	"log/slog"
	"os"

	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/services/agent"
)

func subscribe() (err error) {
	for _, group := range agent.TriggerGroups {
		c, openErr := mq.NewConsumer("rocketmq-broker:8081", group.Name, group.Topics, group.Pollers, nil, slog.Default())
		if openErr != nil {
			return openErr
		}
		defer func() { err = errors.Join(err, c.Close()) }()
	}
	_, err = io.Copy(io.Discard, os.Stdin)
	return err
}

func main() {
	if err := subscribe(); err != nil {
		log.Fatal(err)
	}
}
