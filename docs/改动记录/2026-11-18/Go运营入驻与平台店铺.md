# Go 运营入驻与平台店铺

- 起点：`f766122`；本功能记录随入驻与店铺实现提交。日期索引由主线程统一维护。
- 计划：保持 `merchant:application:view`、`merchant:application:decide`、`merchant:view` 与冻结权限；运营数据库不查询领域表。
- 实现：`services/merchant/internal/service/ops.go` 负责入驻与店铺的查询、总数和分页。入驻列表支持状态、主体、店铺名与申请编号；详情直接按申请编号读取，草稿不进入运营视图。店铺列表支持名称、编号和状态，不需要账号 ID。
- 审核：`gateways/admin-gateway/domain.go` 保持大整数 ID 的字符串格式。前端通过和驳回均携带当前查看的 `version`，通过字段为 `commission_plan_id` 和 `category_ids`。重提后旧决定在事务行锁内返回 `VERSION_MISMATCH`。
- 回归：`GOCACHE=/tmp/voyacart-gocache GOPROXY=off go test -count=1 -v -short -p 1 ./api/gen/merchant/... ./services/merchant/... ./gateways/admin-gateway ./gateways/merchant-gateway` 通过。[原始日志](../../../eval/verification/go-ops-queues-20261118/merchant-short.log)保留在本地。网关契约测试已执行；依赖 MySQL 的分页、重提、并发与 Kitex 集成测试编译通过，按 `-short` 跳过。
- 真实外部链路与效果验收：未运行，线上结果未知。当前审批由运营填写已确认的佣金方案编号，类目显示编号；未接佣金方案目录、风险结果及店铺经营指标。
- 启用与回滚：无迁移或配置改动；先更新 merchant 服务再更新运营网关和前端，可按相反顺序回滚。
