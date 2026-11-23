# Go 售后与退款全链路

前序记录：[Go 商家与售后审阅整合](../2026-11-16/Go商家售后审阅整合.md)（售后状态机与两步资金 Saga 的来源）。分支 `codex/go-aftersale-chain`，基于 `codex/go-platform` 的 `072dab5`，未推送。

## 需求

把买家售后从申请到退款到账、订单侧状态回写串成一条链路（docs/platform/04 §10、05 §6、08 §5、10）：

1. aftersale：买家列表（all / active / finished，游标，每页 10）与商家列表（状态过滤、按处理截止时间排序、页码）；详情带协商记录；买家与商家操作都按主体校验归属；退货运单与退货地址快照落库；创建时复核网关传入的金额上限；状态迁移同事务写 `vc_aftersale`（opened / approved / refunded / closed）；退款 Saga 增加 payment 原路退款步骤；超时自动处理与中断续跑。
2. payment：`Refund`，`refund_no` 唯一，累计不超过实付，重复请求幂等，写退款单与 `payment.refunded`。
3. order：消费售后事件，维护店铺单 `aftersale_status` 与订单行 `refunded_cents`。不改 `api/idl/order.thrift`。
4. buyer-gateway：B-AS-01..07，对齐前端合同与 mock。商家侧路由不在本次范围。

## 具体变更

| 模块 | 变更 | 关键源码 | 提交 |
|---|---|---|---|
| payment | `Refund(trade_no, refund_no, amount_cents, aftersale_no)`：锁住交易的成功支付单使同一交易的退款串行；同号重复请求返回原结果，内容不一致 422 `PAYLOAD_MISMATCH`；累计超过实付 422 `REFUND_EXCEEDED`（details 带 `refundable_cents`）；没有成功支付 422 `TRADE_NOT_PAID`。模拟通道同步成功，`channel_refund_no = "MOCKRF-" + refund_no`；同一事务写 `refund` 表和 `vc_payment:refunded`（`payment.refunded`，分区键 trade_no）。支付单状态不变 | `api/idl/payment.thrift`、`services/payment/internal/service/service.go` `Refund`、`services/payment/migrations/0004_refund.*` | `a18945a` |
| aftersale IDL | 重写：`GetForBuyer` / `GetForShop`、`ListByBuyer`、`ListByShop`（返回 total 与各状态计数）、`LatestByItems`、`SubmitReturn`、`Escalate`、`Close`、`ResumeRefund`；买家操作带 `buyer_id`，商家操作带 `shop_id`；`Aftersale` 增加 trade_no、description、退货地址与运单、协商记录、订单行快照、店铺名；`CreateReq` 增加 trade_no、max_amount_cents、description、line、shop_name。kitex 重新生成 | `api/idl/aftersale.thrift`、`api/gen/aftersale/` | `0eb787f` |
| aftersale 状态机 | 归属不符一律 NotFound。仅退款：同意 → approved（发 approved）→ refunding → Saga → refunded（发 refunded）。退货退款：同意必须带退货地址，存快照，进入 returning，时限 7 天（发 approved）；买家填运单（承运商 ≤32 字，运单号 `^[A-Za-z0-9]{8,20}$`）→ returned，时限 7 天；商家确认收货 → refunding → Saga。拒绝（requested / returned，必填理由）与撤销（requested / returning）发 closed；拒绝后申请介入（note 必填 ≤500 字）→ escalated，重新发 opened，该订单行已有别的进行中售后时 409；平台关闭只允许 requested / escalated / ruled。重复申请改为 409 `AFTERSALE_EXISTS`（对齐 mock，原为 422 `AFTERSALE_IN_PROGRESS`） | `services/aftersale/internal/service/service.go` | `0eb787f` |
| aftersale 金额 | 金额 ≤ 网关传入的上限；事务内锁住该订单行全部售后单，再用“快照实付 − 本服务已退款合计”收紧一次，超出 422 `AMOUNT_EXCEEDED` | 同上 `Create` | `884ad2f` |
| aftersale 事件 | `emit` 与状态迁移同事务写 outbox（新建 outbox 表，`StartOutbox` 投递 `vc_aftersale`），分区键 order_no；data：as_no、order_no、order_item_id、shop_id、buyer_id（字符串）、type、status、amount_cents，opened 另带 merchant_deadline | 同上 `emit`、`services/aftersale/cmd/main.go` | `0eb787f` |
| 退款 Saga | 三步 `freeze_merchant`（settlement `aftersale_freeze`：商家待结算 → 商家冻结）→ `refund_buyer`（payment.Refund，`refund_no = "RF" + as_no`）→ `post_refund_ledger`（settlement `aftersale_refund`：商家冻结 → 退款清算 → 通道清算）。顺序判断：冻结在退款之前，保证钱退给买家前商家资金已锁定；出账在退款之后，只记已发生的退款；三步都按 as_no 幂等，中断只向前重放。沿用执行前 running + 30 秒租约 | 同上 `beginRefund`、`services/aftersale/cmd/main.go` `moneyRefunder` | `0eb787f` |
| 超时 | `SweepTimeouts`：仅退款 requested 到期（48 小时）自动同意并退款；returning 到期关闭；returned 到期自动确认并退款；approved / refunding 超过 1 分钟未推进的续跑 Saga。每类每次最多 200 张；扫描后状态已被推进（409）跳过，其余错误合并返回。`runtime.StartJob("aftersale-timeouts", 1 min)`，etcd 选主。新增索引 `idx_status_deadline` | `services/aftersale/internal/service/timeout.go`、`services/aftersale/migrations/0003_buyer_chain.*` | `0eb787f` |
| aftersale 查询 | 买家列表按 (created_at, as_no) 倒序游标；商家列表进行中的按 deadline 升序在前、已结束的按创建时间倒序，page_size ≤ 50；详情带 `aftersale_log` 时间线（新增 action 列） | `services/aftersale/internal/service/query.go` | `0eb787f` |
| order | `cg_order` 订阅 `vc_aftersale: opened \|\| refunded \|\| closed`。迁移 0008 给 64 张 `shop_order` 表加 `aftersale_active`（进行中售后计数）。opened +1、closed −1（按事件 ID 去重，因为拒绝后申请介入会让同一售后单再次 opened / closed）；refunded −1 并把金额累加到订单行 `refunded_cents`，不超过实付（按 `aftersale.refunded:` + as_no 去重）；随后按计数与各行已退金额重算 `aftersale_status`：in_progress / none / refunded / partially_refunded。计数会变负、订单行不存在或超额时返回 `mq.ErrPermanent` 进死信，不静默跳过 | `services/order/internal/service/events.go` `applyAftersale`、`services/order/migrations/0008_aftersale_active.*`、`services/order/cmd/main.go`（只改订阅行） | `4f03118` |
| buyer-gateway | 新文件 `aftersale.go`：资格按 `order.GetOrder`（本人）计算——paid 只能仅退款，shipped / completed 两种都可；可退 = 实付 − 已退，≤0 时无可选类型；截止 = 完成时间（未完成按下单时间）+ 15 天，过期无可选类型；返回 line（含最近售后单号）、order_no、order_status、active_as_no。order.thrift 没有按订单行查询的接口，先翻本人订单列表（50 条一页，最多 20 页）定位订单号。申请：参数校验与 mock 相同（400 fields），数量 422 `QUANTITY_EXCEEDED`、类型 422 `AFTERSALE_NOT_ALLOWED`，金额上限交给服务复核。详情 / 运单 / 撤销 / 介入 / 列表都以登录买家调用；协商记录最新在前；actions 按 mock 规则；`return_waybill` 为“承运商 运单号”；`merchant_claim` 取最近一次拒绝理由；订单已删除时用申请快照展示。列表 `status=done` 映射为服务的 finished。`app.go` 只加 import、appState 字段与 7 条路由；`main.go` 加 `AFTERSALE_SERVICE_ADDR`（默认 `127.0.0.1:8899`） | `gateways/buyer-gateway/aftersale.go`、`app.go`、`main.go` | `40ada2c` |
| 平台文档 | 04 §10、05 §6、08 §5、09 §7/§8/§10、10 §1/§4 与实现对齐 | `docs/platform/` | `33eed5a` |

