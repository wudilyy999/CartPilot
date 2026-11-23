# Go 秒杀后端接线

前序记录：[Go 买家营销与秒杀路由](Go买家营销与秒杀路由.md)（路由与审阅修复，当时“秒杀后端尚未在 marketing 进程中接线”）。

## 需求

秒杀的 Redis 预扣、预约落库与定时任务此前只存在于 marketing 服务代码中，没有进程接线；order 也不消费 `flashsale.reserved`，抢到名额后不会生成订单。本次把整条链路接通：

1. 抢到名额后，order 按预约生成订单，库存只占活动库存池（不动普通库存）。
2. 一个预约只能有一个结局：要么建单，要么判定失败并退回名额；重复或并发投递不能建出两单。
3. 取资格前做风控：黑名单、新注册账号、同设备 / 同 IP 账号过多。
4. marketing 进程接上 Redis、库存池、用户资料、消息订阅与秒杀定时任务。

## 具体变更

**order（`ccc7a61`）**

- `services/order/internal/service/flash.go`：`flashReserved` 消费 `vc_flash`/`reserved`。
  - 边界校验：预约号为 64 位十六进制，各 ID 为正数，`qty > 0`，`stock_source == "flash"`，支付期限 1–1800 秒；不合法直接转死信（`mq.ErrPermanent`）。
  - 已登记过该预约（`consumed_message('cg_order', reservation_id)`）直接返回。
  - 商品快照取 product `GetSkus`（店铺、标题、规格、图片、佣金率），收货地址取预约绑定的地址并按买家加密。运费与普通下单一致：满 99 元包邮，否则 8 元；`source=flash`。
  - 重试不会成功的失败写 `flashsale.failed`：商品不存在 `ITEM_UNAVAILABLE`、地址已删除 `ADDRESS_UNAVAILABLE`、活动池不足 `STOCK_POOL`。登记与失败消息同一事务（`outbox.Consume`，键为预约号）。
  - 其他错误（超时、依赖不可用）原样返回，由消费层重投，不判定失败。
- `service.go`：`CreateTrade` 改为委托 `createTrade(ctx, req, flash)`。
  - 秒杀单的支付截止与库存预占过期取预约携带的期限；预占项带 `ActSkuId`，inventory 按活动池条件更新。
  - `writeTrade` 在同一事务里先登记 `consumed_message('cg_order', reservation_id)`，重复则 `errFlashDecided`；写订单行 `stock_source`（normal / flash）；写 `vc_flash`/`created`（`reservation_id`、`trade_no`）。
  - `errFlashDecided` 与幂等键竞争一样先按请求号找已建订单，找不到就返回错误；外层随即释放本次预占。
- `events.go`：`HandleEvent` 把 `flashsale.reserved` 交给 `flashReserved`。
- `cmd/main.go`：outbox 增加 `vc_flash` 主题；`cg_order` 订阅 `vc_flash`/`reserved`。
- 买家网关 `flash.go`：预约失败原因补上三种下单阶段原因的中文提示。

**marketing（`6ed5396`）**

- `services/marketing/internal/service/flash_risk.go`：`FlashRisk` 实现取资格前的风控，按顺序：
  1. 黑名单 Set `{prefix}risk:block:{user|device|ip}`（运营写入）→ 403 `FLASH_RISK_BLOCKED`；
  2. 注册不满 24 小时（读 user 服务 `member_since_ms`）→ 403 `FLASH_ACCOUNT_TOO_NEW`；
  3. 一小时内同一设备最多 3 个账号、同一 IP 最多 10 个账号（Lua 原子登记，已登记账号重复取资格不占名额）→ 403 `FLASH_DEVICE_CROWDED`。
- `cmd/main.go`：
  - 新增必填 `REDIS_ADDR`，可选 `REDIS_PASSWORD_FILE`、`REDIS_PREFIX`（默认 `vc:`）、`INVENTORY_SERVICE_ADDR`（默认 `127.0.0.1:8891`）、`USER_SERVICE_ADDR`（默认 `127.0.0.1:8888`）。
  - 装配 `service.NewFlash`（Redis、inventory 活动池客户端、风控）。Redis 加入健康检查与停机。
  - `cg_marketing` 订阅 `vc_flash`/`created || failed`。
  - `runtime.StartJob` 每 10 秒运行 `RunFlashJobs`（选主执行：划拨续跑、预热、结束归还、对账）。

**文档（本记录所在提交）**

