# Go 订单关单与支付同步裁决

## 需求与计划

在基线 `219e710` 修复已付款交易被误关：`Notify` 已把支付单改为成功并写入 outbox；如果 `payment.succeeded` 延迟、进死信或未被 order 消费，超时关单和买家取消原先仍把订单当作待付款并释放库存。验证目标是付款与关单只有一个先提交；支付先提交时 order 补记已付；关单先提交时阻止新建支付，保留迟到回调待退款规则；结果不确定时保留订单和预占，扫描遇到坏单后继续并重试。不修改营销、结算、消息公共层和售后实现，也不改 `.env`。

承接 [支付与消息消费修复](../2026-11-16/Go审阅修复-支付与消费.md) 里 11-17 记录的关单竞争窗口，以及 [消息重试及下单补偿修复](../2026-11-17/Go审阅修复-消息重试耗尽与下单超时补偿.md) 里的真实投递待验证项。

## 实现

- `GetActiveByTrade` 是网关用的只读查询，先查支付中，否则取最近一单；查询成功也不能阻止后续支付。原 `CreatePayment` 先读关单标记，再试图锁住支付单；连接用 READ COMMITTED，无支付行时不能依靠间隙锁。原 `ClosePayment` 只按支付单号把 paying 改为 closed，允许同交易重新发起支付；保留该语义。
- payment 新增 `FenceTradeClose`。按交易号新增持久行锁，每个进入支付或关单流程的交易最多保留一行，不改变原有 `trade_closed` 的含义。创建支付、已验签回调、同步关单和旧 `order.closed` 消费先拿同一把锁。已有成功支付时返回支付凭证，不写关单标记；没有成功支付时，在同一事务写入 `trade_closed` 并关闭支付中单，即使没有支付单也阻止后续创建。成功回调仍同事务写 `payment.succeeded`；关单后到达的有效回调仍写 `late_credit`，不发成功事件。兼容旧 `order.closed` 给历史已关闭交易的到账标记。没有接入真实支付通道查询或新增自动退款。
- order 的 `CloseTrade`、延迟消息、`CloseOverdue` 和买家取消统一走同步裁决。本地锁住待付款交易并检查截止时间或已有授权路径后调用 payment。裁决超时或异常时不提交关单、不发 `order.closed`、不释放库存；已有支付时走既有 `markPaid`，保留金额校验、同支付单幂等以及关闭后到账/重复扣款核对规则。买家取消返回 409 已付款；已付和幂等空操作不计为扫描关单。扫描以截止时间、交易号分页，本轮越过失败单，下轮从头重试。
- 关单必须先提交 payment 栅栏才允许 order 提交，所以存在 payment 已确认关单、order 写入未提交或响应丢失的窗口。这时保留库存并禁止新建支付；重试使用同一交易号取得同一结果。买家可重试取消；未重试的待付款单会在到期后由扫描收敛。扫描单批取数有上限，一轮可跨页；积压期间一轮耗时可能增加。

关键源码：[支付栅栏](../../../services/payment/internal/service/trade_close.go)、[新建支付与回调](../../../services/payment/internal/service/service.go)、[旧关单事件](../../../services/payment/internal/service/events.go)、[订单状态与扫描](../../../services/order/internal/service/service.go)、[RPC 定义](../../../api/idl/payment.thrift)、[order 接线](../../../services/order/cmd/main.go)。

## 回归与实际执行

均使用 Go 1.27.3 和独立 Go 构建缓存。以下原始日志、临时测试补丁与源码指纹只保留在本地 `eval/verification/`，不随 Git 提交；链接用于本工作区复核。