## 验证方式与证据

均为本机 Docker 中 testcontainers 启动的真实 MySQL（网关测试用真实 Redis，下游 RPC 为测试替身），`go test -race -p 1 -count=1`。原始输出在 `eval/verification/2026-11-17-go-aftersale/`（被 git 忽略）：

| 阶段 | 结果 | 原始输出 |
|---|---|---|
| 改动前基线 | aftersale、payment 通过（文件头写的是 `83dc676`：该提交只改 `services/order/cmd/main.go`，aftersale 与 payment 代码与 `072dab5` 相同）；order、buyer-gateway 在 `072dab5` 通过 | [baseline-aftersale-payment.txt](../../../eval/verification/2026-11-17-go-aftersale/baseline-aftersale-payment.txt)、[baseline-order-gateway.txt](../../../eval/verification/2026-11-17-go-aftersale/baseline-order-gateway.txt) |
| order 提交前（工作区未提交） | order 全包通过 | [stage-order-race-before-commit.txt](../../../eval/verification/2026-11-17-go-aftersale/stage-order-race-before-commit.txt) |
| 最终（`40ada2c`，代码已全部提交） | `go build ./...`、`go vet`（aftersale / payment / order / buyer-gateway）、`gofmt -l` 无输出 | [after-build-vet.txt](../../../eval/verification/2026-11-17-go-aftersale/after-build-vet.txt) |
| 最终（`40ada2c`） | aftersale 15、payment 10、buyer-gateway 34 个测试通过 | [after-race-aftersale-payment-gateway.txt](../../../eval/verification/2026-11-17-go-aftersale/after-race-aftersale-payment-gateway.txt) |
| 最终（`40ada2c`） | order 30 个测试通过 | [after-race-order.txt](../../../eval/verification/2026-11-17-go-aftersale/after-race-order.txt) |

新增测试覆盖：

