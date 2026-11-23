# Go 运营商品与审核队列

- 关联版本：`f766122` 为起点；入驻与店铺为 `a46d3bb`；本记录随商品实现提交。日期索引由主线程维护。
- 计划：运营商品与审核队列默认跨店，继续使用既有 `product:view`、`product:audit`、`product:takedown`；列表、详情和决定均委托领域服务。
- 实现：`services/product/internal/service/ops.go` 负责按店铺、状态、商品标题、品牌和编号查询，并在 product 库执行计数与分页。审核队列支持 `kind=all/new/revision`；修改稿显示待审标题、品牌、主图和类目，价格使用当前有效规格。详情从同一数据库快照返回现行资料、修改稿和版本，不要求店铺 ID。网关不跨库访问业务表。
- 审核：`services/product/internal/service/merchant.go` 在商品行锁内比较初审与驳回重提后的版本；缺失或不一致逐条返回 `VERSION_MISMATCH`。修改稿锁定并核对 `revision_submitted_at_ms`，保持旧客户端和 `REVISION_CHANGED` 语义；新界面同时发送商品版本。迁移 `0008` 记录上一稿的提交时间，避免待审行删除后下一轮复用旧凭据。
- 人工操作：打开商品资料后可通过、驳回或加入批量，操作保留当时查看的版本。修改稿可对照现行资料；批量返回逐条结果。没有真实 AI 结果，队列明确降级并继续提供人工流程；显式风险筛选返回降级错误。
- 回归：`GOCACHE=/tmp/voyacart-gocache GOPROXY=off go test -count=1 -v -short -p 1 ./api/gen/merchant/... ./api/gen/product/... ./services/merchant/... ./services/product/... ./gateways/admin-gateway ./gateways/merchant-gateway` 通过。[Go 原始日志](../../../eval/verification/go-ops-queues-20261118/product-short.log)、[源码指纹](../../../eval/verification/go-ops-queues-20261118/product-source.txt)保留在本地。网关字段映射及审核凭据验证已执行；需 MySQL/Redis 的分页、迁移、重提和 Kitex 集成用例编译通过，按 `-short` 跳过。
- 前端：五个相关文件通过[语法检查](../../../eval/verification/go-ops-queues-20261118/web-syntax.log)。完整类型检查因本地缺依赖且网络解析受限未运行成功，保留[原始失败](../../../eval/verification/go-ops-queues-20261118/web-typecheck.log)。
- 真实外部链路与效果验收：未运行，线上效果未知。实际 AI 预审、库存汇总、浏览器端到端验收，以及主线审核审计意图持久化接线均未包含。
- 启用：在隔离环境验证迁移和审核场景后，先执行 product 迁移 `0008`，更新所有 product 实例，再更新运营网关和前端。回滚先回退网关及前端，再回退服务；可保留新增列，需回滚迁移时，仅在旧服务已生效后操作，回退该列会丢失上一稿的提交时间记录。
