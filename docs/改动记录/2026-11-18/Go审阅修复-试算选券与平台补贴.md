# Go 审阅修复：试算选券与平台补贴

前次记录：[试算锁券与结算入账](../2026-11-17/Go审阅修复-试算锁券与结算.md)。Astra Ultra 补审了早期试算、锁券、订单与结算修改，在 `b53f40f` 上发现两项 P1。以下修复以 `219e710` 为基线，已合入 `codex/go-platform`。

## 需求与变更

- **第一笔平台券订单也能结算。** `order.completed` 入账时，平台券补贴记入平台成本账户。补贴转佣金和转商家待结算允许该账户记负余额，退款按既有规则冲回。通用记账入口仍受余额检查约束。关键源码为 [settlement/service.go](../../../services/settlement/internal/service/service.go)，合入提交 `834821d`。
- **大篮子选券可控。** 试算去重等效候选，保存背包回溯链并复用可达状态。每次试算共用约 50 万步精确搜索预算，耗尽后对剩余平台券按门槛贪心选券并记告警。保留店铺归属、使用门槛和每张店铺单至少实付 1 分的约束。关键源码为 [marketing/quote.go](../../../services/marketing/internal/service/quote.go)，合入提交 `4acd723`。

## 验证与证据

| 验证 | 结果 | 原始输出 |
| --- | --- | --- |
| 修复前后消费订单完成事件 | 修复前补贴余额为 0 时入账失败。修复后入账、重复消费及售后回冲通过 | [修复前](../../../eval/verification/2026-11-18-quote-settle-rr/p1-1-before-fix-settlement.txt)、[修复后](../../../eval/verification/2026-11-18-quote-settle-rr/p1-1-after-fix-settlement.txt) |
| 本机试算，50 店 × 20 张店铺券 × 30 张平台券 | 整额组修复前两次为 3.57 秒、3.38 秒，超过原测试的 1 秒上限。修复后为 8.31 毫秒、7.05 毫秒，触发贪心路径 | [修复前](../../../eval/verification/2026-11-18-quote-settle-rr/p1-2-before-fix-quote-norace.txt)、[修复后](../../../eval/verification/2026-11-18-quote-settle-rr/p1-2-after-fix-quote-norace-final.txt) |
| 修复分支真实数据库回归 | marketing、settlement、order 的竞态检测测试通过 | [营销与结算](../../../eval/verification/2026-11-18-quote-settle-rr/after-fix-settlement-marketing-race.txt)、[订单](../../../eval/verification/2026-11-18-quote-settle-rr/regression-order-race.txt) |
| 合入后复测 | 全量 Go 编译、marketing 与 settlement 静态检查及真实数据库竞态检测测试通过 | [合入复测](../../../eval/verification/2026-11-18-quote-settle-rr/merged-4acd723-race.txt) |
| Harness 影响检查 | 默认 Python 缺依赖。改用已有依赖重试，确认这批代码未涉及 Harness | [检查输出](../../../eval/verification/2026-11-18-quote-settle-rr/harness-impact.txt) |

## 启用与回滚

- 无新增配置和数据库迁移。试算选券变化沿用下单前复算和价格变化确认路径。
- 营销修复可以单独回滚。结算回滚保留已入账分录，旧版本可能拒绝新的补贴订单。回滚前需安排这部分订单延后入账，恢复后确认死信重放和对账结果。

## 未完成

- 贪心路径不保证全局最优。生产中的触发比例、优惠差额和尾延迟未知。
- 真实 RocketMQ 订阅与重放、跨进程订单到结算的完整链路尚未验证。上述性能数据来自本机单场景回归。