- payment：`TestRefundIdempotentAndCapped`（同号重复只记一笔、只发一条事件；内容不一致、累计超额、未支付拒绝）、`TestRefundConcurrent`（不同退款单号争抢同一笔实付累计不超额；同号并发只记一笔）。
- aftersale：`TestRefundOnlyFlow`、`TestReturnRefundFlow`（状态机、地址快照、运单落库、事件与迁移一一对应）、`TestOwnership`（买家 / 商家主体不符均 NotFound）、`TestCreateValidation`、`TestRejectEscalateCancel`、`TestSagaResumeFromFailedStep`（任一步失败停在 refunding 不发 refunded，重放不重做已完成步骤）、`TestConcurrentResumeSingleStepExecution`、`TestResumeReplaysExpiredRunningStep`、`TestResumeRefundStatuses`、`TestCloseAllowedStatuses`、`TestConcurrentCreateDuplicate`、`TestSweepTimeouts`、`TestListByBuyer`、`TestListByShop`、`TestLatestByItems`。
- order：`TestAftersaleEvents`（重复投递与同一售后单换事件 ID 的 refunded 只累加一次；介入导致的 opened → closed → opened；全部退款与部分退款标记；未 opened 就 closed、超额、缺字段、未知事件进死信且不改数据）。
- buyer-gateway：`TestAftersaleEligibility`（paid / shipped / completed、部分已退、15 天截止、全额已退、待付款、active_as_no）、`TestAftersaleEligibilityOwnership`（别人的订单行 404）、`TestCreateAftersale`（5 个字段错误、超数量、超额透传、请求字段、已付款不能退货退款）、`TestAftersaleDetailView`（日志顺序、actions、地址、运单、拒绝理由、别人的售后单 404、订单删除后用快照）、`TestAftersaleBuyerOperations`、`TestListAftersales`。

未验证：真实 RocketMQ 上 `vc_aftersale` / `vc_payment:refunded` 的投递与 `cg_order` 订阅生效；aftersale → settlement / payment 的跨进程调用；从网关申请到退款到账、订单标记回写的端到端流程；前端联调。以上都不能由模块测试代替。

## 阶段失败与调整

- 曾按最初的“顺手”要求提交 `83dc676`（order cmd 改用 `rpc.ServerOptions` / `rpc.ClientOptions`）。收到更正（该项由主线完成）后用 `git reset --keep` 撤回，当前分支对 `services/order/cmd/main.go` 只改了订阅行。基线文件头里的 `83dc676` 即来自这个已撤回的提交。
- `884ad2f` 加入“实付 − 已退款合计”的复核后，`TestRefundOnlyFlow` 中“全额退款后再申请”一段原期望创建成功，改后得到 `AMOUNT_EXCEEDED`。这是新规则的预期结果，测试按新语义改写，不是放宽断言。
- 网关 `app.go` 新增字段后 gofmt 会重排整个 appState 结构体的对齐。为减少与主线冲突，把新字段放在结构体末尾单独一组，`app.go` 只新增 11 行。
- order 全包测试第一次放到后台运行时没有产生输出（会话中断），重新运行后通过（见“order 提交前”）。

## 启用与回滚

> 第二轮审阅修复新增的迁移、发布顺序与存量数据要求，见文末“审阅修复（第二轮）→ 启用与回滚”。以下为第一轮原文。

- 迁移（均有 down）：payment `0004_refund`（新表 refund）、aftersale `0003_buyer_chain`（新增列、索引、outbox 表）、order `0008_aftersale_active`（64 张 shop_order 加列）。先执行迁移，再发布服务。
- 配置：aftersale 新增 `PAYMENT_SERVICE_ADDR`（默认 `127.0.0.1:8894`），已有 `SETTLEMENT_SERVICE_ADDR`；buyer-gateway 新增 `AFTERSALE_SERVICE_ADDR`（默认 `127.0.0.1:8899`）。未改 `.env`。
- 消息：`deploy/compose/rocketmq/topics.sh` 已有 `vc_aftersale` 与 `cg_order`，无需改动；order 的订阅关系随进程启动更新。
- 发布顺序：payment → aftersale → order → buyer-gateway。aftersale 的 IDL 是重写；本仓库内除 aftersale 自身外只有 buyer-gateway 调用它（商家网关接入时需按新 IDL）。
- 回滚：网关去掉 7 条售后路由；order 去掉订阅行中的 `vc_aftersale`（已累加的 `refunded_cents` 与计数保留，重新上线按去重表不会重复累加）；aftersale / payment 回退提交后再执行 down 迁移。outbox 中未投递的售后事件在回滚 aftersale 前应先确认投递完毕。

## 未完成

> 第二轮审阅修复后的状态见文末“审阅修复（第二轮）→ 未完成”（第一条“结算余额”已修复）。以下为第一轮原文。

- 结算余额：订单完成前资金在“平台收款清算”，商家待结算没有余额，`freeze_merchant` 会返回 `INSUFFICIENT_BALANCE`，已付款 / 已发货订单的退款会停在第一步等待重放（超时扫描会每分钟重试）。需要改为从平台收款清算出账，并让 `order.completed` 入账扣除已退金额。这是当前最大的缺口，测试中的 settlement 为替身，没有暴露该问题。
- 商家网关路由（另一位开发者负责）；平台裁决与 ruling 字段（视图不返回 ruling）；库存回补与券退回步骤；`vc_aftersale_delay` 延迟消息（以每分钟扫描代替）；`refund_failed` 事件；真实支付通道的异步退款回调。
- 05 M-ORD-04 发货前检查进行中的仅退款售后：未实现。
- 资格查询成本：网关翻订单列表定位订单行，只覆盖买家最近 1000 笔订单，最坏情况一次资格查询要调用 20 次订单列表；需要 order 提供按订单行查询的接口（本次不能改 order.thrift）。
- 撤销与 mock 的差异：mock 允许在 approved 撤销；服务端仅退款被同意后立即进入退款，撤销返回 409。网关 actions 仍按 mock 在 approved 时给出 cancel。
- 申请介入重新发 opened 时，`merchant_deadline` 沿用原截止时间，智能体的售后提醒可能立即到期。
- 商家确认收货的 7 天时限从买家填写运单起算，未接物流签收时间。

