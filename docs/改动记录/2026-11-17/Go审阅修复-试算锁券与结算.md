# Go 审阅修复：试算锁券与结算入账

试算搜索上限与平台券入账说明已更新，见 [2026-11-18 补审修复](../2026-11-18/Go审阅修复-试算选券与平台补贴.md)。

前序记录：[Go 审阅修复：支付、库存与消息消费](../2026-11-16/Go审阅修复-支付与消费.md)、[Go 秒杀与营销消费](../2026-11-16/Go秒杀与营销消费.md)。本记录处理代码审阅对 marketing 试算/锁券（`e7a73bf`）与 settlement 订单完成入账提出的问题。分支 `codex/go-quote-settle`，开始于 `6cefafc`，中途按主控要求 rebase 到 `codex/go-platform`（`80db4ae`）。

## 需求（来自审阅）

任务 A：marketing 试算与锁券

1. 最低实付：店铺券、平台券都可能把店铺单减到 0 元；0 元单无法走支付，结算也要求实付 > 0。
2. 最优组合：原实现是贪心（每店先取最大店铺券，再在券后金额上选平台券），会漏掉更优解。反例：店铺商品 210 元，店铺券满 200 减 20、满 100 减 5，平台券满 200 减 50；贪心只省 20，最优为满 100 减 5 + 平台券，省 55。
3. 锁券只按模板选 id 最小的一张，可能锁到的不是试算展示的那张，也不优先用快过期的券。

任务 B：settlement 订单完成入账

1. 佣金基数是“行金额 − 店铺券”，不扣平台券，佣金可能大于实付（100 元商品用 98 元平台券：实付 2 元、佣金 5 元）。原校验 `commission > pay` 直接拒绝，这类订单无法入账。
2. settlement 尚未消费 `order.completed`，订单完成后不会自动分账。

## 具体变更

| 问题 | 修复 | 关键源码 | 提交 |
|---|---|---|---|
| 0 元店铺单 | 店铺券优惠封顶为“店铺商品金额 − 1 分”；平台券封顶为“店铺券后合计 − 店铺数 × 1 分”。封顶后为 0 视为不可用，原因为“每张店铺单至少实付 0.01 元” | `services/marketing/internal/service/quote.go` `heldCoupon.discount/option` | `3c9c287` |
| 贪心漏解 | 对每张平台券（以及“不用平台券”）做分组背包：在买家未指定的店铺上逐店扩展可达的店铺券合计（去重、超出“商品合计 − 平台券门槛 − 已指定店铺券”的预算即剪枝），取总优惠最大。不用平台券时没有预算约束，各店取最大店铺券即最优。可达集合超过 4096 时，这张平台券退回贪心（注释已说明）。买家指定或“不用”的店铺固定；指定平台券只评估那一张，该券用不上时按自动最优。总优惠相同时少用券优先，再比较排序后的 user_coupon id，小者优先 | 同上 `Quote`、`plan`、`prefer` | `3c9c287` |
| 展示口径 | 店铺券按该店商品金额展示；平台券按最终方案的店铺券后合计展示（`applicable`、`discount_cents`、“还差 X 元可用”）。返回结构不变 | 同上 | `3c9c287` |
| 锁错券 | `LockReq` 新增 `4: optional list<i64> coupon_ids`，与 `template_ids` 一一对应、同序，kitex 重新生成。指定时只锁这几张：须属于该用户、模板一致、unused 且未过期，否则返回 `COUPON_UNAVAILABLE`，整笔事务回滚；数量不对应返回参数错误。未指定时按 `expires_at, id` 选最早过期的一张。按 trade_no 的幂等语义不变 | `api/idl/marketing.thrift`、`api/gen/marketing/`、`services/marketing/internal/service/service.go` `Lock` | `80db4ae` |
| 佣金 > 实付 | 校验改为 `commission ≤ pay + subsidy`。分录：收款清算 → 平台佣金（min(佣金, 实付)）；收款清算 → 商家待结算（实付剩余）；平台补贴 → 平台佣金（佣金超出实付部分）；平台补贴 → 商家待结算（补贴剩余）。商家待结算合计恒为 pay + subsidy − commission。佣金 ≤ 实付时分录与旧版完全相同，已记账订单的内容指纹不变 | `services/settlement/internal/service/service.go` `SettleOrder` | `18260e6` |
| 未消费订单完成 | `HandleEvent` 新增 `order.completed`：`order_no`、`shop_id`（字符串）、`pay_cents`、`platform_subsidy_cents`、`commission_cents`。金额字段用指针区分“缺失”和“0”，缺失、格式不对或 `shop_id` 不合法返回 `mq.ErrPermanent`；金额不合法由 `SettleOrder` 返回 400 参数错误，公共消费层转入死信。`cg_settlement` 订阅加上 `"vc_order": "completed"`，只改这一行 | `services/settlement/internal/service/events.go`、`services/settlement/cmd/main.go` | `18260e6` |
| 文档 | 08 §6.1 订单完成分录、佣金大于实付的例子与 `order.completed` 字段；10 §1 中 `cg_settlement` 在 `vc_payment`、`vc_merchant` 上注明订阅标签（`vc_order` 的 completed 主线已注明） | `docs/platform/08-核心链路与一致性.md`、`docs/platform/10-消息与异步任务.md` | `ed0d579` |

