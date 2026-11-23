# Go 商家助手：库存预警与滞销提醒

- 需求与范围：基于 `cf2dedf` 实现 `list_low_stock`、`list_slow_movers` 的事实查询，保持 `data/source/verified_at/card` 和现有卡片字段。实现由库存服务、商品服务和商家网关组成，实际内网路由接线及文案由后续提交完成。
- 数据来源：同一次工具请求固定 UTC 毫秒截止时间，以库存台账 `stock_ledger.created_at` 取左闭右开区间 `[verified_at - 30×24h, verified_at)`，按 SKU 汇总 `biz_type='confirm'` 的 `delta_sold`。这是库存确认时间口径下的普通订单毛件数，包含后来退款的普通订单，不含预占、释放、秒杀及历史累计 `sku_stock.sold`。秒杀确认只更新活动池，普通台账不记录该类已售件数。
- 核对方式：按卡片 SKU、核对时间和上述窗口重查台账；可售与预警线取库存服务。商品标题、规格、状态和当前售价（分）取商品服务已生效的规格，尚未同步库存、退役、删除或非在售规格不计入。商品与库存是分服务读取，核对时如发生改价、上下架或库存变动，现值可能已变，不构成跨服务同刻快照。
- 补货：可售不高于预警线，或以近 30 天件数计算不足卖 7 天。建议量为 `max(30 天确认件数, 2×预警线) - 可售`。售罄优先，其次按 `30 天确认件数×当前规格售价` 降序，再按 SKU ID 升序；只在展示时把日均销量保留一位小数。
- 周转：按商品汇总当前在售规格的可售和确认件数。有库存且近 30 天无销量（`cover_days=null`）或原始周转天数严格大于 45 才入榜；有销量时天数向上取整。货值按每个规格的 `可售×当前售价` 加总，按货值降序、商品 ID 升序。两个卡片最多 10 条，`total`、售罄数和滞销货值合计覆盖全部命中项；无命中省略卡片。
- 权限和接线：在通过内网密钥检查后，`list_low_stock` 接 `g.require("inventory.view", g.lowStockTool)`，工具 scope 为 `inventory.read`；`list_slow_movers` 接 `g.require("products.view", g.slowMoversTool)`，工具 scope 为 `product.read`。两个方法均为 `func (g *gateway) …(ctx context.Context, c *app.RequestContext)`。处理器要求当前会话仍有 `assistant.use`，核对请求主体的员工、店铺、角色、读取 scope，不接收查询参数；两个服务的店铺 ID 都来自会话。当前接线面向页面的用户会话，商家对话委托令牌尚未接入。
- 启用与回滚：先给库存库应用 `0008_stock_insight_sales`，再更新库存服务及商家网关，最后接路由。新增覆盖索引 `(sku_id, biz_type, created_at, delta_sold)`；保留库存列表 `(shop_id, sku_id)` 与原流水翻页索引。回滚先撤路由并回退两端版本，再执行 `0008` 的 down 迁移删除索引；不改业务数据和配置。
- 源码：[库存查询](../../../services/inventory/internal/service/stock_insights.go)、[库存 RPC](../../../api/idl/inventory.thrift)、[索引迁移](../../../services/inventory/migrations/0008_stock_insight_sales.up.sql)、[网关计算](../../../gateways/merchant-gateway/stock_insights.go)。

## 验证

