// 回放单条已核验的物流异常，标准输入是仅替换 trace_parent 的 outbox 信封。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func run() (err error) {
	if len(os.Args) != 3 {
		return errors.New("用法: replay <outbox ID> <订单号>")
	}
	key, group := os.Args[1], os.Args[2]
	body, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	event, err := mq.DecodeEnvelope(body, key)
	if err != nil {
		return err
	}
	var data struct {
		OrderNo string `json:"order_no"`
	}
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return err
	}
	if group == "" || data.OrderNo != group || event.Producer != "logistics" || event.EventType != "logistics.exception" {
		return errors.New("物流异常信封与投递范围不符")
	}
	if err := mq.Configure(false); err != nil {
		return err
	}
	const topic = "vc_logistics"
	producer, err := mq.NewRocketMQ("rocketmq-broker:8081", topic)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, producer.Close()) }()
	return producer.Publish(context.Background(), mq.Message{
		Topic: topic, Tag: "exception", Key: key, Group: group, Body: body,
	})
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