已核对：主线 `services/order/internal/service/service.go` 的 `transOrder` 在 `completed` 时产出上述五个字段，`shop_id` 为字符串，三项金额为整数，与消费端一致。

## 验证方式与证据

均在本机 Docker 中由 testcontainers 启动的真实 MySQL 8.4 上运行，`go test -race -p 1 -count=1`，每次只测一个包。原始输出（含当时的提交号与工作区状态）：

| 阶段 | 结果 | 原始输出 |
|---|---|---|
| 改动前基线（`6cefafc`） | marketing、settlement 均通过 | [baseline-marketing.txt](../../../eval/verification/2026-11-17-go-review/baseline-marketing.txt)、[baseline-settlement.txt](../../../eval/verification/2026-11-17-go-review/baseline-settlement.txt) |
| A 试算（未提交工作区） | `TestQuote*` 5 个通过 | [a1-quote-run1.txt](../../../eval/verification/2026-11-17-go-review/a1-quote-run1.txt) |
| A 锁券（未提交工作区） | marketing 全包 31 个通过 | [a2-marketing-full.txt](../../../eval/verification/2026-11-17-go-review/a2-marketing-full.txt) |
| B 结算（rebase 后，未提交工作区） | settlement 全包 8 个通过 | [b1-settlement-run1.txt](../../../eval/verification/2026-11-17-go-review/b1-settlement-run1.txt) |
| 最终（`ed0d579`，工作区干净） | `go build ./...`、`go vet ./services/marketing/... ./services/settlement/...` 通过；marketing 31 个、settlement 8 个通过 | [final-build-vet.txt](../../../eval/verification/2026-11-17-go-review/final-build-vet.txt)、[final-marketing.txt](../../../eval/verification/2026-11-17-go-review/final-marketing.txt)、[final-settlement.txt](../../../eval/verification/2026-11-17-go-review/final-settlement.txt) |

新增与改动的测试：

