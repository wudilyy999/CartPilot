# Go 秒杀与营销消费

## 需求与范围

补齐 marketing 的秒杀子域（docs/platform/08 §4、06 A-MKT-03..05、04 B-FS-01..04），并让券的核销/退回由订单事件驱动。秒杀主体由子 agent 在分支 `codex/marketing-flash`（基于 `ef4b1de`）开发，root 拷入主线后整合消费与定时任务。本记录只覆盖 marketing 服务；order 秒杀专用建单、inventory 活动库存划拨与归还、网关路由尚未实现。

## 变更

秒杀（提交 `54d691a`）：

- 场次与报名：`flash_session`、`flash_activity_sku`（唯一 `(session_id, sku_id)`），同参数重复报名幂等，参数变化返回 `IDEMPOTENCY_KEY_REUSED`。报名即以活动 SKU 为幂等键向库存划拨活动库存（`allocating → pending`）；驳回或结束走 `returning → ended` 归还未售数，归还结算必须与本地已售数一致。划拨/归还意图先落库，响应丢失后由 `ResumeTransfers` 用同一键重放。
- 预热：开始前 10 分钟，单个 Lua 脚本写入元数据、可售数、限购、预约流和消费组；已有部分键视为异常而不是覆盖。Redis 可售数比活动库存少 1% 安全余量。
- 资格令牌：先过资格检查（地址归属、账号年龄、黑名单、设备/IP 频率，由注入端口实现），再用 Lua 签发与用户、地址绑定的 30 秒一次性令牌；同一用户重复取令牌返回同一个。
- 抢购：单个 Lua 内完成令牌核对、限购、扣可售、写预约流和预约快照；同一令牌重试返回同一预约，快照变化返回冲突。
- 转运：先认领未确认消息再读新消息，在活动行锁内写 `flash_reservation`、累加数据库配额与每人购买数并在同事务写 outbox `flashsale.reserved`，提交后才确认流消息。数据库再做一次配额与限购闸门，Redis 计数丢失时也不会超卖。
- 结果：消费 `flashsale.created/failed` 与 `order.paid/closed`，乱序到达时以 `marketing_order_result` 记住订单终态；失败或关单的预约在行锁内标记待回补，再执行回补 Lua，回补失败保留意图下次重试。
- 对账：活动行锁内对比数据库预约与 Redis 快照（剩余 + 占用 = 预算、逐买家数量、逐预约状态），不一致即冻结入口并写 `flashsale.frozen` 告警，不从数据库重建库存。结束时先封入口，等待预约全部转运、订单进入终态、回补完成后才归还库存。

营销消费与定时任务（本次）：

- `cmd` 接入 `cg_marketing` 消费 `vc_order` 的 `paid || closed`：支付成功把锁定券改为已使用，关单退回（已过期的置为过期）；去重标记与业务同事务。
- 失败分类：非法载荷、未知事件、状态矛盾（同一交易先 paid 后 closed）、记录不存在、幂等冲突按永久失败转入本服务 `mq_dead_letter`（新增迁移 `0003_dead_letter`）；数据库、Redis 故障或秒杀未启用返回普通错误等待重投。原先这些都会无限重投，阻塞同一交易的顺序消息。
- 每分钟回收超时锁券：通过订单服务 `/internal/orders/state` 确认交易状态，已支付核销、已关闭或不存在退回、待支付顺延 1 分钟，订单状态查不到时报错而不是按超时退回。新增必填配置 `ORDER_PAID_QUERY_URL`。停机时先等待回收任务退出再关数据库。

关键源码：`services/marketing/internal/service/flash*.go`、`events.go`、`services/marketing/cmd/main.go`、`services/marketing/migrations/0002_flash.up.sql`、`0003_dead_letter.up.sql`、`api/idl/marketing.thrift`。

## 验证

- 子 agent 分支最后一轮数据库测试日志 `/tmp/voyacart-marketing-race-02.log` 在运行中被中断，只覆盖到券回收用例，不计为通过。
- 拷入主线后串行运行 `go test -race -p 1 -count=1 -v ./services/marketing/...`：23 个用例全部通过（[记录](../../../eval/verification/2026-11-16-go-modules/marketing-flash-race.txt)），覆盖并发不超卖、同令牌并发重试、并发限购、转运前崩溃与提交后未确认、outbox 失败回滚、回补失败与响应丢失、乱序终态、结束等待、划拨/驳回重放、Redis 丢失冻结、数据库闸门、资格与令牌过期。
- 加入失败分类后再次运行，24 个用例全部通过（[记录](../../../eval/verification/2026-11-16-go-modules/marketing-consumer.txt)），新增用例确认四类永久失败带 `ErrPermanent`、秒杀未启用不会被丢弃。
- 以上是模块测试，未在 Compose 中验证真实 RocketMQ 投递和 Redis Cluster；独立审阅尚未进行。

## 启用与回退

先执行 `0002_flash`、`0003_dead_letter` 迁移并配置 `ORDER_PAID_QUERY_URL`，再启动新版本。回退时先停消费者，确认 `mq_dead_letter` 中没有待处理消息后再执行 down 迁移；`0002_flash` 的 down 会删除秒杀数据，活动进行中不能回退。

## 未完成

- `cmd` 尚未构造秒杀后端（`service.Flash` 为空时秒杀 RPC 返回降级）：需要 inventory 的活动库存划拨/归还接口、user 的资格检查适配，以及定时调用 `RunFlashJobs` 的选主任务。
- order 尚未消费 `flashsale.reserved` 创建 5 分钟支付期限、`stock_source=flash` 的订单，也不发 `flashsale.created/failed`。
- 买家网关 B-FS-01..04 与运营网关 A-MKT-03..05 路由未实现。