## 关联代码版本

`a18945a`（payment）、`0eb787f`、`884ad2f`（aftersale）、`4f03118`（order）、`40ada2c`（buyer-gateway）、`33eed5a`（平台文档），以及本记录所在提交。分支 `codex/go-aftersale-chain`，未推送。

合并到 `codex/go-platform`（逐个 cherry-pick，无冲突，未推送）后的对应提交：`ee7b639`（payment）、`077fe9f`、`6adf2dc`（aftersale）、`e01187a`（order）、`d416335`（buyer-gateway）、`70e7e66`（平台文档）、`8169f55`（本记录）。合并后 `go build ./...` 与 order / aftersale / payment / buyer-gateway 的 `go vet` 通过；合并后的测试复跑记在 [Go 买家营销与秒杀路由](Go买家营销与秒杀路由.md)。

## 审阅修复（第二轮）

分支 `codex/go-aftersale-fix`，基于 `codex/go-platform` 的 `18dd81f`，未推送。修复 5 条 P1 审阅意见，范围限于 `services/aftersale`、`services/settlement`、`api/idl/settlement.thrift` 与 `api/gen/settlement`。
`services/order`、`gateways`、`services/marketing`、`services/inventory` 没有改动（[final2-build-vet.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/final2-build-vet.txt) 中的 `git diff --stat` 为空）；aftersale IDL 也没有改。

| 问题 | 提交 | 新迁移 / IDL |
|---|---|---|
| 1. 并发申请介入 | `09789af` | — |
| 4. 状态提交后仍返回 Saga 错误 | `fd9a59e` | — |
| 2. 续跑无退避、无上限 | `70721dc`、`a7d4b2f` | aftersale `0004_saga_retry` |
| 3. 资金出账账户错误 | `ceb07c8`、`bccaf0a` | settlement `0004_aftersale_refund`；`api/idl/settlement.thrift` 新增 2 个 RPC |
| 5. 存量数据迁移 | `8b45335` | — |

### 1. 并发申请介入

- 问题：原先 `Escalate` 只锁自身售后单，再用非锁定读统计同订单行的其他进行中售后，也不复核金额。
- 改动：与 Create 共用 `lockItem`。先 `SELECT ... WHERE order_item_id=? FOR UPDATE` 锁住该订单行全部售后单，再锁单张售后单迁移，两处加锁顺序一致。
- 规则：还有其他进行中售后单时返回 409 `AFTERSALE_EXISTS`；金额超过“快照实付 − 本服务已退款合计”时返回 422 `AMOUNT_EXCEEDED`。
- 关键源码：`services/aftersale/internal/service/service.go` 的 `lockItem`、`Escalate`、`moveTx`。
- 测试：`TestConcurrentEscalateSameItem`（同一订单行两张被拒单并发介入，10 轮每轮只成功一张）。
- 测试：`TestEscalateRechecksRefundable`（旧单被拒后另一张退款 60 元，旧单 50 元介入被拒，状态与事件不变）。
- 证据：修复前失败 [p1-escalate-before-fix.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/p1-escalate-before-fix.txt)，修复后 [p1-escalate-after-fix.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/p1-escalate-after-fix.txt)。

### 4. 状态已提交后仍把 Saga 错误返回给调用方

- 改动：新增 `startRefund`，在同一事务内完成状态迁移、进入 refunding 并创建 Saga；提交后再执行 Saga。
- 覆盖入口：商家同意、确认收货、超时自动同意、超时自动确认。
- 失败处理：记 ERROR 日志（`as_no`、`err`），交给定时任务按退避续跑（见第 2 条），接口返回当前详情（status=refunding）。错误已记录，并有续跑和上限转人工兜底，不是吞错。
- 重复请求：Saga 已存在时只返回详情，不绕过退避或人工状态重跑。`ResumeRefund` 仍原样返回错误。
- 依赖：`Service` 增加 `*slog.Logger`，`cmd/main.go` 传入进程日志。
- 关键源码：`service.go` 的 `startRefund`、`Approve`、`ConfirmReturn`；`timeout.go`；`services/aftersale/cmd/main.go`。
- 测试：`TestSagaFailureAfterCommitReturnsDetail`（余额不足时同意与确认收货都返回 refunding；两条错误日志都带单号与错误码；续跑后完成）。
- 测试调整：原有 5 处“Saga 失败应返回错误”的断言，改为断言返回 refunding 详情（`approveRefunding`）。这是按新语义改写，不是放宽断言。
- 证据：[p4-saga-error-after-fix.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/p4-saga-error-after-fix.txt)。

### 2. 续跑扫描无退避、无上限