- `TestQuoteBeatsGreedy`：审阅反例得到满 100 减 5 + 平台满 200 减 50；指定满 200 减 20 时该店固定、平台券显示“还差 10.00 元可用”；指定平台券 + 不用店铺券。
- `TestQuoteTiePrefersFewerCoupons`：总优惠同为 30 元时选单张平台券；两张同规则平台券选 id 小的。
- `TestQuoteKeepsOneCentPerShop`：全额店铺券 50 元只减 49.99；1 分店铺单的店铺券不可用并给原因；两店平台立减 98 元在 98 元合计下只减 97.98；店铺券已减到 1 分后平台券不可用。
- `TestQuotePicksBestPerShopThenPlatform` 末段按新语义调整：锁走 9 折券后商品 205 元，不用满 100 减 10、改用平台券多省 10 元（旧断言是贪心结果）；新增 195 元时平台券按最终方案显示“还差 15.00 元可用”。
- `TestLockSpecifiedCoupons`：他人的券、模板不符、后一张不符、同一张券指定两次都返回 `COUPON_UNAVAILABLE`，且没有锁住任何一张；数量不对应为参数错误；指定锁定后，另一交易再次指定同一张被拒。
- `TestLockPicksEarliestExpiry`：后领、但更早过期的券被锁。
- `TestSettleOrderCommissionAbovePay`：实付 2 元、补贴 98 元、佣金 5 元 → 商家待结算 95 元、佣金 5 元、收款清算与补贴归零，3 条分录合计 100 元；佣金 100.01 元被拒；重复记账幂等；同单号佣金不同返回 `PAYLOAD_MISMATCH`。
- `TestOrderCompletedEvent`：同一事件处理两次只入账一次；格式错、缺订单号、缺/非字符串/非法商家、缺任一金额、金额非整数共 9 种都返回 `mq.ErrPermanent`；佣金超限返回不可重试的 4xx 业务错误。

未验证：真实 RocketMQ 上 `vc_order:completed` 的投递、`cg_settlement` 订阅变更在现有 broker 上的生效、死信回放，以及 order → settlement 端到端分账。上述均不能由模块测试代替。

## 阶段失败与调整

- 本次没有出现失败的测试运行。
- 实现过程中修正过一条测试设想：原想用“店铺满 100 减 10 + 平台满 300 减 20”和“平台立减 30”演示同额时少用券，核对后发现店铺券与立减券可以叠加（共省 40 元），两种方案并不同额。改为用平台满 310 减 30 构造真正同额的场景。这个错误只存在于草稿，没有进入提交，也没有对应的测试运行。
- `TestQuotePicksBestPerShopThenPlatform` 的旧断言以贪心结果为准，已按新语义改写（见上），不是放宽断言。

## 启用与回滚

- 无数据库迁移，无配置项。`LockReq.coupon_ids` 是 optional 字段，旧调用方不传时行为只有一处变化：同模板多张券时改锁最早过期的一张。
- 试算结果会变化（更优组合、1 分封顶）。已有结算会话在下单时会复算，结果变化时由 order 现有逻辑返回 `PRICE_CHANGED`，买家确认后才下单。
- settlement 先于（或同时与）order 新载荷上线即可：order 主线已产出完整字段。部署前先执行 `deploy/compose/rocketmq/topics.sh`（幂等）确认 `cg_settlement` 存在；消费组订阅关系随进程启动更新。
- 平台补贴账户余额不足时，`SettleOrder` 返回 `INSUFFICIENT_BALANCE`（422，不可重试），消息直接进死信。补贴账户的资金来源由运营流程负责，上线前需确认已入金，否则订单完成会批量进死信。
- 回滚：回退 `18260e6` 后 settlement 不再订阅 `order.completed`，已入账分录保留（按 biz_no 幂等，重新上线不会重复记账）；回退 `80db4ae` 需同时回退 order 侧传 `coupon_ids` 的接线；`3c9c287` 可单独回退。

## 未完成

- order 侧锁券传 `coupon_ids`（由主控负责）；在接线前，下单仍按模板锁券（最早过期的一张），可能与试算展示的那张不同，但优惠规则一致。
- 背包退回贪心的 4096 上限没有压测数据，实际触发频率与试算延迟未知。
- 平台补贴账户入金流程、补贴不足的告警与处理未实现。
- 退款对已入账佣金、补贴的冲回（08 §5）未实现。

## 关联代码版本

`3c9c287`、`80db4ae`（任务 A，原分支提交 `6e3ad10`、`84130d4`，已并入 `codex/go-platform`）；`18260e6`、`ed0d579`（任务 B 代码与平台文档），以及本记录所在提交。分支 `codex/go-quote-settle`，未推送。
