# Go 运营提现审核

- 日期：2026-11-18（Asia/Shanghai）。
- 起点：`cd42af3`；源码提交：`1dffd374041664a56437b25fa63cb3ab9cd36773`。[源码与测试指纹](../../../eval/verification/2026-11-18-go-withdrawal-review/source.sha256)。
- 需求与验收：运营按状态、店铺分页查看真实提现单；仅审核已受理的冻结单。通过后保持冻结并列入待打款；驳回时将原金额退回原店铺，同事务记录分录和审核结果。重复或未知结果的请求不得重复退回，保留原店铺、商家申请标识和运营审计请求号。

## 实现

- [结算服务](../../../services/settlement/internal/service/withdrawal_review.go)按单加锁并核对原店铺，不以商家当前是否营业重新判定已受理单。驳回写一条 `withdrawal_reject` 双边分录，账务、状态和审核标识一起提交。原审核号可重放相同决定；改载荷或已被其他人审核时拒绝变更。 [迁移](../../../services/settlement/migrations/0007_withdrawal_review.up.sql)仅追加审核字段和索引，旧单和商家申请记录不改写。
- [运营网关](../../../gateways/admin-gateway/withdrawals.go)分别控制查看/核对与审核权限，以原请求号记录审核人、单号、店铺和驳回原因；领域结果待核实时保留同键审计。只读核对以领域落库结果为准，查不到时不推断原写入失败。
- [运营提现页面](../../../web/apps/admin/src/routes/_app/finance/withdrawals.tsx)支持筛选待打款、按原审计请求号核对。仅展示后端有凭据的数据，不展示模拟收款账户、风控结论或申请后余额快照。

## 启用与回滚

1. 先部署含 `0007_withdrawal_review` 的迁移，再更新 settlement、运营网关和运营 Web。给查看角色分配 `finance:withdraw:view`，给审核角色另加 `finance:withdraw:approve`。
2. 结果待核实时，用原审计请求号查询；没有落库结果则稍后复查，保留网关审计。不要换幂等键提交。已通过单须等待真实通道接入；页面没有发起或确认打款的入口。
3. 回滚入口时先撤审核权限、停用新运营页面和路由，保留结算服务及迁移数据。已发生的退冻、审核和审计不会随发布回滚。仅在尚无审核记录且处置了迁移登记时，数据库管理员才可使用向下迁移。

## 回归与证据

- 串行 Go 竞态测试覆盖真实 MySQL 分页、驳回事务回滚、并发同请求只退一次、原申请核对、通过待打款、运营权限及 Kitex 响应丢失后的只读核对。最终针对范围回归[通过](../../../eval/verification/2026-11-18-go-withdrawal-review/go-race-final.log)，明确排除已在 `cd42af3` 复现的既有营销测试：`TestCampaignUnknownWriteLookupMySQL` 未先创建待录入员工，报 `NOT_FOUND`。[首轮完整输出](../../../eval/verification/2026-11-18-go-withdrawal-review/go-race.log) · [基线复现](../../../eval/verification/2026-11-18-go-withdrawal-review/go-race-baseline-marketing.log)。
- 运营前端[类型检查](../../../eval/verification/2026-11-18-go-withdrawal-review/web-typecheck-final.log)和 [22 项测试](../../../eval/verification/2026-11-18-go-withdrawal-review/web-vitest-final.log)通过，覆盖原店铺提交、待打款显示与只读核对。
- Compose：项目 `vc-finance-review-20261118` 使用独立端口、密钥和卷。[Go 镜像构建](../../../eval/verification/2026-11-18-go-withdrawal-review/compose-platform-build.log)、[运营站镜像构建](../../../eval/verification/2026-11-18-go-withdrawal-review/compose-admin-web-build.log)、[启动状态](../../../eval/verification/2026-11-18-go-withdrawal-review/compose-ps.log)均通过；新库迁移和[原样重跑](../../../eval/verification/2026-11-18-go-withdrawal-review/compose-migrate-rerun.log)通过。
- 真实本地链路：以两家合成店铺的本地投影为种子，经实际 Kitex 申请提现，再通过 Compose 官方运营站的 HTTP 入口审核。[分页、通过、驳回、同键重放、原请求号核对及运营审计](../../../eval/verification/2026-11-18-go-withdrawal-review/compose-withdrawal-smoke.log)通过：通过单保留冻结 3,000 分，驳回单退回 2,500 分。[原商家申请和账本复核](../../../eval/verification/2026-11-18-go-withdrawal-review/compose-ledger-and-original.log)通过：原申请仍可查，驳回退回分录 1 条，打款分录 0 条。Compose 未验证商家状态跨服务同步。
- 浏览器：首轮未完成页面验证，复查落在[登录页](../../../eval/verification/2026-11-18-go-withdrawal-review/compose-browser-diagnostic-retry.log)。改用仅有提现查看权限的独立联调账号后，[Chrome 复测](../../../eval/verification/2026-11-18-go-withdrawal-review/compose-browser-final.log)通过，实际运营页筛出了[已通过待打款的单据](../../../eval/verification/2026-11-18-go-withdrawal-review/browser-approved.png)。
- 外部通道与效果验收：未接入真实打款发起和回执，生产效果未知。