- 迁移 `aftersale 0004_saga_retry`（带 down）：`refund_saga` 增加 `attempts`（连续失败次数）、`next_retry_at`、`last_error`，以及索引 `(status, next_retry_at)`。迁移时进行中的 Saga 立即到期。
- 扫描：取 `status='running' AND next_retry_at<=now` 的 Saga，按 `next_retry_at` 排序。
- 退避：步骤失败后等待 min(1 分钟 × 2^(n−1), 30 分钟)，并记录 `last_error` 与失败步骤（`current_step`）。有步骤完成即清零连续失败次数。
- 上限：下游可重试的失败第 16 次（约 5.5 小时）时转人工。
- 上限：业务拒绝（4xx 且不可重试，如 `INSUFFICIENT_BALANCE`、`REFUND_EXCEEDED`、`TRADE_NOT_PAID`）第 3 次时转人工。
- 转人工：Saga 置 `failed`，不再自动续跑，并记 ERROR 日志“退款 Saga 重试达到上限”；售后单保持 refunding。
- 人工续跑：`ResumeRefund` 不受退避时间限制，把 `failed` 重新置为 running 并从零计数。
- 补建：approved / refunding 却没有 Saga 的单据（旧版本在迁移状态与创建 Saga 之间崩溃留下），超过 1 分钟未推进时补建 Saga 并续跑（`a7d4b2f`）。
- 关键源码：`services/aftersale/migrations/0004_saga_retry.*`；`service.go` 的 `recordFailure`、`beginRefund`、`ensureSaga`、`runSaga`；`timeout.go`。
- 测试：`TestSagaRetryBackoffAndLimit`（未到期不调用；第 2–15 次的退避秒数；第 16 次后 failed、有日志、扫描不再调用下游；人工续跑完成）。
- 测试：`TestSagaBusinessErrorFailsFast`（业务拒绝第 3 次转人工）。
- 测试：`TestSagaSweepNotStarvedByPermanentFailure`（扫描上限 1 张：永久失败的单据更早到期，失败退避后，下一轮让给已退款未出账的 Saga）。
- 测试：`TestSweepRefundingWithoutSaga`；`TestSweepTimeouts` 改为让 Saga 的 `next_retry_at` 到期。
- 证据：[p2-saga-retry-after-fix.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/p2-saga-retry-after-fix.txt)、[p2b-orphan-refunding-after-fix.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/p2b-orphan-refunding-after-fix.txt)、迁移往返 [p2-migration-down-up.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/p2-migration-down-up.txt)。

### 3. 资金出账账户错误

- IDL：`api/idl/settlement.thrift` 新增 `AftersaleRefundReq{as_no, order_no, shop_id, amount_cents}` 以及 `FreezeAftersaleRefund`、`PostAftersaleRefund`，均按 as_no 幂等；`api/gen/settlement/` 由 kitex v0.16.3 重新生成。
- 判断：在订单锁（`order_ledger` 行 `FOR UPDATE`）内判断订单是否已入账，依据是该订单在 `journal_batch` 中的 `order_completed` 批次。
- 订单未入账：冻结步骤为平台收款清算 → 退款清算，累计到 `order_ledger.refunded_cents`，不动商家账户；出账为退款清算 → 通道清算。
- 订单已入账：冻结商家待结算，不足部分冻结可提现；出账为商家冻结 → 退款清算 → 通道清算。
- 来源记录：资金来源记在 `aftersale_refund`（as_no 主键），重放与内容比对（`PAYLOAD_MISMATCH`）都以它为准。
- 错误码：未冻结就出账返回 `REFUND_NOT_FROZEN`；订单号与店铺不符返回 `ORDER_MISMATCH`；入账前退款超过实付返回 `REFUND_EXCEEDS_PAY`。
- 入账：`SettleOrder` 先取同一把订单锁。已入账时按请求内容幂等；迁移前入账的订单没有记录请求内容，交由分录内容指纹比对。
- 入账扣除：未入账时商家部分扣除入账前退款；佣金依次从剩余实付、平台补贴支付，仍不足的部分由商家待结算 / 可提现承担，结果与“先入账后退款”相同。
- 只计一次：入账与冻结同在订单锁内串行；冻结时确定的来源固定不变，入账后重放冻结 / 出账不会改按商家来源再扣一次。
- 迁移 `settlement 0004_aftersale_refund`（带 down）：新表 `order_ledger`、`aftersale_refund`。
- aftersale：`moneyRefunder` 只调用这两个接口，不再自己拼分录。
- 关键源码：`services/settlement/internal/service/aftersale.go`、`services/settlement/internal/service/service.go` 的 `SettleOrder`、`services/settlement/migrations/0004_aftersale_refund.*`、`services/aftersale/cmd/main.go`。
- 测试（真实 MySQL）：`TestAftersaleRefundOrderIndependent`（部分退款、全额退款 × 先退款后完成、先完成后退款，最终全部账户余额相同且等于期望值；每个调用都重复一次验证幂等）。
- 测试：`TestAftersaleRefundMixedBeforeAndAfterSettle`（同一订单入账前后各退一笔）。
- 测试：`TestAftersaleRefundFromAvailable`（待结算不足时冻结可提现，另一订单的待结算不受影响）。
- 测试：`TestSettleAfterFullRefundCommissionFromMerchant`（商家无余额时入账失败且不落分录；商家有余额后重放成功）。
- 测试：`TestAftersaleRefundRejects`（校验、载荷冲突、超额）、`TestAftersaleRefundConcurrentWithSettle`（入账与两次同号冻结并发，12 轮）。
- 测试：`TestAftersaleRefundLegacySettledOrder`（迁移前已入账、没有 `order_ledger` 行的订单按已入账处理）。
- 证据：[p3-settlement-first-run.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/p3-settlement-first-run.txt)、[p3b-settlement-legacy-settled.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/p3b-settlement-legacy-settled.txt)。
- 迁移往返：[p3-settlement-migration-down-up.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/p3-settlement-migration-down-up.txt)、[p3b-settlement-migration-down-up.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/p3b-settlement-migration-down-up.txt)。

