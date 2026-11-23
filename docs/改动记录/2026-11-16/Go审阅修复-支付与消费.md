# Go 审阅修复：支付、库存与消息消费

前序记录：[Go 消息消费接线](Go消息消费接线.md)。本记录处理该批消费接线的只读审阅（gpt-6-astra，ultra）给出的 P0/P1 与部分 P2。购物车与网关的审阅问题另见同日购物车修复记录。

## 需求

审阅指出四类真实风险，均可能造成资金或库存错误：

1. 下单落库失败时一律释放预占；若事务实际已提交（结果未知），订单会失去库存，之后 `order.paid` 遇到已释放的预占被当作幂等跳过，形成超卖。
2. 交易已有成功支付时仍可再建支付单；第二笔同金额到账被订单当作重复消息确认，重复扣款无人知晓。
3. 关单不关闭支付中单，迟到回调把支付单改为成功，`late_credit` 分支不可达。
4. 消费失败固定 30 秒重投、消费组未设重投上限；参数非法、不存在、载荷不一致等不可重试错误也在重试；缺少关单兜底扫描（08 §2.5、10 §4）。

## 变更

| 问题 | 修复 | 关键源码 |
|---|---|---|
| 预占状态矛盾被静默确认 | `change()` 读取该 SKU 预占的实际状态：已是目标态幂等跳过；既不是起始态也不是目标态（已释放却要确认、已确认却要释放）返回 `CONFLICT`，消费层转死信人工核对，库存不变 | `services/inventory/internal/service/service.go` |
| 落单失败误放库存 | 落单出错后用 `FOR SHARE` 加锁复查本交易单号是否已落库：已落库返回该单；确认不存在才释放；复查本身失败返回 `OUTCOME_UNKNOWN` 且不释放，交给库存过期兜底反查。同一幂等键并发时输家释放自己的预占 | `services/order/internal/service/service.go` `CreateTrade` |
| 重复扣款 | 交易单新增 `paid_payment_no`（迁移 0004，64 张分表）；`payment.succeeded` 必须带 `payment_no`，同一支付单重复到达幂等，另一支付单到账或关单后到账转死信。删除绕过金额与关单校验的 `MarkPaid` RPC（IDL 与生成代码同步）。`order.paid` 载荷新增 `payment_no`，`order.created` 的 `buyer_id` 改为字符串 | 同上，`api/idl/order.thrift` |
| 已付交易再付 | `CreatePayment` 在事务内对该交易全部支付单加锁统计：已有成功单返回 422 `TRADE_ALREADY_PAID`（04 B-PAY-02 已定义），有支付中单返回原单 | `services/payment/internal/service/service.go` |
| 关单后迟到成功 | payment 新增消费组 `cg_payment` 订阅 `vc_order:closed`，关闭该交易支付中的单；之后到达的回调记 `late_credit` 异常，不产出 `payment.succeeded`。新增死信表迁移 0002 | `services/payment/internal/service/events.go`、`services/payment/cmd/main.go` |
| 不可重试错误在重试 | 消费层统一判定：处理函数返回的 `*errs.Error` 若不可重试且状态码 < 500（参数非法、不存在、冲突、`PAYLOAD_MISMATCH`、额度上限等）转死信；`OUTCOME_UNKNOWN`、`DEGRADED` 与普通错误仍重投 | `pkg/runtime/consumer.go` |
| 固定重投间隔 | 失败后按投递次数调用 `ChangeInvisibleDuration`：10 秒起翻倍、封顶 30 分钟；`topics.sh` 为全部消费组显式 `-r 16` 并新增 `cg_payment` | `pkg/mq/consumer.go`、`deploy/compose/rocketmq/topics.sh` |
| 缺关单兜底 | 新增 `pkg/leader`（etcd `concurrency.Election`，租约 10 秒，租约丢失立即停止执行并重新竞选，停机主动撤销）与 `runtime.StartJob`；order 每分钟逐片扫描 `pending_payment AND pay_deadline < now-2min` 补关 | `pkg/leader/leader.go`、`pkg/runtime/job.go`、`CloseOverdue` |
| 停机顺序 | 9 个带 etcd 的服务改为注册顺序 etcd → idgen → mysql →（投递/消费/定时）→ kitex → probes，停机时先停 RPC，最后释放机器号与 etcd；kitex 服务端开启 `WithEnableContextTimeout`。cart/product/user 三个进程由购物车修复一并处理 | `services/*/cmd/main.go` |
| 商家状态事件 | `merchant.frozen/unfrozen` 按同名标签发布（原为 `status`，订阅方按标签过滤会漏收），`shop_id` 改字符串 | `services/merchant/internal/service/service.go` |
| 死信查询 | order/inventory/marketing/notify/settlement 死信表补 `message_key` 索引（新增迁移，不改旧迁移），payment 新表自带 | 各服务 `migrations/` |