- 基线对照：从 `219e710` 取原 order 业务源码，通过 Go overlay 只补测试注入所需的构造参数和字段，关单逻辑不变（[overlay 差异](../../../eval/verification/2026-11-18-go-order-payment-fence/baseline-overlay.diff)）。临时 MySQL 上四条误关入口全部失败，payment 超时场景也暴露了旧逻辑仍然取消成功：[原始失败](../../../eval/verification/2026-11-18-go-order-payment-fence/baseline-order.txt)。
- 首轮：`go test -race -p 1 -count=1 -v ./services/payment/... ./services/order/...`。payment 12 个顶层用例全部通过；order 的磁盘版临时 MySQL 逐用例创建 64 个分片耗时过长（即使调整[仅测试容器的刷写参数](../../../eval/verification/2026-11-18-go-order-payment-fence/mysql-temp-tuning.txt)），主动中止后切换临时库（[原始输出](../../../eval/verification/2026-11-18-go-order-payment-fence/mysql-race.txt)、[切换说明](../../../eval/verification/2026-11-18-go-order-payment-fence/full-order-switch.txt)）。
- order 专项：`go test -race -count=1 -v -overlay=<临时配置> -run 'Test(Close|Cancel|BuyerClose|PaidClose|PaymentAndTimeout|OutboxEvents|MarkPaid)' ./services/order/internal/service`，全部通过（[原始输出](../../../eval/verification/2026-11-18-go-order-payment-fence/order-focused-mysql.txt)）。order 全量：`go test -race -p 1 -count=1 -v -overlay=<临时配置> ./services/order/...`，41 个顶层用例通过（118.830 秒）（[原始输出](../../../eval/verification/2026-11-18-go-order-payment-fence/order-full-mysql.txt)）。overlay 仅调整 [testkit 的临时 MySQL 容器存储与刷写](../../../eval/verification/2026-11-18-go-order-payment-fence/mysql-fixture-overlay.diff)，待测业务源码不变；原有结算测试还使用临时 Redis，均未连接业务库。
- MySQL 非默认设置：原有 testkit 用 `READ COMMITTED`、`max_connections=1000`，应用连接设为 UTC。磁盘版 order 首轮与基线两个测试容器在运行中调整为 `innodb_flush_log_at_trx_commit=2`、`sync_binlog=0`；payment 全量已先跑完，未作这两项调整。最终 order 专项和全量重跑使用 3 GiB 内存盘、禁用 binlog（`--skip-log-bin`）、`innodb_flush_log_at_trx_commit=2`，未改变事务隔离。这些设置仅用于一次性容器，不验证崩溃恢复。
- payment 使用实际数据库、签名回调和本机 Kitex 调用检查 RPC 的已付款、支付中、无支付三种结果；另跑 20 轮创建与关单并发、20 轮回调与关单并发。此轮回调竞争均为关单先提交，付款先提交由独立 RPC 用例覆盖。order 使用实际数据库，模拟 payment 响应，覆盖直调、消息超时、扫描和买家取消；检查不释放库存、不出关单事件、支付消息晚到幂等，以及 RPC 不可用时保留旧单、后页继续、恢复后重试。
- 依赖回归：`go test -race -short -count=1 ./api/gen/payment/... ./gateways/buyer-gateway/... ./services/aftersale/... ./pkg/rpc/... ./pkg/mq/...`。第一次因执行环境不允许监听回环端口，`pkg/rpc` 失败（[原始失败](../../../eval/verification/2026-11-18-go-order-payment-fence/dependencies-short.txt)）；允许回环后复测通过（[原始输出](../../../eval/verification/2026-11-18-go-order-payment-fence/dependencies-short-retest.txt)）。未设置真实 MQ 端点，MQ 集成用例未执行。
- 静态检查：`go vet ./services/order/... ./services/payment/... ./gateways/buyer-gateway/... ./services/aftersale/...` 成功；`git diff --check` 通过。证据对应的源码及生成文件见 [SHA-256](../../../eval/verification/2026-11-18-go-order-payment-fence/source.sha256)。

## 外部链路、效果与待办