### 5. 存量数据迁移

- 决定：不写回填 SQL。项目尚未上线，没有生产存量数据；旧售后单的 trade_no 与订单行快照也无法凭空得出。
- 改动：aftersale 进程启动时执行 `CheckLegacyData`。只要存在 trade_no 为空且未结束（refunded / closed / cancelled 以外，包括被拒后仍可申请介入）的售后单，就记录错误、列出单号并退出，不静默跳过。
- 关键源码：`service.go` 的 `CheckLegacyData`；`services/aftersale/cmd/main.go`。
- 测试：`TestCheckLegacyData`（没有旧数据、只有已结束的旧单时通过；两张未结束的旧单时报错，并列出数量与单号）。
- 证据：[p5-legacy-check-after-fix.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/p5-legacy-check-after-fix.txt)。
- 处理办法见下方“启用与回滚”。

### 验证方式与证据

均为本机 Docker 中 testcontainers 启动的真实 MySQL 8.4；aftersale 测试中的资金步骤为测试替身。命令为 `go test -race -p 1 -count=1 -timeout 900s`。
原始输出在 `eval/verification/2026-11-17-go-aftersale-fix/`（被 git 忽略），文件内容指纹见 [内容指纹-SHA256.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/内容指纹-SHA256.txt)。

| 阶段 | 结果 | 原始输出 |
|---|---|---|
| 改动前基线（`18dd81f`） | aftersale 15、settlement 8 个测试通过 | [baseline-aftersale-settlement.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/baseline-aftersale-settlement.txt) |
| 第 1 条：新测试在旧实现上运行 | **失败（预期）**：并发介入“成功=2 已存在=0”；超出剩余可退的介入返回 nil | [p1-escalate-before-fix.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/p1-escalate-before-fix.txt) |
| 各条修复后（工作区） | aftersale 依次 17、18、21、22、23 个通过；settlement 14、15 个通过；两边迁移 down/up 往返通过（临时测试文件，未提交） | 见各条“证据” |
| 第一次最终验证（`8b45335`） | build / vet / gofmt 通过，aftersale + settlement 36 个通过；此后又有两次补充提交，以下一行复跑为准 | [final-build-vet.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/final-build-vet.txt)、[final-race-aftersale-settlement.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/final-race-aftersale-settlement.txt) |
| **最终（`bccaf0a`，工作区干净）** | `go build ./...`、`go vet`（aftersale / settlement）、`gofmt -l` 无输出；aftersale 23 + settlement 15 = 38 个通过 | [final2-build-vet.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/final2-build-vet.txt)、[final2-race-aftersale-settlement.txt](../../../eval/verification/2026-11-17-go-aftersale-fix/final2-race-aftersale-settlement.txt) |

- order 没有改动，未复跑；buyer-gateway 只调用 aftersale，aftersale IDL 未变，也未复跑。
- 未验证：aftersale → settlement 新接口与 payment 的跨进程调用（Kitex 生成代码只经过编译）。
- 未验证：网关幂等层在同意接口返回 refunding 时的缓存行为；真实 RocketMQ 上 `order.completed` 与退款的乱序到达。
- 未验证：错误日志到告警系统的接入（目前只有 ERROR 日志，告警规则未配置）。以上都不能由模块测试代替。

### 阶段失败与调整

- `p1-escalate-before-fix.txt` 是有意在旧实现上运行新测试得到的失败，用来证明测试能暴露问题，没有改写。
- 第一次最终验证（`8b45335`）后自查发现两处遗漏，各补一个提交，并在 `bccaf0a` 上重新做了最终验证。
- 遗漏 ①：扫描改为按 `refund_saga.next_retry_at` 后，旧版本留下的、没有 Saga 行的退款中单据不再被扫描到（`a7d4b2f` 补建扫描）。
- 遗漏 ②：`ceb07c8` 用 `order_ledger.settled_at` 判断是否已入账，但迁移 0004 之前已入账的订单没有这一行，会被误判为未入账。改为以 `order_completed` 批次为准并去掉该列（0004 尚未发布，直接修改；`bccaf0a`）。
- 第 2 条最初只在 `refund_saga` 上累计失败次数；在 `70721dc` 提交前改为“有步骤完成即清零”，避免一张一直在推进、只是偶发失败的 Saga 被过早转人工。
- 第 4 条把状态迁移与创建 Saga 合并为一个事务，所以“同意后、建 Saga 前崩溃”只可能出现在旧版本留下的数据中，由第 2 条的补建扫描兜底。

### 启用与回滚

