# Go 付款消息同步

延续[昨日九模块验收](../2026-11-18/Go九模块补齐与三端联调.md)，订单在支付服务确认成功后等到主库订单变为 paid 曾耗时 91.7 秒。

## 实现

RocketMQ Go SDK 5.1.4 的 SimpleConsumer 一次 Receive 选择一个主题的一条队列。订单消费组订阅 7 个主题，本地各 8 条队列，原串行循环的空拉取等待达 5 秒。订单消费组默认 56 个并发循环，Compose 可用 `VC_MQ_POLLERS` 调整为 1–64。仍保持原组、原队列、FIFO 单条、原回执与有限退避，退出时等待全部拉取返回。其他组维持串行，避免改变依赖跨主题状态的处理并发。订单完成先于结算收到付款的情形改成可重试账务错误。
参考 [RocketMQ SimpleConsumer 并发与确认](https://rocketmq.apache.org/docs/featureBehavior/06consumertype/)。版本 `a976ef0`、`bd04d36`。

## 验收

- 由 GPT‑6.2 Astra High 分析并复核修改。审阅指出营销跨主题并发风险、完成事件到账顺序和 FIFO 失败路径覆盖不足，分别以收窄启用范围、重试及真实 ACK 屏障回归处理。
- [六次付款](../../../eval/verification/2026-11-19-payment-sync/verify-paid-final.txt)通过。实际同源模拟支付确认至 MySQL 订单 paid 平均 **0.192 秒**，最大 **0.300 秒**。首版全组并发的[六次结果](../../../eval/verification/2026-11-19-payment-sync/verify-paid-first.txt)另保留。
- [真实消息重投](../../../eval/verification/2026-11-19-payment-sync/real-mq-final.txt)通过 16 次失败、写死信、ACK 屏障及尾消息顺序。紧随其后的延迟用例遇到生产端超时并重发的重复消息，按业务键核对首次执行避免误把重复当乱序，保留原失败。[独立复测](../../../eval/verification/2026-11-19-payment-sync/real-mq-latency-retry.txt)通过 12 组付款消息，最慢一组 6.133 秒，证明至少一次投递场景的业务顺序。
- [结算实库乱序](../../../eval/verification/2026-11-19-payment-sync/settlement-reordered.txt)和[竞态短测](../../../eval/verification/2026-11-19-payment-sync/go-final.txt)通过。
- [缓存清理](../../../eval/verification/2026-11-19-payment-sync/cache-clean-docker.txt)回收本轮镜像编译缓存约 900 MB。

## 启用与回滚

保留现有消费组及 Broker 数据，可调 `VC_MQ_POLLERS=1` 后重建订单服务恢复串行。订单库高峰连接池竞争、跨地域 Broker 延迟、生产吞吐尚未评测。
