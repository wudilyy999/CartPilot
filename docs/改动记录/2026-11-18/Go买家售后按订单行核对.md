# Go 买家售后按订单行核对

买家查询资格、申请售后和助手的售后资格卡共用订单服务按主键读取的 RPC。网关从登录会话获取买家，再在对应订单分片按订单行读取所属订单摘要和商品快照。原路径最多翻 1,000 笔订单，可能漏掉仍在 15 天内的订单；现在只需一次订单查询。跨买家、软删除及缺失行仍返回 404。

售后期限、状态、金额上限和重复申请规则沿用原业务逻辑，助手卡片继续使用同一字段、来源和工具权限。[网关查询](../../../gateways/buyer-gateway/aftersale.go) · [订单分片读](../../../services/order/internal/service/review_query.go) · [助手资格卡](../../../gateways/buyer-gateway/agent_tools_read.go)。

## 申请期写入护栏

基线 `17abc57`，源码随本记录同提交。[受测源码指纹](../../../eval/verification/2026-11-18-aftersale-deadline/tested-source.txt)。

- 买家网关使用已有的本人订单行核对结果计算 15 天截止，把 `apply_deadline_at_ms` 传给售后服务。售后服务在同一事务内完成 INSERT、取得写锁后读取 MySQL UTC 时间。排队或锁等待跨过截止时回滚售后单，不写协商记录和事件。缺截止时间在写入前拒绝。关联合同和实现见 [IDL](../../../api/idl/aftersale.thrift)、[买家网关](../../../gateways/buyer-gateway/aftersale.go) 和[售后写入](../../../services/aftersale/internal/service/service.go)。
- 无数据库迁移。部署时先更新买家网关或同时更新两个服务，售后服务升级后会拒绝旧网关缺截止时间的申请。回滚护栏会恢复旧的截止后落库窗口，回滚期间保持结算批次暂停。
- Go 短测通过，覆盖网关截止时间传递、售后缺截止时间拒绝、生成的 RPC 代码及结算编译。写入跨期限及回滚的 MySQL 用例已补，因本机资源及 Compose 验收，本轮暂停新增容器运行。真实同主库锁竞态和线上效果待验收。[短测原始日志](../../../eval/verification/2026-11-18-aftersale-deadline/01-go-short.log)。
- 未决包括仍可申请平台介入的拒绝单何时解除结算暂缓，如何让售后入口自行验证订单资格和调用方身份，以及分库部署下如何保持申请与释放的写入顺序。[结算内核记录](Go结算批次内核.md)。

先部署支持 `GetOrderByItem` 的订单服务，再部署买家网关。回退时先切回旧网关，其订单列表和详情 RPC 仍可用。无需数据库迁移。

真实临时 MySQL 的[直查用例](../../../eval/verification/2026-11-18-buyer-review-item-lookup/06-order-integration.log)覆盖 1,001 笔订单、错买家和软删除。新增网关断言核对实际传入登录买家和订单行，并要求查询期间没有读取分页列表。[首轮网关回归](../../../eval/verification/2026-11-18-go-platform-compose/buyer-order-line-gateway-race.txt)暴露仍检查旧分页调用的断言，已保留登录买家核对并改为校验主键调用。[复测](../../../eval/verification/2026-11-18-go-platform-compose/buyer-order-line-gateway-retest.txt) · [Harness 路径判定](../../../eval/verification/2026-11-18-go-platform-compose/buyer-order-line-harness-impact.txt)。工具协议及模型运行策略未改，生产查询延迟未测。

## 申请回执复审

6.2 Astra High 发现旧收货快照无法解密时，直查可受理售后，原回执仍读取并解密整张订单。现在在受理前取得店铺简报，售后服务在新建事务内取得协商记录，网关用已核对的订单行和受理结果生成回执。回归以无法读取完整订单的夹具核对 201、日志、店铺、金额，以及同键只写一次。[买家售后回执与领域事务复测](../../../eval/verification/2026-11-18-go-platform-compose/aftersale-receipt-race.txt)。当前同键回复依赖网关幂等记录，售后域独立持久化跨窗口原请求号仍待接入。
