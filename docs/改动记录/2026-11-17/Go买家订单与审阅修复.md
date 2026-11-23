# Go 买家订单、支付路由与审阅修复

前序记录：[Go 结算会话与提交订单](../2026-11-16/Go结算下单链路.md)、[Go 审阅修复：试算锁券与结算入账](Go审阅修复-试算锁券与结算.md)。

## 需求

1. 买家订单：列表（待付款按交易合并、游标翻页、待评价与售后派生筛选）、详情、取消、催发货、确认收货、再买一单、删除、物流轨迹（docs/platform/04 B-ORD-01..07、B-LOG-01）。
2. 买家网关接入结算、下单、收银台、支付与订单全部路由（B-CHK、B-PAY、B-ORD、B-LOG），JSON 与 `web/packages/contracts`、`web/apps/buyer/src/lib/types.ts` 一致。
3. 处理独立审阅对订单与通知改动提出的问题。
4. 整合并行开发分支：智能体与模型网关、购物车修复、试算锁券与结算入账。

## 具体变更

| 内容 | 说明 | 关键源码 | 提交 |
|---|---|---|---|
| 买家订单查询 | 列表、详情、交易视图、催发货（每单 24 小时一次）、再买一单、软删除；结算会话先认领再下单，`(buyer_id, checkout_session_id)` 唯一兜底；完成事件带佣金与平台补贴 | `services/order/internal/service/query.go`、`service.go`、迁移 `0007_buyer_orders` | `57c168e` |
| 收货地址密文绑定买家 | 加密附加信息由固定值 `order.receiver` 改为 `order.receiver:{buyer_id}`，换买家无法解开别人的密文 | `services/order/internal/service/checkout.go` `receiverAAD` | `57c168e` |
| 催发货通知商家 | notify 消费 `order.remind_ship` 给店铺发站内信 | `services/notify` | `3c67ce4` |
| 购物车批量快照 | 网关 `loadCart` 一次 `GetSkus`，与库存查询并行 | `gateways/buyer-gateway/cart.go` | `70fd544` |
| 智能体整合 | `codex/go-agent` 9 个提交并入，无冲突 | `services/agent`、`services/llm-gateway` | `0cfcd7a`…`7861165` |
| 试算与结算入账 | 每张店铺单至少实付 1 分、分组背包求最优券组合、锁券指定 `coupon_ids`、佣金超过实付时由平台补贴补足、消费 `order.completed` 入账（详见专门记录） | marketing、settlement | `3c9c287` `80db4ae` `a4893de` `ee08e86` `c12a190` |
| 下单锁定试算选中的券 | `couponLocks` 返回模板与券号两列，按模板排序；给了模板缺券号直接返回 `InvalidField coupon_id` | `services/order/internal/service/checkout.go`、`api/idl/order.thrift` | `9110c9f` |
| 售后结算地址 | aftersale 默认 `SETTLEMENT_SERVICE_ADDR` 由 8896（通知服务端口）改为 8897 | `services/aftersale/cmd/main.go` | `5900066` |
| 买家网关交易路由 | 17 条路由：结算会话创建/查询/修改、提交订单（幂等键透传给订单服务）、按幂等键查下单结果、收银台、发起支付（金额取交易单，不信任客户端）、支付结果、订单列表/详情/轨迹/取消/催发货/确认收货/再买一单/删除；已支付返回 `TRADE_ALREADY_PAID`，已关闭或超时返回 `TRADE_CLOSED` | `gateways/buyer-gateway/trade.go`、`app.go`、`main.go` | `f667c73` |
| 审阅修复：试算越界 | 订单服务分摊前校验营销试算：店铺券 ≤ 店铺金额 − 1 分，平台券 ≤ 券后合计 − 店铺数；越界返回错误，不再进入分摊后 panic（营销服务版本不一致时可能出现） | `services/order/internal/service/checkout.go` | `072dab5` |
| 审阅修复：取消与支付并发 | 买家取消先查到待付款、加锁前支付回调先落定时，原来静默返回成功；现在已付款等状态返回冲突，已关闭视为同一结果，超时关单仍静默 | `services/order/internal/service/service.go` `closeTrade` | `072dab5` |
| 审阅修复：跨进程错误与截止时间 | order、product、agent、llm-gateway 服务端改用 `rpc.ServerOptions`，order 调 inventory/product/marketing/user 改用 `rpc.ClientOptions`。之前这些服务没有 TTHeader 元信息处理，网关收到的 404/409/412/422 全部变成 500，order 也收不到网关的截止时间，网关已回 504 时订单服务仍可能继续落单 | `services/{order,product,agent,llm-gateway}/cmd/main.go` | `202146a` |
| 审阅修复：按请求号查询下单结果 | 订单服务没有该请求号的订单时，再看网关幂等记录：原请求仍在处理（含超时后结果未知、占用未过期）返回 `processing`，前端继续等待，不会误判为没下单而换号重下 | `gateways/buyer-gateway/trade.go` `orderByRequest`、`pkg/idempotency` `InFlight` | `f463c3a` |
| 审阅修复：真实 Kitex 跨进程测试 | 新增在本机回环地址启动真实 Kitex 服务的用例：412/422/409 的状态与详情原样到达前端，`IDEMPOTENCY_IN_PROGRESS` 可重试且不缓存；网关超时返回 504 `OUTCOME_UNKNOWN` 时服务端上下文被取消、按请求号查到 `processing`；确认收货、催发货频控、删除、支付状态、再买一单，以及换一个买家访问收银台/支付状态/订单/结算/确认收货均为 404 | `gateways/buyer-gateway/kitex_test.go`、`cart_test.go` | `f463c3a` |