- 回归通过：用共用 Go 缓存运行 `go test -count=1 -v ./services/inventory/... ./gateways/merchant-gateway ./api/gen/inventory/...`，临时 MySQL 8.4 与 Redis 由测试启动。第二轮补上并通过真实库存 Kitex 读链路及无规格编码的链接验证。真实数据覆盖时间窗边界、重复确认、关单释放、秒杀、他店与退役过滤；`EXPLAIN ANALYZE` 显示新覆盖索引对 SKU、确认类型和时间做范围扫描。网关以临时 Redis 验证会话和实时权限，商品及库存客户端替身覆盖逐规格售价、跨页汇总、边界规则、并列排序、条数上限和空卡片。
- 证据：[首轮输出](../../../eval/verification/2026-11-18-merchant-stock-insights/go-test.log)、[复测输出](../../../eval/verification/2026-11-18-merchant-stock-insights-rpc/go-test.log)、[其他库存客户端编译](../../../eval/verification/2026-11-18-merchant-stock-insights-rpc/other-inventory-clients.log)、[源码指纹](../../../eval/verification/2026-11-18-merchant-stock-insights-rpc/source.txt)。Harness 命令入口在系统 Python 缺依赖，[原始输出](../../../eval/verification/2026-11-18-merchant-stock-insights/harness-impact.log)；用同一 [路径判定函数](../../../eval/verification/2026-11-18-merchant-stock-insights/harness-path-scope.log) 复核未命中，且未变更工具定义、返回契约或模型运行逻辑，无需冒烟。
- 待验收：当前 Go 提示标题把仅触及预警线的规格也写成“不够卖 7 天”，并把货值最高的商品写成“最慢”；库存列表的 `low_only` 也只按预警线筛选。由文案和路由接线方处理。未验证运行中的商品/库存/网关完整链路、大店延迟或生产效果。

## 路由与对话复测

主分支合入 `23aaafe`、`44d1fb6`。四类现有卡片共用商家内网读工具。页面以有效员工会话调用。对话使用绑定店铺、员工、原会话及单次运行号的最多 210 秒委托。签发和使用时均核对权限，员工失去原权限或会话撤销，后续查询即拒绝。委托仅供四种只读提醒。工具响应省略会话标识。

补货标题覆盖预警线及销量两条触发规则，跳转在库商品列表。周转标题与货值排序一致，明细显示真实时间窗口和计价口径。销量未纳入秒杀，退款不冲减普通订单库存确认件数。没有实测大店铺两类扫描的延迟。

[合入回归](../../../eval/verification/2026-11-18-go-platform-compose/merchant-insights-and-delegation-race.txt)中商家网关与库存通过，智能体的旧夹具误带会话导致原“无会话”断言失败。已明确清空该用例的会话，保留原拒绝断言。[最终助手回归](../../../eval/verification/2026-11-18-go-platform-compose/agent-domain-retest.txt)。

在相同评测配置下留存[基线 HTML](../../../eval/verification/2026-11-18-merchant-agent-delegation-baseline/report.html)与[候选 HTML](../../../eval/verification/2026-11-18-merchant-agent-delegation-candidate/report.html)。完整安全契约存在跳过项，真实模型关卡没有执行。只能依据 Go 回归判断会话与权限，真实模型质量不作验收结论。

## 大店铺与局部失败

`8375a5e` 为单次补货或周转读取限制 5,000 个未退役库存行，两秒查询预算；同一网关进程的同店同类并发共用事实查询。超上限或货值不能以客户端整数分准确表示时返回降级。工作台并行读取授权类别，来源不可用时保留其他有效卡片并明示部分缺失。历史对话卡片保留当时生成的结果，业务权限变更目前只阻止新的数据读取。

[隔离商家真实联调](../../../eval/verification/2026-11-18-go-platform-compose/merchant-compose-active-source.txt)使用 `566cde2`，通过真实验证码登录、买家已付款订单查询，及由真实库存和商品数据生成补货与周转卡片。新的扫描和会话边界在[候选源码回归](../../../eval/verification/2026-11-18-go-platform-compose/agent-domain-retest.txt)及[网关回归](../../../eval/verification/2026-11-18-go-platform-compose/final-gateway-race.txt)覆盖，生产负载效果未知。

## 安全契约完整复测

另启隔离 Redis 后，[原始回归报告](../../../eval/verification/2026-11-18-merchant-agent-real-contracts/report.html)记录 1,598 项确定性契约通过，零跳过。[证据检查](../../../eval/verification/2026-11-18-go-platform-compose/merchant-harness-verify.txt)通过。真实模型阶段因缺少模型凭据未执行，模型效果与调用费用仍未知。
