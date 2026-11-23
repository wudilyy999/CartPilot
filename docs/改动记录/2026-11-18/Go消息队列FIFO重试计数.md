# Go RocketMQ FIFO 单条拉取与重试次数

## 需求与改动

RocketMQ 5.3.3 内嵌 Proxy 在 FIFO 拉取中读取同一队列批次的最小重投次数，批次混入首次投递的消息时，会把已重投的失败头消息也报成 `DeliveryAttempt=1`。[broker 的计数逻辑](https://github.com/apache/rocketmq/blob/rocketmq-all-5.3.3/broker/src/main/java/org/apache/rocketmq/broker/offset/ConsumerOrderInfoManager.java#L98-L127)、[内嵌 Proxy 的读取逻辑](https://github.com/apache/rocketmq/blob/rocketmq-all-5.3.3/proxy/src/main/java/org/apache/rocketmq/proxy/service/message/LocalMessageService.java)和 [gRPC 转换](https://github.com/apache/rocketmq/blob/rocketmq-all-5.3.3/proxy/src/main/java/org/apache/rocketmq/proxy/grpc/v2/common/GrpcConverter.java#L212-L213)解释了这一现象。

修复集中在 [`NewConsumer`](../../../pkg/mq/consumer.go)：订阅里含任一 FIFO 主题即用 `Batch=1`，只含普通或延时主题仍用 `Batch=16`。[一致性测试](../../../pkg/mq/backoff_test.go)对照 [`topics.sh`](../../../deploy/compose/rocketmq/topics.sh) 的 FIFO 清单，避免新增或改名时两端遗漏。重试阈值、退避、broker 配置和业务订阅保持原样。

批次是消费组共用的。当前 `cg_order` 的 `vc_order_delay` 与 `vc_flash`、`cg_marketing` 的 `vc_flash`、`cg_agent_trigger` 的普通主题也会变为单条。原本能持续拉满时，取 16 条需要 16 次成功拉取，原来只需 1 次；业务处理原本就是逐条，实际吞吐和积压变化未知。若混订组出现瓶颈，先量拉取请求量、消费速率及积压，再评估拆分订阅及其消费位点迁移。

## 验证与证据

| 阶段 | 结果 |
| --- | --- |
| 修复前，真实隔离 broker | 默认消费循环同一失败头消息 4 次均报 `1`，无死信回调。加速对照每轮加一条同组新消息，头消息实际前 16 次均报 `1`，批次固定后恢复增长，第 31 次才报 `16`；固定批次和单条对照均在第 16 次达到阈值。[默认循环](../../../eval/verification/2026-11-18-fifo-attempt/baseline/app.log) · [加速对照](../../../eval/verification/2026-11-18-fifo-attempt/baseline/growth.log) · [broker 原始计数](../../../eval/verification/2026-11-18-fifo-attempt/baseline/broker-order-final.json) |
| 修复后，真实隔离 broker | 复用原隔离启动脚本，镜像为编排锁定的 5.3.3，测试消费组 `-o true -r 16`。[`TestRocketMQFIFORetryDeliveryAttempt`](../../../pkg/mq/rocketmq_test.go)用真实 `NewConsumer` 和 `Run`，只把测试中的重投等待缩为 400 毫秒。前 15 次失败后各加一条同组新消息，同一消息 ID 的 `Attempt` 从 1 递增到 16，第 16 次触发一次内存死信回调，之后收到第一条同组后续消息。没有写数据库死信表，未检验写失败后的第 17 次投递或 broker `%DLQ%`。同一轮混订查得 `Batch=1`，普通加延时查得 `Batch=16`。[原始集成日志](../../../eval/verification/2026-11-18-fifo-attempt/candidate-saeL3w/go-integration.log) · [启动与镜像](../../../eval/verification/2026-11-18-fifo-attempt/candidate-saeL3w/broker-up.log) · [清理](../../../eval/verification/2026-11-18-fifo-attempt/candidate-saeL3w/cleanup.log) |
| Go 回归 | `GOCACHE=/tmp/voyacart-gocache GOPROXY=off go test -mod=readonly -count=1 -short ./...` 通过；无 MQ 端点时跳过真 broker 用例。隔离端点执行 `go test -mod=readonly -count=1 -v ./pkg/mq` 通过。[短测日志](../../../eval/verification/2026-11-18-fifo-attempt/candidate-saeL3w/go-short.log) · [源码指纹](../../../eval/verification/2026-11-18-fifo-attempt/candidate-saeL3w/fingerprint.log) |

证据目录 `eval/verification/2026-11-18-fifo-attempt/` 只保留在本地，基线原始文件原样复制。修复前测试来自 `43f71027`，其 `pkg/mq/consumer.go` 与本次起点 `7db5d09` 指纹相同；修复后源码与测试见 `5cf1f9a`。起点已包含[订单关单与支付同步裁决](Go订单关单与支付同步裁决.md)，本记录不重复交付该改动。

## 未完成与发布边界

合入 `codex/go-platform` 的提交为 `ee79827`。合入后消息与运行时包的竞态短测和全量编译通过。

[订单的售后投影](../../../services/order/internal/service/events.go)仍按店铺单做 `opened +1`、`closed/refunded -1`。如果某笔 `opened` 已进死信或缺失，计数为零时对应终态可能再次进死信；计数非零时可能扣到同一店铺单另一笔售后，退款投影也可能被挡住。单条拉取不修复这类事件缺失或顺序投影。后续需按 `as_no` 和状态版本独立核对，并以售后源数据对账；已确认的后继事件需要先核对，不能把缺失的 `opened` 直接追加到队尾。

启用只需部署包含本修复的 Go 程序，无配置或数据迁移；回滚代码会恢复原批次，也会重新暴露计数低报。没有部署、生产吞吐或历史死信恢复的证据。