## 验证

均为本机真实 MySQL 8.4 容器（testcontainers）、`-race -p 1 -count=1` 串行运行：

- order：重复扣款与关单后到账转死信、同一幂等键 6 路并发只建一单且只释放输家预占、兜底关单只关超时未付且重复扫描为 0。原始输出：[第一次](../../../eval/verification/2026-11-16-go-modules/review-fix-consume-order.txt)、[加入兜底后](../../../eval/verification/2026-11-16-go-modules/review-fix-consume-order-2.txt)。
- inventory：先关单后支付、先支付后关单两种矛盾顺序都返回冲突且库存不变。[原始输出](../../../eval/verification/2026-11-16-go-modules/review-fix-consume-inventory.txt)。
- payment：已支付后再发起返回 `TRADE_ALREADY_PAID`；关单事件幂等关闭支付中单，迟到回调记 `late_credit` 且没有成功事件。[原始输出](../../../eval/verification/2026-11-16-go-modules/review-fix-consume-payment.txt)。
- merchant、marketing、notify、settlement（含新增迁移）复测通过：[原始输出](../../../eval/verification/2026-11-16-go-modules/review-fix-consume-misc.txt)。
- 选主：临时启动独立 etcd v3.6.5 容器（测后删除），3 个实例竞选同一任务，全程无并发执行，领导者停机后由其他实例接任。[原始输出](../../../eval/verification/2026-11-16-go-modules/review-fix-leader.txt)。
- `pkg/runtime` 错误分类、`pkg/mq` 退避单测通过；`go build ./...`、相关包 `go vet` 通过。

未验证：消费者在完整 Compose 中对真实 RocketMQ 调用 `ChangeInvisibleDuration` 的效果、`-r 16` 在现有 broker 上的生效情况，以及重启与死信重放。这些留待整站联调，不据模块测试称为完成。

## 启用与回退

1. 先执行迁移：order 0004/0005、payment 0002、inventory 0003、marketing 0004、notify 0004、settlement 0003。
2. 重新执行 `deploy/compose/rocketmq/topics.sh`（幂等）以创建 `cg_payment` 并更新重投次数。
3. 部署顺序：payment 先于 order（order 现在要求 `payment.succeeded` 带 `payment_no`；旧版 payment 产出的事件本就携带该字段）。
4. 回退：停服务后按逆序执行对应 `down.sql`；`paid_payment_no` 列回退会丢失付款单号记录，回退前导出。

## 未完成

- 关单后到账、重复扣款目前进入死信待人工核对，自动原路退款依赖 payment 退款模块（未开始）。
- 关单前“先查支付中单并主动查询通道”（08 §2.5 第 3 条）依赖 paymock 查询接口，尚未实现；当前靠关单关闭支付中单 + 迟到回调记异常兜住资金正确性。
- 运营端死信查看与重放接口（A-OPS-02/03）未实现。

## 关联版本

`f02b10a`、`c36891e`、`a296710`、`9cffbff`、`00f4a58`、`c231b50`、`bf65e63`（分支 `codex/go-platform`）。

## 第二轮审阅修复

开发时间为 2026-11-17 凌晨（Asia/Shanghai，见提交时间）。按要求追加在本记录后面，没有另建当天记录。分支 `codex/go-review-fix`，基于 `e8d7641`。

### 需求（审阅发现）

1. [P1] payment 消费 `order.closed` 只关闭当时的支付中单。关单与发起支付并发时，新建的支付中单会漏关，随后的回调照常产出 `payment.succeeded`；关单时已成功的支付单也没有记录。
2. [P1] 消费重投退避对顺序消息同样封顶 30 分钟，同一 message group 会被阻塞很久；停机取消导致的处理失败被当作业务失败，仍会调用 `ChangeInvisibleDuration`。
3. [P2] 选主会话不绑定 ctx。etcd 不可达时，`NewSession` 会一直阻塞，停机无法返回。
4. [P2] Kitex 服务端开了 `WithEnableContextTimeout`，但没有传输层把调用方超时带过来，实际没有截止时间。
5. [P2] order 迁移 0004 新增 `paid_payment_no` 后，存量已付交易为空串，需要补充上线时的回填顺序。

### 具体变更