- 合入 `codex/go-platform` 的提交为 `ce3e1e8`、`3427519`。合入前另用默认 testkit 配置重跑付款并发与订单专项，全部通过。[默认临时库复测](../../../eval/verification/2026-11-18-go-order-payment-fence/recheck-default-mysql.txt)
- Astra Ultra 独立复审 `67bf468`。确认混跑旧版 payment 会绕过交易锁，按下文停写切换执行。迟到回调异常仍可能重复记录，且缺少渠道流水和实收金额供后续对账，此项未修。现有支付接口不能确认关闭单已退款。
- 仍需覆盖 payment 已提交关单凭据但网络丢回包、order 已关闭但买家取消响应丢失两个断点。当前可查询终态，买家取消同键重试可能返回已关闭的冲突。真实通道已扣款但回调在途的情况，需要接入通道查单及关单确认后验收。

- 未运行完整 order/payment/RocketMQ 多进程部署，未连接真实支付通道，也未验证生产库升级或效果；生产误关单率、扫描积压、延迟和真实投递次数均未知。order 可根据 payment 凭证补自己的账，不能代替其他消费者对原消息的恢复。
- **RocketMQ FIFO 投递次数**：5.3.3 在 `-o true -r 16` 下是否真的有第 17 次投递仍是源码推断。可复用 [固定版本 broker 与 proxy](../../../deploy/compose/docker-compose.yml)、[主题及消费组脚本](../../../deploy/compose/rocketmq/topics.sh)、[接真实 broker 的集成骨架](../../../pkg/mq/rocketmq_test.go) 和 [注入死信写失败的单测](../../../pkg/mq/backoff_test.go)。后续用独立 FIFO 测试主题和消费组，记录同一消息每次 `Delivery.Attempt`；分别让第 16 次死信写成功、只失败一次、持续失败，核对 ACK、最终 `%DLQ%` 和同组后一条是否恢复；现有真实集成仅测正常、延迟和永久失败，不能证明 FIFO 重投上限。
- **售后计数**：order 按店铺单对 opened 加一、closed/refunded 减一。若 opened 进死信，后续终态在计数为零时会进死信，非零时可能误减同店铺单的另一笔售后；退款投影也可能被计数失败挡住。短期用已有 outbox 和 `mq_dead_letter` 取原事件，保留事件 ID，以 `order_no` 为顺序键；先核对哪些后继已被确认，必要时从售后源数据重算，不能盲目把 opened 插回末尾。长期按 `as_no` 和状态版本维护投影，终态不减别的售后；另做权威快照对账补漏，继续按 `as_no` 幂等累加退款。回归需覆盖同店铺单两笔售后，其中一笔的 opened 缺失，终态仍能独立核对。可复用 [售后状态与退款汇总逻辑](../../../services/aftersale/internal/service/service.go)、[LatestByItems 等查询](../../../services/aftersale/internal/service/query.go)、[订单消费事务](../../../services/order/internal/service/events.go)、[公共死信入库](../../../pkg/runtime/consumer.go)。`LatestByItems` 仅返回每个订单行最近一张，不能代替订单级全部活跃单和历次退款的快照；Go 侧没有可直接使用的通用死信重放接口。

## 启用、回滚与版本

- 先执行 payment 迁移 0005，排空旧 payment 实例后再启用新 order 的关单路径；旧 payment 的回调没有交易锁，不能混用来验证该保证。新 order 用现有配置键 `PAYMENT_SERVICE_ADDR`，默认 `127.0.0.1:8894`；独立部署时配置为 payment 地址。关单入口切换时也需排空旧 order 实例。
- 如需回滚，先停止新关单流量并核对已写 `trade_closed` 但 order 仍待付款的单，保留标记并优先用新版本重试收敛；再回退 order、payment。停用新 payment 后才可回退 0005，已有 `trade_closed`、支付单和异常记录不删除。旧 order 恢复后原误关风险会恢复。未实际发布或执行生产回滚。
- 基线 `219e710`；payment 实现 `6825673`，order 实现 `67bf468`；本文由后续本地文档提交保存，原始证据仅留在工作区。