- `docs/platform/08` §4.4 建单与单一结局、失败原因；§4.6 风控规则（标明“请求间隔过于规律”尚未实现）。
- `docs/platform/10`：`vc_flash` 行列出 reserved / created / failed / frozen 及载荷。
- `docs/platform/04`：秒杀错误码补 403 风控码。

库存池（inventory `d96ce14`）在本记录之前已提交，本次只是接上。

## 验证方式与证据

均为本机真实 MySQL 8.4 / Redis 8.2 测试容器，`-race`。证据目录：[2026-11-17-go-flash-wiring](../../../eval/verification/2026-11-17-go-flash-wiring/)，内容指纹见 [内容指纹-SHA256.txt](../../../eval/verification/2026-11-17-go-flash-wiring/内容指纹-SHA256.txt)。

| 范围 | 证据 | 结果 |
|---|---|---|
| inventory 活动库存池（`d96ce14`） | [inventory-flash-1.txt](../../../eval/verification/2026-11-17-go-flash-wiring/inventory-flash-1.txt) | 通过 |
| order 秒杀建单 3 个用例：建单与库存只占活动池、三种失败原因各发一次失败消息、并发与重投只建一单 | [order-flash-2.txt](../../../eval/verification/2026-11-17-go-flash-wiring/order-flash-2.txt) | 通过 |
| marketing 风控 `TestFlashRisk` | [marketing-risk-1.txt](../../../eval/verification/2026-11-17-go-flash-wiring/marketing-risk-1.txt) | 通过 |
| order、marketing 全部测试（`-p 1`） | [flash-wiring-order-marketing.txt](../../../eval/verification/2026-11-17-go-flash-wiring/flash-wiring-order-marketing.txt) | order 830 秒、marketing 49 秒，均通过 |
| 买家网关 | [flash-wiring-gateway.txt](../../../eval/verification/2026-11-17-go-flash-wiring/flash-wiring-gateway.txt) | 通过 |

未验证：多进程真实消息投递（RocketMQ 到 order 再回到 marketing）尚未在 compose 中端到端跑过，留到最终联调。

## 阶段失败与调整

- 第一次运行 order 秒杀用例出现 DATA RACE：[order-flash-1.txt](../../../eval/verification/2026-11-17-go-flash-wiring/order-flash-1.txt)。原因在测试替身 `fakeStock`，并发投递时多个协程同时写它的 map（`Release`）；业务代码没有共享状态。给替身加互斥锁后通过（order-flash-2）。

## 启用与回滚

- 发布顺序：inventory（`d96ce14`，活动池）→ order → marketing。order 先上线才能消费 `reserved`；marketing 先上线会让预约堆在队列里直到 order 就绪。
- marketing 现在启动必须提供 `REDIS_ADDR`，并且 inventory、user 服务可达；原先只需要 MySQL。
- 回滚：先回退 marketing（不再产生预约、不再运行秒杀任务、不再订阅建单结果），再回退 order。已建的秒杀订单仍是普通订单数据，`stock_source=flash` 字段保留。

## 未完成项

- 风控“请求间隔过于规律”（风险事件）未实现，文档已标注。
- 运营写黑名单的接口（A-RISK-02）随运营网关实现。
- 多服务端到端联调未做。

## 关联版本

`ccc7a61`（order）、`6ed5396`（marketing）；文档与本记录为其后一个提交。依赖 inventory `d96ce14` 与秒杀审阅修复 `7678368`。


## 审阅修复（第1轮）

对秒杀链路审阅发现的 1 个 P0 和 5 个 P1 逐条修复。每条都先写能复现问题的测试，在修复前的代码上运行并保存失败输出，修复后再运行确认通过。均为本机真实 MySQL 8.4 / Redis 8.2 测试容器。原始输出在 [2026-11-17-go-flash-fix1](../../../eval/verification/2026-11-17-go-flash-fix1/)，内容指纹见 [内容指纹-SHA256.txt](../../../eval/verification/2026-11-17-go-flash-fix1/内容指纹-SHA256.txt)。基线为 `1774f09`。

### P0 报名被库存服务拒绝后永久卡在 allocating（`5e8bdac`）

- 问题：`RegisterFlash` 先把活动写成 `allocating` 再调用库存 `AllocateFlash`。库存因可售不足、店铺不符等业务原因拒绝时，这一行永远停在 allocating：同参数重试仍失败，改参数被判 `IDEMPOTENCY_KEY_REUSED`，`DecideFlash` 只处理 pending。`RunFlashJobs` 每轮先执行 `ResumeTransfers`，遇到它就直接返回，所有活动的转运、预热、回补和结束归还全部停摆。
- 触发条件：商家报名数量超过普通可售，或报名店铺与商品不符。
- 修复：
  - 迁移 `0006_flash_rejected` 给 `flash_activity_sku` 加 `reason`。
  - 划拨在活动行锁事务内执行。库存服务返回不可重试的业务错误（`*errs.Error` 且状态码小于 500）时，活动转为终态 `rejected`，`reason` 记库存错误码，业务错误返回给调用方。可重试错误保持 allocating，由定时任务按同一幂等键重试。
  - 被拒绝的报名允许商家修改参数后重新报名：原行改回 allocating 并更新参数。查询和抢购把 rejected 当作不存在。
