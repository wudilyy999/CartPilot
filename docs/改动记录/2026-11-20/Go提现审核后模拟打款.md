# Go 提现审核后模拟打款

2026-11-20（Asia/Shanghai）。基线 `be05c50`，前次为[提现审核](../2026-11-18/Go运营提现审核.md)。本地开发分支 `codex/close-payout`。模拟通道提交 `814b1f9`，结算和对账提交 `2cbe03a`，财务页面及网关提交 `0ecb95f`。[源码和测试指纹](../../../eval/verification/2026-11-20/withdrawal-payout/source.sha256)

## 需求与实现

验收要求是每张已审核提现单最多发款一次。结果未知时保持冻结；确认成功后转打款清算，确认失败后退回原店铺可提现余额。两端能查询同一张单的处理进度。

- 结算任务每 10 秒在 etcd 领导期内按 ID 翻页处理 `approved`、`paying`。首次受理时锁定提现单并核对店铺，启用结算周期权威源时同时核对商家主库。事务提交 `paying` 后在锁外查通道，有流水则恢复，无流水才提交原指令。单笔失败保留待处理状态，继续处理后续单。[结算任务及回调](../../../services/settlement/internal/service/payout.go)
- paymock 使用独立密钥接收内部打款指令，在 `paymock_db.payout` 按提现 ID 唯一保存店铺、金额、审核请求号、结果及完成时间。原指令重投复用流水，同号异载荷返回冲突。通道用 Ed25519 签回执，结算验签后以独立随机数查回签名原单，再与本地审核原单核对。[通道账本](../../../services/payment/mockpayout/server.go) · [查单协议](../../../services/payment/mockpayout/protocol.go)
- 回执与恢复共用终态事务。成功时写 `payout`，失败时写 `payout_return`，与提现状态、通道流水号及完成时间一起提交。相同终态回执可重复确认。运营按状态筛选并按原审核号复查；商家可刷新同一店铺的余额与提现进度。[运营端](../../../web/apps/admin/src/routes/_app/finance/withdrawals.tsx) · [商家端](../../../web/apps/merchant/src/routes/_app/finance.tsx)

## 启用、对账与回退

1. 在计划启用的模拟环境运行既有 `platform-secrets` 生成独立的 `paymock_payout_key`，并用新版本 `platform-migrate` 应用 [paymock 0002](../../../cmd/paymock/migrations/0002_payout.up.sql) 和 [settlement 0009](../../../services/settlement/migrations/0009_payout.up.sql)。Compose 已配置服务内网地址、密钥文件与公钥。启用后，已有 `approved` 单也会进入处理；升级前应核对待打款单。[配置](../../../deploy/compose/docker-compose.platform.yml)
2. 默认模拟成功。指定 `VC_PAYMOCK_PAYOUT_DECLINE_SHOP` 可在验收环境模拟该店铺明确失败；已落库的流水沿用原结果。以拥有两库读取权限的对账账号执行[只读 SQL](../../../scripts/ops/reconcile_payouts.sql)，检查孤立通道流水、终态、原冻结分录、出款或退回分录和账户余额。未收到回执时可能查到在途差异；历史已打款单若缺通道证据，应人工核对。
3. 暂停时将结算服务的 `VC_PAYMOCK_PAYOUT_URL` 显式置空并使该配置生效。恢复原 URL 后，任务继续查原单。回退程序前先核对在途单；保留通道账本、提现回执字段和资金分录。旧前端无法识别新增状态，存在这些状态时需保留相应的页面版本。

## 实际验收

- 使用一组临时 MySQL 8.4 的两个隔离数据库，实际 HTTP 打通提交、查单、签名回调和恢复。两店原余额各 5000 分，各提现 700 分。成功单期末可提现 4300 分、冻结 0 分、平台打款清算增加 700 分；失败单可提现恢复 5000 分、冻结 0 分。跨库对账返回 0 条差异。人为改变通道金额、分录业务类型及清算余额后检出三类差异。[首轮专项](../../../eval/verification/2026-11-20/withdrawal-payout/mysql.log) · [最终专项 5 项通过](../../../eval/verification/2026-11-20/withdrawal-payout/mysql-targeted.log)
- 最终专项覆盖首次发款前冻结店铺、回执丢失后重查、无签名及签名与原单冲突、通道与本地金额冲突、事务末端写失败回滚、重复指令、并发重放回执与原审核重放。业务范围回归覆盖提现审批和暂停结算周期时的主库状态核对。[回归用例](../../../services/settlement/internal/service/payout_test.go)
- [运营端 5 项](../../../eval/verification/2026-11-20/withdrawal-payout/admin-withdrawals.log)、[商家端 1 项](../../../eval/verification/2026-11-20/withdrawal-payout/merchant-verified.log)、[网关筛选](../../../eval/verification/2026-11-20/withdrawal-payout/admin-gateway.log)、[前端三包类型检查](../../../eval/verification/2026-11-20/withdrawal-payout/contracts-verified.log)、[Go 短测](../../../eval/verification/2026-11-20/withdrawal-payout/go-short.log)通过。Compose 的 `infra` 与 `core` 两个 profile 联合解析通过。[服务解析](../../../eval/verification/2026-11-20/withdrawal-payout/compose-services.log)
- 商家 DOM 测试初次没有渲染财务路由；挂载页面路由并预加载后发现测试环境缺少尺寸观察器，补齐浏览器测试替身后通过。[初次失败](../../../eval/verification/2026-11-20/withdrawal-payout/merchant-finance.log) · [路由复测](../../../eval/verification/2026-11-20/withdrawal-payout/merchant-route.log)
- 桌面更新中断了[两包完整实库回归](../../../eval/verification/2026-11-20/withdrawal-payout/mysql-final.log)和[两端整套页面回归](../../../eval/verification/2026-11-20/withdrawal-payout/web-tests.log)。更新后完成上述针对性复测。原始日志和指纹按仓库约定保存在当前工作区。测试复用本机镜像，业务 Compose 保持运行，本任务的临时容器、网络及卷已复核。[资源回收及业务状态](../../../eval/verification/2026-11-20/withdrawal-payout/docker-after.log)

