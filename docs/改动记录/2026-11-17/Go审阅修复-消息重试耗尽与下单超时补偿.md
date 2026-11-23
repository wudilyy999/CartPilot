# Go 审阅修复：消息重试耗尽与下单超时补偿

后续真实 broker 已复现批次计数低报，退避累计值不能作为实际阻塞上限。见 [2026-11-18 FIFO 单条拉取与复测](../2026-11-18/Go消息队列FIFO重试计数.md)。

日期：2026-11-17（Asia/Shanghai）。分支 `codex/fix-infra-rr`，基线为主线 `43aa076`；审阅行号以 `1774f09` 为准。

## 需求

修复 gpt-6-astra ultra 审阅提出的 3 个 P1 问题。每条都先写能复现问题的测试，在修复前的代码上运行并保存失败输出；修复并确认测试通过后，单独提交。实施顺序按改动从小到大排列：第 3 条、第 2 条、第 1 条。

1. **顺序消息重试耗尽后静默进入 %DLQ%**（`pkg/mq/consumer.go:115`）。顺序消息的重投间隔封顶 60 秒，可重试失败约 13 分钟后就会用完消费组的最大重投次数（`-r 16`），被 RocketMQ 转入 `%DLQ%{group}`。仓库中没有代码消费、告警或重放这个队列，因此 `payment.succeeded`、`order.closed` 等消息可能无声丢失。
2. **CreateTrade 在调用方超时后，复查和补偿使用已取消的 ctx**（`services/order/internal/service/service.go:162`、`:136`）。超时后，复查必然失败，接口返回 `OUTCOME_UNKNOWN` 并跳过退回；`Reserve` 超时时也不会退回预占。结果是预占和锁券要等 35–40 分钟才过期回收。
3. **`INVENTORY_INSUFFICIENT.details.sku_ids` 使用 `[]int64` 雪花 ID**（`service.go:140`）。网关通过 RPC 把 details 解码成 `map[string]any`，超过 2^53 的整数会丢失精度，违反 docs/platform/03“ID 一律为字符串”的约定。

## 具体变更

### 第 3 条：details 中的 ID 改为字符串（`281b38c`）

- order 返回库存不足错误时，`sku_ids` 用 `strconv.FormatInt` 转为字符串数组，与结算缺货（`checkout.go:332`）保持一致。
- `pkg/rpc.fromBiz` 改用 `json.Decoder.UseNumber` 解码 details。跨 RPC 的数字类 details 会保留为 `json.Number`，网关输出 JSON 时仍是原样的数字字面量。
- 全仓检索 `errs.*.With(...)` 后，只有这一处把 int64 ID 写进 details。其余字段是数量、金额、版本号、时间戳，或者已经是字符串的 ID，不需要修改。

### 第 2 条：下单超时后的复查与补偿（`4b5280e`）

- 落单失败后，`FOR SHARE` 复查以及后续的 `findByRequest` 改用 `context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)`。复查读到 `sql.ErrNoRows`，确认交易单没有落库后，才沿用原来的 undo 路径退回预占和锁券。如果读到交易单已落库，就返回该单，预占和锁券保持不动。
- 普通单的 `Reserve` 返回非业务错误、结果未知时，按交易号立即调用 `undo` 释放预占，然后返回 `OUTCOME_UNKNOWN`。释放失败时，用 `errors.Join` 合并错误后返回。普通单每次请求都会生成新交易号，旧交易号只属于本次请求，所以可以释放；同一幂等键重试时会使用新交易号。
- 秒杀单的交易号由预约固定，`Reserve` 超时时仍保留预占，等消息重投命中（`TestFlashRedeliveryReusesTradeNo` 继续通过）。
- 锁券失败后的 `findByRequest` 同样改为脱离调用方取消；原来的 `undo` 已经使用 `WithoutCancel`，加上 10 秒超时。
- 已核实下游语义：inventory 的 `Release` 对不存在的预占逐行跳过并返回成功，对已释放的预占幂等跳过，对已确认的预占返回冲突；marketing 的 `Unlock` 在没有锁记录时幂等成功，券已使用时返回冲突。因此，即使预占或锁券实际上没有提交，退回也是安全的。