| 发现 | 修复 | 关键源码 |
|---|---|---|
| 1 | 新迁移 0003 建 `trade_closed`（主键 `trade_no`）。消费 `order.closed` 时，在同一事务里写标记、关闭支付中单，并把 `late_credit=0` 的成功单记为 `late_credit` 异常（“关单时已到账，待退款”，复用 `payment_anomaly` 与 `late_credit` 列；重复消息不重复记）。`applyNotify` 在支付单行锁内用普通读查标记，命中就关闭该单并记关单后到账，不产出成功事件。之所以不用加锁读：关单事务先写标记再等支付单行锁，加锁读会互等。`CreatePayment` 命中标记时返回 422 `TRADE_CLOSED`（04 B-PAY-02 已定义） | `services/payment/internal/service/events.go`、`service.go`、`migrations/0003_trade_closed.*` |
| 2 | `Backoff(attempt, ordered)`：顺序消息封顶 60 秒，普通消息不变（10 秒起翻倍，封顶 30 分钟）。按 `-r 16` 计算，顺序消息约 13 分钟后进入 `%DLQ%`。处理函数返回后若 `ctx.Err()!=nil`，`Run` 直接返回：不改不可见时间、不确认、不写死信，本批剩余消息按原不可见时间重投 | `pkg/mq/consumer.go` |
| 3 | `NewSession` 加 `concurrency.WithContext(ctx)`，建会话失败时若 ctx 已取消就不再记告警。退出时先 `Orphan`，再用 2 秒独立超时调用 `Revoke` | `pkg/leader/leader.go` |
| 4 | 新增 `rpc.ServerOptions(listener)`：服务端挂 `ServerTTHeaderHandler`，开启 ContextTimeout，并加载 `ServerErrors`。新增 `rpc.ClientOptions(addr, timeout)`：TTHeader、`ClientTTHeaderHandler`、`WithRPCTimeout`、`ClientErrors`。排查中发现，原接线下 `ServerErrors` 产生的业务错误在真实跨进程调用里会变成普通异常，调用方无法还原成 `*errs.Error`（原单测只在进程内串联中间件）。因此补了只随 `ServerOptions` 启用的 `serverBizStatus`（TTHeader 请求的业务错误挂 RPCInfo，由响应头回传），`ClientErrors` 在调用成功时也读取 RPCInfo 上的业务错误。inventory、payment、marketing、merchant、notify、settlement、logistics、aftersale 的服务端改用 `ServerOptions`；aftersale 到 settlement 的客户端改用 `ClientOptions`，超时 3 秒 | `pkg/rpc/rpc.go`、上述 8 个 `services/*/cmd/main.go` |
| 5 | 部署文档新增 §6“上线与回滚”：迁移后在旧版本仍运行时，先从 payment_db 取每个交易最早的成功支付单（多张成功单的交易另行人工核对）；按交易单号末两位分片，导入 `order_db_{NN/32}` 的临时表，逐张更新 64 张 `trade_NN`，只填 `status='paid' AND paid_payment_no=''` 的行。之后停旧版本、补增量、核对残留为 0，再启动新版本消费。回滚不需要删列 | `docs/platform/11-部署与可观测性.md` |

同步文档：`docs/platform/09-数据模型.md`（`trade_closed`）、`docs/platform/10-消息与异步任务.md`（顺序消息封顶与停机语义）。

### 验证

本机 MySQL 8.4（testcontainers）用 `-race -p 1 -count=1` 运行；Go 1.27.3。

