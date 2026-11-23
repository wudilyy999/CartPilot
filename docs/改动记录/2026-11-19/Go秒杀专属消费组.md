# Go 秒杀专属消费组

## 需求与基线

基于主线 `05b57f1`。任务提供的真实 1000 并发样本中 Redis 接受 594 笔、售罄 406 笔，150 秒内基线建单 33 笔、此前候选建单 209 笔。本次目标是消除 `vc_flash` 与 FIFO 混订的单条拉取和其他主题空等待瓶颈。上述样本由主任务提供，本工作区未重跑或独立核实。

## 实现

| 消费组 | 订阅 | 默认轮询路数 | 批次上限 |
|---|---|---:|---:|
| `cg_order` | 原订阅移除 `vc_flash` | 56 | 1 |
| `cg_marketing` | `vc_order: paid \|\| closed` | 16 | 1 |
| `cg_order_flash` | `vc_flash: reserved` | 8 | 4 |
| `cg_marketing_flash` | `vc_flash: created \|\| failed` | 8 | 4 |

- [订单启动](../../../services/order/cmd/main.go)、[营销启动](../../../services/marketing/cmd/main.go)只迁移秒杀订阅，共用现有处理器。订单按预约号、营销按事件 ID 继续在原业务消费组命名空间幂等，保持原交易终态锁；实际 MQ 组名用于死信记录。
- [公共运行时](../../../pkg/runtime/consumer.go)对显式批次上限与 MQ 按主题选择的批次取最小值，保留默认 16 条及 FIFO 单条机制。每条 handler 保留 5 秒超时，初始不可见时间保留 60 秒，逐条处理、确认、重投与停机语义沿用原实现。
- [主题初始化](../../../deploy/compose/rocketmq/topics.sh)新建两个非顺序消费组（`-o false`），保持 `-r 16` 和旧组配置。[Compose](../../../deploy/compose/docker-compose.platform.yml)分别以 `VC_ORDER_FLASH_MQ_POLLERS` 和 `VC_MARKETING_FLASH_MQ_POLLERS` 调整独立轮询数。

## 启用与回滚

在相同 Broker 和 Compose 项目中先重新执行现有一次性 `rocketmq-topics` 初始化任务。暂停秒杀活动、等待预约转运和结果消费排空后，再切换服务的完整实例集合。同一服务的旧实例全部退出后才启动新实例，防止旧消费组订阅不一致及持续双消费。原支付、售后等消息使用原消费组位点，保留所有位点及 Broker 数据。遗留排队预约通过 marketing 现有两分钟兜底反查或同预约号重发收敛，活动需保持可执行兜底任务。回滚同样暂停和排空，停止新版后恢复旧订阅。详见[消费组切换](../../platform/10-消息与异步任务.md#秒杀消费组切换)。

## 验证与待验收

- 静态检查 `bash -n deploy/compose/rocketmq/topics.sh`、`go vet ./pkg/mq ./pkg/runtime ./services/order/cmd ./services/marketing/cmd` 通过；与基线逐项核对，旧组除秒杀外的订阅与轮询数完全一致，新组批次上限及初始不可见时间符合目标。
- `VC_TEST_MQ_ENDPOINT= go test -short -count=1 -v ./pkg/mq ./pkg/runtime ./services/order/cmd ./services/marketing/cmd` 通过，11 个单测通过，4 个真实 MQ 测试按未设置 endpoint 跳过，两个服务入口编译通过。[原始日志](../../../eval/verification/2026-11-19-flash-mq-groups/unit.txt)。新增检查覆盖新组普通消费模式、旧组顺序消费模式、全部注册组重投次数及 5 秒 handler 超时。
- 本次未运行容器或负载。真实 Broker 注册与拉取、组迁移位点行为、150 秒建单数、支付与关单延时及积压收敛由主任务隔离复测，当前未知。

关联版本：基线 `05b57f1`，本文件所在独立提交为本次代码版本。

## 主线验收补记

主线 `6ea6a8b` 合入，`55a6b6a` 明确专组 60 秒不可见期和死信写入期限，`c98a7e1`、`81c08c3` 增加 Broker 回查与首次切换门禁（回滚前执行 `make platform-flash-cutover-check`）。保留生产人工暂停及核对 Broker 积压的步骤。隔离实际组配置正常，旧预约排空后切换，无位点删除或重置。

1000 人同批预约 594 笔，基线 150 秒仅成单 33、第一轮 209；专组实际 594/594 成单 17.460 秒，最后对账补丁再测 26.494 秒。500 人对应 297/297，7.133 秒及 19.635 秒。全部活动预约与真实独立交易数量一致，关单后待回补与库存预占均为 0（普通下单超时的五条孤立预占另经主库核对和正常接口回收）。详见 [完整并发记录](Go后端并发压测与性能优化.md#加大数据和并发500--1000)。