## 审阅

- 订单与通知（`6cefafc..57c168e` 的 order、`3c67ce4` 的 notify）由独立只读审阅检查，提出 3 个 P1：试算越界 panic、取消与支付并发误报成功、收货地址附加信息变更导致旧密文无法解开。前两项已修复并补测试（`TestCheckoutRejectsOverCappedQuote`、`TestBuyerCloseLosesToPayment`）。第三项见“启用与回滚”。
- 买家网关交易路由（`f667c73`）由独立只读审阅检查，提出 1 个 P0、4 个 P1。P0 是跨进程调用时业务错误变 500、订单服务收不到截止时间（审阅者起真实 Kitex 进程实测发现）；P1 涉及按请求号查询在原请求未决时误报没下单，以及跨进程错误映射、超时取消与越权访问缺少测试。均在 `202146a`、`f463c3a` 修复并补测试。审阅原文没有单独保存，以上为整理后的结论。

## 验证方式与证据

均为本机 Docker 中 testcontainers 启动的真实 MySQL 8.4 与 Redis，`go test -race -p 1 -count=1`。

| 阶段 | 结果 | 原始输出 |
|---|---|---|
| 订单查询首次运行 | 失败：`TestListOrdersMergesPendingAndPaginates` 待发货计数为 3（测试数据与筛选口径不一致），修正后复测 | [order-test-1.txt](../../../eval/verification/2026-11-17-go-orders/order-test-1.txt) |
| 第二次运行 | 失败：Docker 查询容器端口超时，9 个用例未能启动 MySQL，与代码无关 | [order-test-2.txt](../../../eval/verification/2026-11-17-go-orders/order-test-2.txt) |
| 第三次运行 | order 全部通过 | [order-test-3.txt](../../../eval/verification/2026-11-17-go-orders/order-test-3.txt) |
| 通知催发货 | notify 全部通过 | [notify-test.txt](../../../eval/verification/2026-11-17-go-orders/notify-test.txt) |
| 指定券号锁券 | order 全部通过，锁定券号为 `[501, 601]` | [order-test-4-coupon-ids.txt](../../../eval/verification/2026-11-17-go-orders/order-test-4-coupon-ids.txt) |
| 结算合并后 | settlement 与 buyer-gateway 通过 | [settlement-gateway-after-merge.txt](../../../eval/verification/2026-11-17-go-gateway/settlement-gateway-after-merge.txt) |
| 审阅修复后 | order 全部通过（约 366 秒） | [order-test-5-review-fix.txt](../../../eval/verification/2026-11-17-go-orders/order-test-5-review-fix.txt) |
| 试算锁券与结算 | 见专门记录 | [2026-11-17-go-review](../../../eval/verification/2026-11-17-go-review/) |
| 交易路由审阅修复首次运行 | 失败：测试替身用值类型注册 Kitex 处理器，`RegisterService` panic 后清理卡住，直到 2 分钟测试超时 | [stage-kitex1-handler-panic-hang.log](../../../eval/verification/2026-11-17-go-gateway/stage-kitex1-handler-panic-hang.log) |
| 第二、三次运行 | 失败：`-race` 报测试替身的数据竞争（测试协程改字段时服务端协程在读），替身改为加锁并返回副本 | [stage-kitex2-stub-race.log](../../../eval/verification/2026-11-17-go-gateway/stage-kitex2-stub-race.log)、[stage-kitex3-stub-race.log](../../../eval/verification/2026-11-17-go-gateway/stage-kitex3-stub-race.log) |
| 交易路由审阅修复 | buyer-gateway、`pkg/idempotency`、`pkg/rpc` 全部通过，`go vet`、`gofmt` 无输出 | [trade-review-fix.txt](../../../eval/verification/2026-11-17-go-gateway/trade-review-fix.txt) |
| 订单服务改用统一 RPC 选项后 | order 全部通过（约 360 秒） | [order-test-6-rpc-options.txt](../../../eval/verification/2026-11-17-go-orders/order-test-6-rpc-options.txt) |

买家网关交易路由用模拟下游的 7 个用例覆盖：购物车结算只带已勾选的有效行、选券的 null 表示不用券、提交订单幂等键透传且下游超时返回 504 并保留幂等键、收银台与支付金额取交易单（超时按已关闭、他人交易 404）、订单详情的评价入口与轨迹排序、列表条目映射、取消与再买一单。`go vet ./gateways/...` 通过。审阅修复后补了真实 Kitex 跨进程用例（服务端为测试替身，不连真实订单库）；仍没有跑过从下单到支付再到结算的多服务联调。

## 启用与回滚

- **收货地址密文**：`57c168e` 起附加信息绑定买家。之前写入的订单（`0006` 之前为 `{}`，`0006` 到 `57c168e` 之间为固定附加信息的密文）打开详情会解密失败返回 500。本项目目前只有开发与测试数据库，没有需要保留的订单数据，上线前须清空旧订单库；若有需要保留的数据，须先用旧附加信息解密、按新规则重新加密，`{}` 的旧行单独处理。
- **试算越界校验**：只在营销服务返回越界结果时生效，正常结果的分摊与金额不变；回滚 `072dab5` 即恢复原行为（越界时 panic）。
- **取消冲突**：回滚 `072dab5` 后买家取消在并发支付下会重新出现误报成功。

## 未完成

- 售后、优惠券、评价、秒杀、个人中心、通知流与助手的买家路由，以及商家网关、运营网关仍在开发。
- 支付退款、物流签收自动确认收货、商家冻结下游处理、库存预警事件。
- 多服务联调与压测尚未进行。