- 测试：`TestFlashAllocationRejectedIsTerminal`。修复前 [p0-before.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p0-before.txt) 中状态仍为 allocating，`reason` 列不存在；修复后 [p0-after.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p0-after.txt) 中 marketing 的 `TestFlash*` 全部通过。

### P1 一个坏活动挡住整轮定时任务（`ff4b01d`）

- 问题：`RunFlashJobs` 循环中任一活动报错就结束整轮。活动按 id 升序处理，坏活动会一直挡住后面的活动，例如 `EndFlash` 对账失败、Redis 预约流丢失后 XAUTOCLAIM 报 NOGROUP、活动 meta 缺失。`EndFlash` 返回“处理中”时，原代码在 `flash_jobs.go:257` 直接忽略。
- 修复：
  - `ResumeTransfers` 与 `RunFlashJobs` 按活动隔离错误：单个活动出错时记录错误并继续处理其他活动，整轮结束后用 `errors.Join` 汇总返回。`EndFlash` 的“处理中”也计入汇总。
  - 每个活动先对账，再转运。对账发现 meta 缺失时沿用原冻结机制。转运遇到 NOGROUP 时，关闭 Redis 入口、把活动落库为 frozen，并写冻结告警 `STREAM_MISSING`。两种冻结都会记 Error 日志。
  - `NewFlash` 增加日志参数。
- 测试：`TestFlashJobsIsolateBrokenActivities`。修复前 [p2-before.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p2-before.txt) 只返回第一个错误，后面的正常活动没有转运，也没有冻结和告警。修复后 [p2-after-1.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p2-after-1.txt) 通过，marketing 全包测试见 [p2-after-marketing.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p2-after-marketing.txt)。

### P1 订单事件按 trade_no 查预约导致全表扫描（`ca0ee0d`）

- 问题：每个订单的 paid/closed 事件都会执行 `WHERE trade_no=?`，但唯一索引建在生成列 `trade_key`（`NULLIF(trade_no,'')`）上，因此这条等值查询用不上索引。
- 修复：改为查询 `trade_key=?`，入参与原来相同。`trade_no` 为空串时 `trade_key` 为 NULL，等值比较不会命中，结果与原来一致。没有新增迁移。
- 测试：`TestFlashByTradeQueryUsesIndex` 用 `EXPLAIN` 断言 `key=uk_trade`。修复前 [p5-before.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p5-before.txt) 中 key 为空、`type=ALL`、rows=50；修复后见 [p5-after.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p5-after.txt)。

### P1 秒杀单每次投递换新交易号，重投拿不到库存（`96764cd`、`67c0e3c`）

- 问题：每次投递秒杀建单都会生成新的 `trade_no`，而库存预占只按 `trade_no` 去重。如果上次预占已经提交但响应超时、退回失败，或者同一预约被并发重投，遗留预占要约 15 分钟后才释放。活动 total 小于 100 时安全余量为 0，重投必然拿不到库存，最终被判为永久的 `STOCK_POOL` 失败。
- 修复：
  - order 新增迁移 `0009_flash_trade`，以 `reservation_id` 为主键保存 `trade_no`。和 `consumed_message` 一样，每个物理库一张表，经买家分片访问。
  - `flashReserved` 先生成带买家基因的候选交易号，执行 `INSERT … ON DUPLICATE KEY UPDATE` 后读回最终交易号。之后每次投递都使用这个交易号，库存预占按交易号幂等命中。交易号带买家基因，`router.ByNo` 会把它路由回买家分片，测试中也做了断言。
  - 秒杀单落单出错但结局未定时，保留预占，留给重投命中；只有已判定结局（`errFlashDecided`）才退回。
  - 如果同号预占已被库存过期兜底释放，`Reserve` 会返回 `IDEMPOTENCY_KEY_REUSED`，此时按 `STOCK_POOL` 判定失败，营销随后回补名额。
  - inventory：同一交易号并发预占时，`INSERT` 撞主键原先返回幂等冲突，现在返回可重试的“处理中”（`errs.IdempotencyInFlight`）。