### 第 1 条：重试耗尽写本服务死信（`b22d033`）

- `pkg/mq` 新增 `MaxAttempts = 16`。可重试失败在第 `MaxAttempts` 次投递时仍失败，就和永久失败一样调用 `DeadLetter` 写入 `mq_dead_letter` 并确认。原因字段写为“重试耗尽（第 N 次投递）: 原错误”。写死信失败时沿用原逻辑：不确认，并阻塞同组后续消息。
- **两处取值如何保持一致**：重试上限只在 Go 常量 `MaxAttempts` 中定义。`topics.sh` 的 `-r 16` 由单元测试 `TestTopicsRetryMatchesMaxAttempts` 读取脚本校验：脚本中必须恰好有一个 `updateSubGroup … -r N`，且 N 等于 `MaxAttempts`。修改其中任意一处而不改另一处，`go test ./pkg/mq` 会失败。脚本注释也写明了这项约束。Go SDK 不读取服务端下发的重试策略，所以客户端必须保存这个常量。
- 判定条件使用 `>=`。按 RocketMQ 5.3.3 源码，Proxy 下发的 `maxAttempts = retryMaxTimes + 1`，在 `reconsumeTimes >= maxAttempts` 时才转入 DLQ。因此第 16 次写死信失败后，第 17 次投递还会再写一次。**这条推断没有在真实 broker 上验证。**
- 重试预算保持原间隔，只把“耗尽后去哪里”改为本服务死信。取舍见下文“阶段失败与调整”。
- docs/platform/10 §3 已同步：重试与死信的路径、上限的唯一来源、顺序消息预算的取舍，以及死信重放的现状。

## 关键源码

- `pkg/rpc/rpc.go`：`fromBiz` 使用 `UseNumber`。
- `services/order/internal/service/service.go`：`createTrade` 中的库存不足 details、Reserve 结果未知时的释放、锁券失败后的查询，以及落单失败后的复查。
- `pkg/mq/consumer.go`：`MaxAttempts` 与 `Run` 的结果分支。
- `deploy/compose/rocketmq/topics.sh`：`-r 16` 的约束注释。
- 测试：`pkg/rpc/rpc_test.go` 的 `TestErrorRoundTrip`；`services/order/internal/service/service_test.go` 的 `TestInsufficientSkuIDsAreStrings`、`TestCreateTradeCallerTimeoutDuringWrite`、`TestCreateTradeReleasesOnReserveTimeout`；`pkg/mq/backoff_test.go` 的 `TestRunDeadLettersExhaustedRetries`、`TestRunKeepsExhaustedWhenDeadLetterFails`、`TestTopicsRetryMatchesMaxAttempts`。

## 验证方式与证据

均在本机运行。数据库测试使用真实 MySQL 8.4 测试容器；RocketMQ 没有运行，`TestPublishConsumeDelayAndDeadLetter` 因未设置 `VC_TEST_MQ_ENDPOINT` 而跳过。原始输出位于 [2026-11-17-go-infra-rr](../../../eval/verification/2026-11-17-go-infra-rr/)，内容指纹见 [内容指纹-SHA256.txt](../../../eval/verification/2026-11-17-go-infra-rr/内容指纹-SHA256.txt)。

| 问题 | 修复前（失败） | 修复后（通过） |
|---|---|---|
| 第 3 条 RPC 往返 | [03-修复前-rpc.log](../../../eval/verification/2026-11-17-go-infra-rr/03-修复前-rpc.log)：`1855000000000000123` 往返后变为 `1.855e+18` | [03-修复后-rpc.log](../../../eval/verification/2026-11-17-go-infra-rr/03-修复后-rpc.log) |
| 第 3 条 order | [03-修复前-order.log](../../../eval/verification/2026-11-17-go-infra-rr/03-修复前-order.log)：`sku_ids = []int64{1855000000000000123}` | [03-修复后-order.log](../../../eval/verification/2026-11-17-go-infra-rr/03-修复后-order.log)（同时运行结算用例）；买家网关全包见 [03-修复后-buyer-gateway.log](../../../eval/verification/2026-11-17-go-infra-rr/03-修复后-buyer-gateway.log) |
| 第 2 条 | [02-修复前-order.log](../../../eval/verification/2026-11-17-go-infra-rr/02-修复前-order.log)：两个子场景都返回“落单失败…复查失败 context deadline exceeded”，预占和锁券都没有退回；已落单的场景也拿不到交易单。Reserve 超时后，预占仍被占用（held=1，left=4） | [02-修复后-order-定向.log](../../../eval/verification/2026-11-17-go-infra-rr/02-修复后-order-定向.log)：新用例，以及秒杀重投、同键并发只释放输家、锁券失败退回、幂等等回归用例 |
| 第 1 条 | [01-修复前-mq.log](../../../eval/verification/2026-11-17-go-infra-rr/01-修复前-mq.log)：第 16 次投递没有写死信、没有确认，只调整了不可见时间（`死信 [] 确认 0 退避 [1m0s 30m0s 30m0s]`） | [01-修复后-mq.log](../../../eval/verification/2026-11-17-go-infra-rr/01-修复后-mq.log) |