- **存量数据：本修复与第一轮的迁移仅适用于全新库。若有存量数据，需先清点进行中售后与 Saga，回填 trade_no / line_snapshot、重建步骤，并按进行中售后初始化 aftersale_active。**
- 存量细节：486a1ae 版本的售后单 trade_no 为空、`line_snapshot` 为 `{}`；旧 Saga 只有 `freeze_merchant`、`refund_buyer` 两步，且旧 `refund_buyer` 语义不同，需要按新的三步重建。
- 存量细节：order 0008 的 `aftersale_active` 初始为 0，之后的 closed / refunded 会把计数变成负数并进入死信；order 侧没有启动检查（第一轮已有行为）。
- 本项目尚未上线，没有生产存量数据，所以没有编写回填 SQL。aftersale 启动时发现未结束且缺 trade_no 的售后单会拒绝启动（第 5 条）。
- 新迁移（均有 down，往返已验证）：settlement `0004_aftersale_refund`；aftersale `0004_saga_retry`。
- 发布顺序：settlement 迁移 → settlement 服务（新增两个 RPC，旧接口不变）→ aftersale 迁移 → aftersale 服务（调用新 RPC，启动时检查存量数据）。aftersale 必须晚于 settlement 发布。
- 配置：无新增，未改 `.env`。
- 运营排查：转人工的 Saga 可用 `refund_saga.status='failed'` 查到，`last_error`、`current_step`、`attempts` 记录原因、卡住的步骤和次数；处理后调用 `ResumeRefund`。目前没有运营端接口展示这些字段。
- 回滚顺序：先回退 aftersale，再回退 settlement。
- 回滚注意：回退 settlement 前，先核对 `aftersale_refund` 中 `source='platform'` 且订单尚未入账的记录。旧版 `SettleOrder` 不扣入账前退款，直接回退会让商家多入账，需要人工调账或等这些订单入账后再回退。
- 回滚注意：执行 aftersale `0004` 的 down 前，先处理 `refund_saga.status='failed'` 的单据；down 删除退避列后，旧代码会按售后单状态每分钟重试这些单据。

### 未完成

- 第一轮“结算余额”缺口已由第 3 条修复；第一轮其余未完成项保持不变。
- 平台券分摊部分退回平台成本账户（08 §5.3）未实现：入账前的退款全额从商家部分扣除；佣金不随退款退回，由商家承担，与“先入账后退款”的结果一致。佣金是否随退款退回属于业务规则，待确认。
- 转人工只有 ERROR 日志和数据库字段，没有告警规则，也没有运营端查询 / 重放接口（需要 aftersale IDL 与运营网关配合，不在本次写集）。
- `docs/platform/08` §5.2、§6.1 和 `docs/platform/10` §4 尚未按本轮实现更新（不在本次写集）。
- 真实跨进程链路与端到端流程未验证（见“验证方式与证据”）。

### 关联代码版本

`09789af`（第 1 条）、`fd9a59e`（第 4 条）、`70721dc`、`a7d4b2f`（第 2 条）、`ceb07c8`、`bccaf0a`（第 3 条）、`8b45335`（第 5 条），以及本记录所在提交。分支 `codex/go-aftersale-fix`，基于 `18dd81f`，未推送。

## 审阅修复（第三轮）

审阅范围 `d96ce14..7ae79e3`（第二轮修复合并后的结算与售后改动），只读审阅给出 3 条 P1，全部在 `services/settlement` 内修复，没有新迁移、没有改 IDL。

### 1. 入账前已退款、佣金要从商家扣而商家没有余额时，`order.completed` 永久进死信

- 问题：`SettleOrder` 在商家待结算与可提现都不足时返回不可重试的 `INSUFFICIENT_BALANCE`，公共消费层把它转入死信并确认消息，订单永远不入账，剩余实付一直留在平台收款清算。原测试直接调用 `SettleOrder` 后“重放成功”，没有覆盖消费路径。
- 修复：`merchantDebit` 依次用商家待结算正余额、可提现，仍不足的部分记为待结算负余额（商家欠款）。只有这条路径允许负余额（分录上的 `overdraft` 标记，通用记账入口不会设置）。负余额不能转可提现，后续订单入账先抵扣。
- 测试：`TestSettleAfterFullRefundCommissionFromMerchant` 改为经 `HandleEvent` 消费两次 `order.completed`，断言欠款 −10 元、欠款不能转可提现、下一笔订单入账抵扣后待结算 40 元。

### 2. 已入账订单退款时商家已提现，冻结失败，Saga 转人工后售后单卡在退款中

- 问题：冻结在待结算与可提现合计不足时返回 `INSUFFICIENT_BALANCE`，重试 3 次后 Saga 置为 failed；售后单停在 refunding，不能关闭、撤销或再次申请，买家退款要等商家补足余额。
- 修复：同第 1 条，不足部分记为商家欠款，由平台先行垫付退款；冻结不再因商家余额失败。同时补上已入账订单的累计退款上限：入账后各笔退款合计超过实付返回 `REFUND_EXCEEDS_PAY`（此前由余额不足间接挡住，允许欠款后必须显式校验）。
- 测试：新增 `TestAftersaleRefundAfterWithdrawal`（入账 → 转可提现 → 全部提现 → 退款 30 元：冻结两次幂等、欠款 −30 元、出账与打款都成功，下一笔 40 元订单入账抵扣后可转可提现 10 元）；`TestAftersaleRefundRejects` 增加入账后超额退款。

### 3. 退款没有收回平台券补贴，全额退款后商家仍有收入

- 问题：退款只从商家应得部分扣买家实付，平台券补贴仍全部归商家。原用例“实付 100、补贴 20、佣金 10、全额退款”期望商家待结算剩 10 元，把错误结果写成了期望值，与 08 §5.3 不符。
- 修复：补贴按累计退款比例收回，`subsidyShare = 补贴 × 累计退款 ÷ 实付` 向下取整（128 位乘除，不溢出），每笔收回累计前后之差，全额退款时恰好收回全部补贴。
  - 入账前的退款：`SettleOrder` 少转对应补贴，留在平台补贴账户；佣金从剩余实付、剩余补贴、商家依次支付。
  - 入账后的退款：冻结时多一笔“商家 → 平台补贴”，与冻结退款金额一起走待结算 → 可提现 → 欠款的顺序。
  - 迁移 0004 之前入账的订单没有入账请求内容，实付与补贴按该订单入账分录中收款清算与补贴的借方合计取得。