- 取舍：选择“订单库保存预约号到交易号的映射”，没有从预约号确定性派生交易号。交易号为 28 位，并含有时间段，`ParseGene` 会校验其中的时间；派生方案需要伪造时间段或修改号段规则，比一张映射表更复杂。映射表的代价是多一次写入和一次读取，并占用一张随预约增长的表；表上暂时没有清理任务。
- 测试：
  - order `TestFlashRedeliveryReusesTradeNo`：修复前 [p3-before.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p3-before.txt) 中两次投递使用了两个不同的交易号，结果判为 `STOCK_POOL`；修复后 [p3-after.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p3-after.txt) 通过。
  - inventory `TestFlashReserveConcurrentSameTrade`：修复前 [p3-inventory-before.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p3-inventory-before.txt) 出现 70 次 `IDEMPOTENCY_KEY_REUSED`；修复后 [p3-inventory-after.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p3-inventory-after.txt) 中 inventory 全包通过，单测重复 10 次的结果见 [p3-inventory-repeat10.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p3-inventory-repeat10.txt)。
- 顺带修复一个原有偶发失败：`TestFlashReserveGateAndClose` 原先固定重放 TFA 单号，但并发下抢到名额的不一定是它。现改为重放实际抢到名额的交易。在修复前的代码上执行 `-count=10`，10 次中失败 2 次，见 [inventory-gate-flaky-head.txt](../../../eval/verification/2026-11-17-go-flash-fix1/inventory-gate-flaky-head.txt)。修复后第一次跑 inventory 全包也碰到过这个偶发失败，但那份输出被第二次运行覆盖，原始记录已丢失。

### P1 预约流每 10 秒只转运 100 条（`94ef510`、`d6b19b4`）

- 问题：预约流只靠每 10 秒一次的 `RunFlashJobs` 转运，每个活动每轮最多 100 条，单个商品的转运上限约为每秒 10 单。
- 修复：
  - `flashJob` 按每批 100 条循环调用 `TransferFlash`，直到读空或单活动单轮满 8 秒。`TransferFlash` 内部保留 XAUTOCLAIM 兜底认领。
  - `RunFlashJobs` 用 `errgroup` 并行处理各活动，并发上限为 8；错误仍按活动隔离汇总。
  - marketing 定时任务周期从 10 秒改为 1 秒。
- 测试：`TestFlashJobsDrainBacklogInOneRound` 让 350 条积压在一轮内全部落库。修复前 [p4-before.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p4-before.txt) 只转运了 100 条；修复后 [p4-after-1.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p4-after-1.txt) 通过，marketing 全包带 `-race` 的结果见 [p4-after-marketing.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p4-after-marketing.txt)，44 个用例全部通过。
- 阶段失败：在 `67ae8f8` 上复跑时，机器负载较高，一轮 8 秒只转运了 300 条，第二次一轮只有 100 条，见 [p6-marketing-after.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p6-marketing-after.txt) 和 [p6-marketing-after-2.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p6-marketing-after-2.txt)。这是测试依赖机器速度造成的，业务逻辑按设计在到时后停止。`d6b19b4` 把单轮上限改为包级变量，测试中调到 1 分钟，只验证“读空才停”；生产值仍为 8 秒。复测通过，见 [p4-after-budget.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p4-after-budget.txt)。
- 取舍：每秒一轮时，每个进行中的活动每秒都会对账一次。对账要读出该活动的全部预约，并在 Redis 中逐条核对，活动越大，成本越高。本轮没有做压测，大活动下的耗时仍然未知。

### P1 订单侧 reserved 进死信后预约永久排队（`67ae8f8`）

- 问题：order 侧的 `reserved` 消息重试耗尽后会进入死信，此后 created 和 failed 都不会再来，预约永久停在 queued。`EndFlash` 会一直处于“处理中”，活动池不归还，Redis 名额也不回补。原来 `flash_jobs.go:257` 还会静默忽略这个处理中状态，已在 `ff4b01d` 中改为汇总返回。
- 修复：
  - `order.thrift` 新增 `FlashOutcome GetFlashOutcome(1: FlashOutcomeReq req)`，请求包含 `reservation_id` 和 `buyer_id`，返回 `status`（`created` / `failed` / `unknown`）、`trade_no` 与 `reason`。Kitex 代码已重新生成。
  - order 在买家分片查询 `consumed_message('cg_order', reservation_id)`：没有登记时返回 unknown；有登记且能按预约号找到交易单时返回 created 和交易号；其余情况返回 failed 和原因。新增迁移 `0010_flash_failure`，失败路径与结局登记在同一事务中写入原因。只在接口边界校验预约号（64 位十六进制）和买家 ID。
  - marketing 在每轮转运后核实排队超过 2 分钟的预约，每条预约每 2 分钟最多核实一次；迁移 `0007_flash_checked` 新增 `checked_at`。
    - created 或 failed：在活动行锁内按 `flashsale.created` 或 `flashsale.failed` 推进；失败会退回配额并回补名额。
    - unknown：用库中的预约和活动重建载荷，重新写 outbox 发送 `reserved`。预约号不变，订单侧按预约号幂等处理。排队超过 10 分钟仍为 unknown 时记 Error 日志。
  - marketing cmd 注入 order 客户端，新增环境变量 `ORDER_SERVICE_ADDR`，默认 `127.0.0.1:8892`，与买家网关一致。
