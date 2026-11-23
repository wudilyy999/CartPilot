# Go 商家网关订单列表和详情

- 需求为 M-ORD-01/02，基于 `59fd311`。网关从当前商家员工会话取店铺，要求 `orders.view`。订单域列表按店铺分片读取，详情按单号路由后在主表校验归属。买家隐藏订单不影响商家履约视图。
- 支持状态、付款时间、订单号和商品名搜索、分页与发货临期筛选。列表和详情使用已有订单密文快照，常规接口只给脱敏名称和手机号，地址整段隐藏。详情使用真实订单行、金额与状态记录。
- [网关](../../../gateways/merchant-gateway/orders.go)、[查询](../../../services/order/internal/service/shop_orders.go)、[分片索引迁移](../../../services/order/migrations/0011_shop_order_list.up.sql)。启动升级服务前执行订单库迁移 0011。回滚时先回滚网关和订单服务，再按需移除已新增的索引。
- 短测和两入口离线编译通过，短测实际验证密文上下文隔离及脱敏。Docker 未运行，MySQL 的归属、历史单、筛选回归按短测跳过。[验证日志](../../../eval/verification/2026-11-18-merchant-orders-read/checks.log)、[源码指纹](../../../eval/verification/2026-11-18-merchant-orders-read/source.txt)。
- 当前上线边界为按店铺索引读现有分片，尚无 Canal 列表投影。手机号后四位搜索、资料明文审计、备注写入和导出待补。已退金额来自订单售后投影，预计结算不等于实际账单。
