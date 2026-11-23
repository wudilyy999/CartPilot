# Go 结算会话与提交订单

前序记录：[Go 商品与目录网关](Go商品与目录网关.md)、[Go 购物车与站内信网关](Go购物车网关.md)。后续的买家订单查询、网关路由与审阅修复见 [2026-11-17 Go 买家订单、支付路由与审阅修复](../2026-11-17/Go买家订单与审阅修复.md)。

## 需求

买家从购物车或“立即购买”进入结算页，看到按店铺分组的商品、可用券、运费和应付金额；切换地址、券、留言或数量后价格重新计算；提交订单时服务端复算价格、预占库存、锁定选中的券、按行分摊优惠并记录佣金费率快照，收货地址加密落库。前端合同见 `web/packages/contracts`（`CheckoutSession`、`PriceBreakdown`），接口见 docs/platform/04 B-CHK-01..05。

## 具体变更

| 内容 | 说明 | 关键源码 | 提交 |
|---|---|---|---|
| 商品批量快照 | product 新增 `GetSkus`：规格名、库存状态、店铺名、类目佣金费率一次返回 | `services/product/internal/service/sku.go` | `e8d7641` |
| 营销试算 | marketing 新增 `Quote`：每店最优店铺券，再在券后金额上选平台券（后由审阅改为分组背包，见 11-17 记录） | `services/marketing/internal/service/quote.go` | `e7a73bf` |
| 结算会话 | 会话存 Redis 15 分钟，版本为“会话选择 + 定价结果”的内容指纹；修改时比较版本后覆盖，旧版本返回 412 | `services/order/internal/service/checkout.go` | `6cefafc` |
| 提交订单 | 复算价格（与会话版本不一致返回价格已变化）、预占库存、按模板锁券、店铺券与平台券按最大余额法分摊到行、记录佣金费率、收货地址加密落库；失败时按已完成步骤撤销 | 同上 `PlaceOrder` | `6cefafc` |
| 迁移 | `0006_checkout`：店铺单加店铺名与平台补贴，`receiver` 改为密文二进制，新增 `order_discount_00..63` | `services/order/migrations/0006_checkout.*.sql` | `6cefafc` |

## 验证

本记录补写于 2026-11-17，对应提交时的测试输出未单独保存；同一套用例在后续提交上的完整运行见 11-17 记录（`order-test-3`、`order-test-4-coupon-ids`、`order-test-5-review-fix`，均通过）。

## 阶段失败

- 首次提交前 `gofmt -l` 报出格式问题、编译报未使用的导入，修正后再测；当时的原始输出未保存。

## 未完成（当时）

- 买家订单查询、收银台与网关路由尚未实现（已在 11-17 完成）。
- 试算采用贪心，审阅指出会漏掉更优组合并可能出现 0 元店铺单（已在 11-17 修复）。
