# Go 商家网关单笔与批量发货

- 需求为 M-ORD-03/04，基于真实运费提交 `76ccc90` 和订单读接口 `e4e06e6`。员工需有 `orders.ship`，域服务用会话店铺和订单号加锁核对归属。发货只从 `paid` 进入 `shipped`，同时保存运单、状态日志和 `order.shipped`。同单原运单可重放，改填运单或用同一运单发另一单会被拒绝。批量最多 100 笔，逐条返回结果，未确认的行可以重试。
- 发货前检查订单售后投影，并通过售后服务的最近订单行查询检查尚未投影的仅退款。权威查询到提交之间仍有跨服务并发窗口。投影与发货在同一订单行上排序。
- 已有 `cg_order` 订阅发货消息，使用物流服务现有的 `CreateShipment` 幂等接口投递，站内通知继续消费同一事件。网关普通详情在店铺归属校验后查询真实轨迹，并核对运单指向同一订单。仓库无承运商订阅接线，因此目前只能读取已向物流服务上报的轨迹。
- [网关写入](../../../gateways/merchant-gateway/shipments.go)、[订单发货事务](../../../services/order/internal/service/shop_shipment.go)、[消费接线](../../../services/order/cmd/main.go)、[运单迁移](../../../services/order/migrations/0012_merchant_shipment.up.sql)。
- 发布前执行订单库 0011 和 0012，再更新 order 与 merchant gateway。订单进程读取已有 `VC_AFTERSALE_SERVICE_ADDR` 与 `VC_LOGISTICS_SERVICE_ADDR`，商家网关读取 `VC_LOGISTICS_SERVICE_ADDR`。订单消费组的各实例应使用相同主题订阅。回滚代码时保留 0012 的运单和已发货记录，避免丢失原单核对依据。
- 短测覆盖网关单笔、原单查找、批量逐条反馈和物流 RPC 重试参数，两入口离线编译通过，买家与运营网关、营销进程编译通过；依赖 Docker 的 MySQL、Redis、RocketMQ 及真实物流链路未运行。生成补丁初版的编译失败与测试响应夹具缺字段的失败均已复测通过。[通过日志](../../../eval/verification/2026-11-18-merchant-orders-ship/short.log)、[编译失败](../../../eval/verification/2026-11-18-merchant-orders-ship/failed-generation.log)、[回归夹具失败](../../../eval/verification/2026-11-18-merchant-orders-ship/failed-test-fixture.log)、[源码指纹](../../../eval/verification/2026-11-18-merchant-orders-ship/source.txt)。
- 运单唯一约束覆盖当前单物理订单库。未来拆库或存在物流库预录入的外部运单时，冲突仍可能在物流消费时发现并进入死信，现有流程无跨库运单占用协议。完整收件资料审计、商家备注、自动确认收货及外部承运商订阅不在本次范围。