- 测试：`TestAftersaleRefundOrderIndependent` 的全额退款期望改为商家欠款 −10 元（佣金不随退款退回）、平台补贴收回 20 元，并新增“部分退款含补贴”（退 30 元收回补贴 6 元，商家待结算 74 元），两种先后顺序结果一致；新增 `TestAftersaleRefundSubsidyAcrossPartialRefunds`（30 + 70 元两笔，入账在第一笔前、两笔之间、两笔之后，补贴分两次收回 6 + 14 元，三种顺序余额一致）；迁移前入账订单用例加入补贴。

### 验证方式与证据

- 回归：修复前的代码运行新测试，7 个用例失败，失败点与三条问题一一对应（[before-new-tests.txt](../../../eval/verification/2026-11-17-go-aftersale-fix3/before-new-tests.txt)）。
- 修复后 `go vet` 与 `go test -race -count=1 ./services/settlement/...` 通过（真实 MySQL 容器，[after-settlement-race.txt](../../../eval/verification/2026-11-17-go-aftersale-fix3/after-settlement-race.txt)）。
- aftersale 服务代码未改动，未重跑；真实跨进程链路仍未验证。

### 阶段失败与调整

- 第一次写测试补丁时，替换脚本按“出现 2 次”断言迁移前用例的期望行，实际只有 1 次，脚本在写文件前中止，没有产生半改的文件；改为按 1 次断言后重新写入。

### 启用与回滚

- 没有新迁移和配置。商家待结算允许为负是行为变化：对账与运营端展示要把负余额解释为“商家欠款”；`MoveToAvailable` 与提现仍要求余额充足。
- 已有订单不受影响：已入账的订单不会重算；修复后发生的退款才按比例收回补贴。
- 回滚：回退本提交即可。回退前核对是否已有负余额的商家待结算账户，旧代码的扣款条件会让这些商家后续的佣金扣除与退款冻结失败。

### 未完成

- 佣金是否随退款退回仍是待确认的业务规则，目前由商家承担。
- 商家欠款没有催收、告警或运营端展示；欠款只能靠后续订单入账抵扣。
- `docs/platform/10` 的结算消费说明未改（消费逻辑没有变）。

### 关联代码版本

本记录所在提交，分支 `codex/go-platform`，基于 `ff599e0`，未推送。

## 审阅修复（第四轮）

只读审阅范围 `a2cc115`（第三轮修复），结论 1 条 P1，已修复：

- **含运费的订单收不全平台券补贴**：补贴收回比例用店铺单实付作分母，而实付含运费；售后可退上限只按订单行实付计算、不含运费，累计退款最多只有“实付 − 运费”。例：商品 50 元、平台券 10 元、运费 8 元，实付 48 元，商品全退 40 元只收回 8.33 元，商家多留 1.67 元；入账前退款时 `kept` 同样多留。
- 修复：
  - order 的状态事件（含 `order.completed`）带 `shipping_cents` 快照。
  - settlement `SettleOrderReq` 新增可选 `shipping_cents`；`subsidyShare(subsidy, refunded, goods)` 按“补贴 × min(累计退款, 商品实付) ÷ 商品实付”计算，商品实付 = 实付 − 运费；退到运费部分不再收回。校验运费 `0 ≤ shipping < pay`。
  - 入账内容记为 `实付/补贴/佣金/运费`；没有运费的旧版事件仍入账，记为 `实付/补贴/佣金`，之后的售后按旧口径（实付比例）收回，补贴收回合计与入账时少转的部分一致。新旧事件互相重放时只比对实付、补贴与佣金，运费不同的同版本重放仍报 `PAYLOAD_MISMATCH`。
- 复现测试：`TestAftersaleRefundOrderIndependent/含运费商品全退`（两种先后顺序最终余额一致，补贴全部收回、商家待结算 3 元）。修复前运行失败，补贴只收回 833 分、商家待结算 467 分：[before-shipping-case.txt](../../../eval/verification/2026-11-17-go-aftersale-fix4/before-shipping-case.txt)。
- 新增 `TestSettlePayloadAcrossVersions`（新旧入账内容互相重放、运费不同报冲突、运费不小于实付拒绝、旧版订单按旧口径收回、新版订单全额收回、退运费不再收回）；`TestOrderCompletedEvent` 增加运费与旧版事件；order `TestRemindRebuyDelete` 断言完成事件带 `shipping_cents`。
- 验证：settlement 全部测试与 order 相关测试 `-race` 通过：[after-settlement-order.txt](../../../eval/verification/2026-11-17-go-aftersale-fix4/after-settlement-order.txt)。内容指纹见同目录 `内容指纹-SHA256.txt`。
- 文档：08 §5.3 补贴收回公式、§6 `order.completed` 字段。
- 启用与回滚：先发 settlement（接受有无运费两种事件），再发 order。回滚 order 后事件不再带运费，按旧口径入账；回滚 settlement 前须先回滚 order（旧 settlement 会忽略未知字段，按实付比例入账，不报错）。