| 项 | 命令 | 结果与原始输出 |
|---|---|---|
| 1 修复前 | `go test -race -p 1 -count=1 -run '...' ./services/payment/...` | 3 个新测试全部失败：缺表、未返回 `TRADE_CLOSED`、未记异常（[输出](../../../eval/verification/2026-11-16-go-modules/review2-payment-before.txt)） |
| 1 修复后 | `go test -race -p 1 -count=1 -v ./services/payment/...` | 8/8 通过，新增 3 个：关单标记后回调记 `late_credit` 且无成功事件；关单后发起支付返回 422 `TRADE_CLOSED`；关单时已成功的支付单记待退款异常，重复消息只记一次（[输出](../../../eval/verification/2026-11-16-go-modules/review2-payment.txt)） |
| 2 | `go test -race -count=1 -v ./pkg/mq/...` | 退避数值（普通消息、顺序消息）、停机退出（只处理 1 条，未确认、未改不可见时间、未再拉取）、未停机失败仍改不可见时间，3 项通过；RocketMQ 集成用例因未设端点跳过，与此前一致（[输出](../../../eval/verification/2026-11-16-go-modules/review2-mq.txt)） |
| 3 修复前 | `go test -race -count=1 -run TestRunReturnsOnCancelWhenEtcdUnreachable ./pkg/leader/` | 失败：ctx 取消 3 秒后 `Run` 仍未返回（[输出](../../../eval/verification/2026-11-16-go-modules/review2-leader-before.txt)） |
| 3 修复后 | 临时 etcd v3.6.5 容器 `vc-leader-test-etcd`（测后停止）；`VC_TEST_ETCD_ENDPOINT=127.0.0.1:23790 go test -race -count=1 -v ./pkg/leader/...` | 不可达时取消 0.30 秒返回；原有单主与接任用例通过，接任 0.17 秒，说明停机仍主动撤销租约（[输出](../../../eval/verification/2026-11-16-go-modules/review2-leader.txt)） |
| 4 修复前 | 临时对照测试（未提交），按原 cmd 接线进行本机回环 Kitex 调用 | 服务端处理器没有截止时间；422 业务错误到调用方后无法还原。第一次运行因测试处理器未用指针，Kitex 注册时 panic，属测试代码错误（[失败](../../../eval/verification/2026-11-16-go-modules/review2-rpc-before.txt)、[重跑](../../../eval/verification/2026-11-16-go-modules/review2-rpc-before-2.txt)） |
| 4 修复后 | `go test -race -count=1 -v ./pkg/rpc/...` | 服务端处理器剩余时间在 (0, 2s] 内；业务错误含 details 跨进程还原；未接入 TTHeader 的旧客户端收到业务错误仍为失败；300ms 客户端超时及时返回 `ErrRPCTimeout`，服务端处理器以 `DeadlineExceeded` 结束（[输出](../../../eval/verification/2026-11-16-go-modules/review2-rpc-4.txt)）。中间两次失败：仅改客户端时业务错误仍未还原（[输出](../../../eval/verification/2026-11-16-go-modules/review2-rpc-2.txt)），改服务端后通过（[输出](../../../eval/verification/2026-11-16-go-modules/review2-rpc-3.txt)），最后改为只随公共选项启用并复测。另有[首轮输出](../../../eval/verification/2026-11-16-go-modules/review2-rpc.txt)与[新客户端调旧服务端核对](../../../eval/verification/2026-11-16-go-modules/review2-rpc-compat.txt)：调用成功，但没有截止时间，业务错误也无法还原 |
| 5 | 仅文档 | 回填 SQL 未在真实或演练数据上执行 |
| 回归 | `go build ./...`、`go vet ./pkg/... ./services/...`；`go test -race -count=1 -short ./pkg/...` | 编译与 vet 通过（[输出](../../../eval/verification/2026-11-16-go-modules/review2-build-vet.txt)）。`pkg/auth` 的 `TestTokenSignVerify` 一次失败（“tampered accepted”），本轮未改该包，单独重跑 3 次均通过，判定为该用例篡改末两位签名字符的既有偶发问题，未处理（[失败](../../../eval/verification/2026-11-16-go-modules/review2-pkg-short.txt)、[重跑](../../../eval/verification/2026-11-16-go-modules/review2-auth-rerun.txt)） |

### 未完成与疑问

- order、cart、product、user 的 cmd 和 gateways 按约定由其他人接入 `rpc.ServerOptions`、`rpc.ClientOptions`。接入前这些调用链仍没有超时传递，业务错误也无法跨进程还原；两端都接入后才完整生效。混用时调用本身不受影响（见兼容核对输出）。
- 发现 1 的残余窗口：关单事务写标记后、提交前的毫秒级时间里，如果回调已把并发新建的支付单改为成功，payment 侧不会记异常。这种情况由 order 消费 `payment.succeeded` 时“交易已关闭但已到账”转死信兜底。
- 待退款异常仍只是记录，自动原路退款依赖尚未开始的退款模块。
- 未在完整 Compose 中验证：真实 RocketMQ 上的顺序消息退避与停机重投、服务间真实 Kitex 超时、迁移 0003 及 0004 回填演练。

### 启用与回滚

- payment 先执行迁移 0003 再部署；回滚执行 `0003_trade_closed.down.sql`（关单标记丢失后，关单前新建的支付中单只能靠 order 侧死信兜底）。
- Kitex 选项变更无数据影响，回滚即恢复原接线。order 迁移 0004 的回填与回滚见 `docs/platform/11-部署与可观测性.md` §6。

### 提交

`04f92a8`（payment 关单标记）、`63da6fc`（消费退避与停机）、`6648c8a`（选主取消）、`0109a76`（Kitex 超时选项）、`f56885b`（0004 上线回填文档）。