- 测试：
  - order `TestGetFlashOutcome` 覆盖 created、failed、unknown 和非法参数。修复前 [p6-order-before.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p6-order-before.txt) 编译失败，因为接口还不存在；修复后 [p6-order-after.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p6-order-after.txt) 中 order 的秒杀测试全部通过。
  - marketing `TestFlashJobsSettleStaleQueued` 覆盖三种结局、未超时不核实、2 分钟内不重复重发，以及 Error 日志。修复前 [p6-marketing-before.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p6-marketing-before.txt) 中没有重发，也没有告警；修复后该用例在 [p6-marketing-after.txt](../../../eval/verification/2026-11-17-go-flash-fix1/p6-marketing-after.txt) 中通过，同文件里的另一个失败见上一节“阶段失败”。修复前的失败测试只包含 unknown 和告警场景，created 与 failed 两个分支是在实现时一并补进同一个测试的，没有单独的修复前失败记录。
- 取舍：失败原因单独建表保存，没有从 outbox 读取，因为 outbox 投递后会被清理。`consumed_message` 与 `flash_failure` 目前都没有清理任务。

### 最终回归（`d6b19b4`）

| 范围 | 证据 | 结果 |
|---|---|---|
| `go build ./...`；marketing、order、inventory、买家网关与 `api/gen/order` 的 `go vet` | [final-build-vet.txt](../../../eval/verification/2026-11-17-go-flash-fix1/final-build-vet.txt) | 通过 |
| marketing `go test -race -p 1 -count=1` | [final-marketing.txt](../../../eval/verification/2026-11-17-go-flash-fix1/final-marketing.txt) | 通过，45 个用例，194.7 秒 |
| inventory 同上 | [final-inventory.txt](../../../eval/verification/2026-11-17-go-flash-fix1/final-inventory.txt) | 通过，18 个用例，32.6 秒 |
| order 同上 | [final-order.txt](../../../eval/verification/2026-11-17-go-flash-fix1/final-order.txt) | 通过，36 个用例，720.0 秒 |
| 买家网关同上 | [final-buyer-gateway.txt](../../../eval/verification/2026-11-17-go-flash-fix1/final-buyer-gateway.txt) | 通过，45 个用例，10.1 秒 |

### 启用与回滚

- 迁移：marketing `0006`（活动 `reason`）、`0007`（预约 `checked_at`）；order `0009`（`flash_trade`）、`0010`（`flash_failure`）。均为加列或加表，并带 down。
- 发布顺序：inventory → order（先执行迁移，并提供 `GetFlashOutcome`）→ marketing。如果 marketing 先上线，核实排队预约时调用 order 会失败；该错误按活动汇总返回，不影响转运。
- marketing 新增可选环境变量 `ORDER_SERVICE_ADDR`（默认 `127.0.0.1:8892`），定时任务周期改为 1 秒。
- 回滚：先回退 marketing，再回退 order，最后回退 inventory。down 迁移会删除 `reason`、`checked_at` 列以及 `flash_trade`、`flash_failure` 表。回退 order 后，同一预约重投会重新生成交易号，问题回到修复前的状态。

### 未完成项

- 多服务端到端联调没有做，包括 RocketMQ 死信后由兜底重发 reserved。
- 每秒对账在大活动下的耗时没有压测，结果未知。
- `flash_trade`、`flash_failure`、`consumed_message` 都没有清理任务。
- 秒杀单落单出错时会保留预占；如果后续一直没有重投成功，要等库存预占过期兜底（建单期限加 5 分钟）后才会释放。

### 关联版本

`5e8bdac`、`ff4b01d`、`ca0ee0d`、`96764cd`、`67c0e3c`、`94ef510`、`67ae8f8`、`d6b19b4`；文档为其后一个提交。