第 2 条测试的构造方式：替身库存在预占成功后，用另一条连接插入同一交易号和请求号的交易单，但暂不提交。这样，`writeTrade` 写交易单时会等待唯一键锁，直到调用方 1.5 秒截止时间到达。截止后 300 毫秒，再回滚这条插入（模拟没有落单），或提交它（模拟 COMMIT 已生效但响应丢失）。测试断言：没有落单时，本次交易号的预占立即释放，锁券立即解除；已落单时返回该单，预占和锁券都不动。Reserve 超时场景使用按交易号幂等的活动池替身：预占已经提交，但返回 `DeadlineExceeded`；测试断言该交易号会被立即释放，库存回到原值。

第 1 条测试通过反射写入 SDK 未导出的 `deliveryAttempt` 字段，构造第 N 次投递，并复用原有的 `fakeSimpleConsumer`。

### 最终回归（`b22d033`）

| 范围 | 证据 | 结果 |
|---|---|---|
| `go build ./...`；mq、rpc、runtime、order、买家网关的 `go vet` | [90-最终-build-vet.log](../../../eval/verification/2026-11-17-go-infra-rr/90-最终-build-vet.log) | 通过 |
| pkg/mq `go test -race -p 1 -count=1` | [91-最终-test-pkg-mq.log](../../../eval/verification/2026-11-17-go-infra-rr/91-最终-test-pkg-mq.log) | 通过；真实 RocketMQ 用例跳过 |
| pkg/rpc 同上 | [91-最终-test-pkg-rpc.log](../../../eval/verification/2026-11-17-go-infra-rr/91-最终-test-pkg-rpc.log) | 通过 |
| 买家网关同上 | [91-最终-test-gateways-buyer-gateway.log](../../../eval/verification/2026-11-17-go-infra-rr/91-最终-test-gateways-buyer-gateway.log) | 通过 |
| order 同上（首次） | [91-最终-test-services-order-环境失败-磁盘写满.log](../../../eval/verification/2026-11-17-go-infra-rr/91-最终-test-services-order-环境失败-磁盘写满.log) | **未通过（环境问题）**：机器磁盘写满，测试 MySQL 建表报 `disk is full`，随后 Docker Desktop 停止，后续用例都连接被拒 |
| order 同上（Docker 恢复后复跑，`46c18d8`，代码与 `b22d033` 相同） | [92-复跑-test-services-order.log](../../../eval/verification/2026-11-17-go-infra-rr/92-复跑-test-services-order.log) | 通过，39 个顶层用例，516.9 秒 |

`pkg/runtime` 的代码没有改动，只做了 vet，没有单独运行测试。

## 阶段失败与调整

