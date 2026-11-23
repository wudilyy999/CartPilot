# Go 指定商品券

## 需求与实现

基于 `dc27ca0` 补齐 M-MKT-01/03 与 B-MKT-01/02/04、B-CHK-01/04。沿用商家页面的 `product_ids`：空数组为全店通用，非空为指定 SPU。创建时排序、去重（最多 100 个唯一 SPU），营销调用已有 product.GetProduct 验证本店在售且店铺有效；查询失败原样返回，跨店或下架的商品返回字段错误。操作号原请求重放直接返回原模板，变更范围返回冲突。商家列表、统计详情、买家可领与我的券、领券回执返回字符串 ID 列表。商品详情和带 spu_id 的可领券按商品及其实际店铺筛选，店铺页与券中心仍展示相应范围的券，券面提示指定商品可用。

- `api/idl/marketing.thrift`、`api/idl/order.thrift`：可选字段兼容旧协议，Kitex v0.16.3 生成。复用原有 `coupon_template.scope JSON NULL`，写入排序去重的数字 SPU 数组；旧 SQL NULL、JSON null 与空数组均为全店通用。源码中旧版没有该字段的写入入口，无需新增 DDL 或回填。
- `services/marketing/internal/service/{shop_coupon,service,quote}.go`：范围持久化与商家查询，商品页过滤先于分页，试算使用适用行金额判断门槛及计算折扣。优惠上限为 min(适用行金额, 店铺总金额 − 1 分)，组合搜索与平台券门槛维持原规则。锁券事务重核对模板范围、归属、适用行及实际店铺券金额，范围变化或非适用行分得店铺券即拒绝；已锁记录按交易号重放，指定券 ID 不匹配返回幂等冲突。停止发放保留已领券的原使用权。
- `services/order/internal/service/{checkout,service}.go`：从服务端 SKU 快照取得 SPU、数量与价格，试算按范围分摊店铺券，再按剩余金额分平台券；范围写入结算定价指纹，新增字段为空时保持旧指纹结构。指定商品券建单时再次核对商品快照，锁券发送实际行分摊，落库沿用历史订单行优惠、实付、补贴与佣金口径。订单回执仍按原幂等键查询。
- 两端网关及现有 UI 沿用原路径；无范围修改接口，范围创建后固定。若模板数据被外部修改，新试算以当前范围计算，锁券拒绝旧范围，已生成的订单/核销历史保持原金额。

## 验证

- Go 1.27.3，`GOCACHE=/tmp/voyacart-gocache GOPROXY=off`；`go test -short -count=1 -v ./services/marketing/... ./services/order/... ./gateways/merchant-gateway ./gateways/buyer-gateway` 通过。新增无实库测试 TestScopedCouponLinePricing、TestShopCouponRowProductIDs 通过；依赖 MySQL/Redis 的用例在 short 档跳过。[最终短测](../../../eval/verification/2026-11-19-coupon/go-short-verified.log)
- 同路径 `go vet` 通过。[静态检查](../../../eval/verification/2026-11-19-coupon/go-vet-final.log)
- 共享契约、商家及买家前端 TypeScript 类型检查通过。[前端类型检查](../../../eval/verification/2026-11-19-coupon/web-typecheck.log)
- 阶段测试首次在新增用例中误用 session.Version 导致编译失败，已更正为 session.View.Version 后复测通过。[阶段失败](../../../eval/verification/2026-11-19-coupon/go-domain-short-stage.log)
- 原始 Kitex 生成日志、短测及指纹均保留于本 worktree `eval/verification/2026-11-19-coupon/`。
- 实库待主代理执行：`GOCACHE=/tmp/voyacart-gocache go test -count=1 -v ./services/marketing/internal/service -run TestShopCouponProductScope`；`go test -count=1 -v ./services/order/internal/service -run TestPlaceScopedCouponLocksAndWritesApplicableLines`；商家网关 `-run TestShopCouponScopedCreateGateway`；买家网关 `-run 'TestProductScopedCouponGateway|TestCheckoutIgnoresClientProductPriceAndScope'`。未启动 Docker、未执行真实外部链路及生产效果验收。

## 启用与回滚

营销、订单、两端网关和前端应成组更新后再创建指定商品券；营销已有共享 PRODUCT_SERVICE_ADDR 配置可直接使用。历史券不需迁移，新字段与现有数据兼容。指定商品券发放后旧营销版本会忽略范围，禁止直接恢复旧试算/锁券代码；须先排空新写入并处理仍可用的指定商品券（已领券与已建订单历史应保留），再按全店券兼容条件回滚。无 Compose 或 .env 变更。

关联版本：本独立功能提交（起点 dc27ca0）。

## 合入复审与实库补记

主线 `e860351` 后 GPT‑6.2 Astra High 独立审阅，修复全店券 SQL 错误作用域 `1b991bd`，商品选择器服务端搜索与分页 `5de9fac`。原全店券首次实库失败保留于 [日志](../../../eval/verification/2026-11-19-coupon/marketing-real-main.txt)，[营销复测](../../../eval/verification/2026-11-19-coupon/marketing-real-retry.txt)、[订单实际范围与分摊](../../../eval/verification/2026-11-19-coupon/order-real-main.txt)、[商家网关](../../../eval/verification/2026-11-19-coupon/merchant-gateway-real-main.txt)通过。买家结算通过正常结算会话入口核对权威价格；底层 CreateTrade RPC 仍为受信任域内合同，不作为买家可独立提交金额的入口。旧版营销不可直接用于在途指定范围券。