## 验收边界

本轮验收到模拟通道与真实 MySQL 的账务闭环。完整部署的三端联调、真实银行打款、生产性能和业务效果未验收。日索引、总索引及独立审阅由主代理维护。

## 独立审阅复修

基于 `11f107c`。恢复 `paying` 单时先查可信流水。查到流水仍可在冻结后确认；查无流水则重新锁定提现单、复核营业状态及已启用的商家主库检查，再提交。对账检查原始冻结分录金额、双方账户、第 0 条及多余序号，并报告无提现单的冻结分录。两端对 `paid` 统一展示“已打款”，兼容缺少模拟通道凭据的历史记录。

MySQL 8.4 已复现首次查询失败、冻结后通道恢复且无原单的场景，断言发款提交数为零；解冻后可继续处理，已有通道流水的单据在店铺冻结时仍正常入账。额外分录、孤立分录及错误金额和账户均检出。运营 5 项、商家 1 项定向页面测试通过。[实库复测](../../../eval/verification/2026-11-20/payout-review/mysql.log) · [页面复测](../../../eval/verification/2026-11-20/payout-review/web.log)

## 提现结果未知后重新登录

基线 `eb3652e`。首次提交可能已生效，自动重试收到登录失效时，商家提现页保留员工、店铺、金额和原请求键。重新登录后先按原键查单；查到时展示原单，原单暂未查到时允许显式按原金额、原键重试。首次请求的明确拒绝和结算侧的余额不足、冻结或停业裁决仍可解除待核对状态。已有标签页内的待核对记录沿用原格式。

- 商家页面用例模拟首次响应丢失、第二次同键请求收到 401、重新建立页面和登录会话。分别核对已落单场景只有两次 POST，未查到场景第三次 POST 沿用原键，两条路径均核对原店铺和金额。
- 旧实现在 401 后清空原键，两例均失败。[旧版断言](../../../eval/verification/2026-11-20/payout-recovery-fence/ui-red.log)。首次测试点击了尚未可用的按钮，另一次复测误将弹窗的两个同名元素视为错误；修正同步点和断言后，整份财务页面用例通过。[最终页面日志](../../../eval/verification/2026-11-20/payout-recovery-fence/ui-verified.log) · [类型检查](../../../eval/verification/2026-11-20/payout-recovery-fence/merchant-types.log)
- 验收使用真实页面组件与模拟 HTTP。重新登录通过重新挂载页面并更换会话令牌模拟，覆盖同一浏览器标签页；未执行真实登录服务或银行转账。此次前端修复随商家网页发布，无配置或数据迁移。

## 店铺冻结与通道首次受理的并发回归（待修复）

在 `db6a309` 上新增 `TestDelayedFirstPayoutAfterFreeze`。HTTP 中间层已收齐首次打款指令并暂停投递，结算调用失联后，另一数据库连接在商家主表提交冻结，随后才将原指令交给正式模拟通道处理。实测出现 `paid / 700 分`，违反“冻结先提交时不能首次受理”。既有成功、明确失败、重复回执及结果未知恢复用例在同一次运行中通过，跨库对账差异为 0。此提交仅保留失败回归，不构成资金竞态修复。

- 第一次执行因桌面 MySQL 启动超过 testcontainers 的三分钟就绪预算，未进入业务断言。[启动记录](../../../eval/verification/2026-11-20/payout-recovery-fence/mysql-baseline.log)
- 随后复用该组专属 MySQL 8.4.13，临时 Go overlay 仅将 testkit 的容器启动替换成连接已就绪的同一实例；各库仍使用原夹具新建和清理。两例串行，真实 MySQL、HTTP、签名、回调和原领域代码参与。[并发原始结果](../../../eval/verification/2026-11-20/payout-recovery-fence/mysql-race.log)
- 首次流水由 `services/payment/mockpayout/server.go` 写入。结算端持锁期间发送 HTTP 仍无法撤销已被中间层接收的指令。建议由通道首次插入的事务读取并锁定商家权威状态，已受理的原单继续按原流水核对。实施涉及模拟提现通道及其读取状态的授权，当前仅有结算与提现页面的改动范围。