- **重试预算的取舍**：没有调整间隔，也没有给顺序消息单独设置更高的上限。顺序消息仍在约 13 分钟后进入死信（10+20+40+60×12 秒，共 790 秒）；普通消息约 4.2 小时后进入死信（15150 秒）。考虑过两个方案：
  - 把顺序消息封顶改为 5 分钟，耗尽约需 55 分钟；
  - 把顺序消息上限提高到 64 次，耗尽约需 61 分钟。

  两个方案都没有采用，原因如下：
  - RocketMQ 5.3.3 的 pop 顺序消费按队列阻塞，每个主题 8 个队列。一条失败消息会挡住同一队列中其他交易的消息，约占该主题在这个消费组流量的 1/8。阻塞越久，受影响的交易越多。
  - 最关键的 `payment.succeeded` 即使卡住超过 30 分钟，也会遇上 `vc_order_delay` 关单，之后进入“关单后到账”死信。因此，超过 30 分钟的预算对这个场景帮助不大。
  - 关键在于不能无声丢失。现在消息会进入 `mq_dead_letter`，触发“死信 > 0”告警（docs/platform/11 §3.4），由运营处理。
  - 代价是：下游故障超过约 13 分钟时，期间失败的顺序消息都会进入死信，需要人工处理或重放；而重放接口尚未实现，见“未完成项”。
- 在 `b22d033` 上运行 order 全包测试时，机器磁盘写满：`TestInsufficientSkuIDsAreStrings` 执行迁移时报 `disk is full`，Docker Desktop 随后停止，其余用例都报连接被拒。这是环境故障，没有据此修改代码；原始输出保留为失败样本。Docker 恢复后（磁盘剩余约 10G），在 `46c18d8` 上复跑 order 全包测试，结果通过，见 `92-复跑-test-services-order.log`。
- 第 2 条测试最初考虑在替身中直接调用 `cancel()`。后来改为用真实行锁让 `writeTrade` 等到截止时间，这样能同时覆盖“没有落单”和“提交已生效但响应丢失”两种结局。
- 第 2 条修复前，已落单的场景也返回了 `OUTCOME_UNKNOWN`。这一步没有误放预占，但买家拿不到已经建好的交易单。修复后，接口直接返回该交易单。

## 启用与回滚

- 没有迁移，没有新增配置，也没有修改 `.env`。`topics.sh` 只修改了注释，`-r 16` 保持不变。
- 发布：order 与依赖 `pkg/rpc` 的网关可以分别上线。上线顺序没有要求：旧客户端解码新服务端返回的字符串 `sku_ids` 没有问题；新客户端把旧服务端返回的数字解码为 `json.Number`，网关输出 JSON 时仍是数字。
- 所有消费者进程都要用新版本重新构建，才会启用“重试耗尽写死信”。
- 回滚：直接回退对应提交即可。回退第 1 条后，重试耗尽的消息会重新进入 `%DLQ%{group}`。这段时间写入 `mq_dead_letter` 的记录会保留，可以照常查看。

## 未完成项

- **死信重放接口未实现**：A-OPS-02/03 只存在于前端模拟层，Go 侧没有重放接口。见 [2026-11-16 支付与消费审阅修复](../2026-11-16/Go审阅修复-支付与消费.md) 的“未完成”。死信表保存了完整的消息外壳，`message_key` 为 `event_id`。下游按事件 ID 去重，所以“重试耗尽”的消息按原主题重新投递是安全的，但目前只能人工操作。死信表没有保存 message group；重放顺序消息时，需要从载荷中的 `trade_no` 等字段恢复分区键。本轮没有给死信表加列，以免超出最小修改范围。
- broker 是否按 `retryMaxTimes + 1` 计算最大投递次数，只依据 5.3.3 源码推断，没有在真实 RocketMQ 上验证。如果实际是 16 次，写死信失败时就不会有第 17 次投递来补写，消息会进入 `%DLQ%`。正常情况下，第 16 次写死信成功不受这一点影响。
- 如果 `Reserve` 或 `Lock` 请求晚于 `Release` 或 `Unlock` 到达库存或营销服务并提交，仍会遗留预占或锁券，只能等过期兜底回收。这个窗口较小：服务端 ctx 带有 TTHeader 传来的截止时间，而且对同一行的加锁读会等待未提交的插入。
- 复查本身失败（数据库在 5 秒内不可用）时，仍然返回 `OUTCOME_UNKNOWN` 且不释放，依赖库存过期兜底。这是有意保留的行为：无法确认是否已落单时，不能释放。
- 没有做多服务端到端联调，也没有在真实 RocketMQ 上验证死信路径。

## 关联版本

`281b38c`（第 3 条）、`4b5280e`（第 2 条）、`b22d033`（第 1 条）；改动记录为其后一个提交。基线为 `43aa076`。
