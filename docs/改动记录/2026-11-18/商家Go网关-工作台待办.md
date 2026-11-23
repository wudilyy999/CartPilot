# 商家 Go 网关：工作台待办

- 需求与范围：基于 `566cde2` 落地 M-DASH-02，按 `dashboard.view` 和当次验权返回的各领域读取权限展示待办。领域调用只使用令牌绑定的店铺；查询参数不能改店铺或筛选口径。生产代码仅改 [路由](../../../gateways/merchant-gateway/http.go) 和 [待办处理器](../../../gateways/merchant-gateway/dashboard.go)。
- 实现：保留页面与 [mock](../../../web/mock-server/src/routes/merchant.ts) 使用的 `{todos: [{key, label, count, link, urgent}]}`。成功时无可展示项返回 `[]`；有权限的下游调用失败沿用网关错误响应，不输出未核实的计数。每个支持的领域最多读取一次，页大小为 1，只采用服务端汇总。

| 待办 | 权限 | 汇总口径 |
|---|---|---|
| 待发货、即将超时发货 | `orders.view` | `ListShopOrders` 的 `counts.paid` 和 `overdue_count`；后者和订单页的 `overdue=1` 一致，含已超时及未来 12 小时内到期，发货时限为付款后 48 小时。 |
| 待处理售后 | `aftersale.view` | `ListByShop` 的全店 `requested + returned`；只用截止时间距今不足 12 小时的新申请判断紧急，包含已逾期的新申请。 |
| 库存预警 | `inventory.view` | `ListShopStock.low_count`；按真实库存页口径，计全店未退役且可售量不高于阈值的规格。mock 仅计在售商品规格。 |
| 审核驳回 | `products.view` | `ListMerchantProducts` 按 `rejected` 筛选后的总数。 |

- 未完成项：商家侧 `ListShopWithdrawals` 没有状态筛选或分状态汇总，能按状态计数的 `ListOpsWithdrawals` 仅允许运营调用。`withdraw_review` 不输出；只拥有财务读取权限的员工在当前页面看到空待办，不能据此判断有没有提现在审。
- 回归与静态验证：使用 `GOCACHE=/tmp/voyacart-gocache GOPROXY=off`。第一次短测因测试替身嵌入字段重名未编译通过（[原始日志](../../../eval/verification/2026-11-18-merchant-dashboard-todos/short-first.log)）；第二次因测试替身缺少验权所需的店铺对象中断（[原始日志](../../../eval/verification/2026-11-18-merchant-dashboard-todos/short-retest.log)）。补齐后，`go test -short -count=1 -v ./gateways/merchant-gateway` 和 `go vet ./gateways/merchant-gateway` 通过，验证真实路由、令牌店铺隔离、动态权限、页面 JSON、四个来源拒绝误报和提现项缺省。[用例](../../../gateways/merchant-gateway/dashboard_test.go) · [最终短测](../../../eval/verification/2026-11-18-merchant-dashboard-todos/short-final.log) · [命令和退出状态](../../../eval/verification/2026-11-18-merchant-dashboard-todos/checks.txt) · [源码指纹](../../../eval/verification/2026-11-18-merchant-dashboard-todos/source.txt)。
- 真实链路与效果：短测使用 RPC 和 Redis 替身，未跑真实依赖和浏览器，容器用例由主控后续验证，生产效果未知。无需配置、迁移或数据修改；随商家网关构建启用，回滚本次提交即可撤销路由。

## 提现审核与临期补齐

主分支合入 `4107606`。`5c3c0d6` 使用结算商家列表新增的可选 `pending_review_count`，在同一个店铺统计中只计尚未审核的冻结申请。按原 `finance.view` 控制显示，待打款和已驳回不计入。售后临期包含待处理新申请和待确认退货，待发货用语同时覆盖临期与已到期。

兼容启用先更新结算再更新商家网关，老结算响应缺字段时不会报零件。无需数据迁移，回滚先回退网关。[真实结算与工作台权限回归](../../../eval/verification/2026-11-18-go-platform-compose/merchant-todos-finance-race.txt)通过。
