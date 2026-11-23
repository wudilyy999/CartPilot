# Go 运营营销三项回归

2026-11-18（Asia/Shanghai）。开发起点 `02ffb62`。验收目标是：用原审计请求号核对创建结果；秒杀详情能展示领域活动、报名降级、逐项预热结果；平台券按正确单位保存折扣，确认后才发行。

| 实现版本 | 变更 | 关键源码 |
|---|---|---|
| `6b181f7` | 同操作者、同键重放先核对指纹，再复用原审计请求号。载荷不符继续返回 409，不复用原请求号；未知写入不再调用领域服务。平台活动页按原请求号与创建类型查询，需 `marketing:view`，HTTP 与 RPC 都验证小写标准 UUIDv4。营销服务按 `operation_id` 精确读已存记录，平台券查询排除店铺券。没有记录时提示仍需核实，不将其判为失败或自动再提交。 | [重放](../../../gateways/admin-gateway/http.go)、[营销网关](../../../gateways/admin-gateway/marketing.go)、[Thrift](../../../api/idl/marketing.thrift)、[券模板](../../../services/marketing/internal/service/service.go)、[秒杀场次](../../../services/marketing/internal/service/flash.go) |
| `c9272de` | 页面使用真实活动编号、SKU、状态与剩余名额，报名列表不可用时明示降级。批量预热列出成功和业务失败，有失败项时不给整体成功提示。库存核对经独立 POST 并先登记活动审计目标；打开详情只查询，不会触发核对冻结。 | [平台活动页面](../../../web/apps/admin/src/routes/_app/marketing/campaigns.tsx)、[营销网关](../../../gateways/admin-gateway/marketing.go) |
| `40c5c4f` | 折扣表单将 85% 转为千分比 850；用后端保存的门槛、折扣与封顶展示规则。平台券先保存为草稿；有编辑权限且未过期的草稿可经独立确认发行，发行后刷新状态。发行前记录审计目标。 | [平台活动页面](../../../web/apps/admin/src/routes/_app/marketing/campaigns.tsx)、[营销网关](../../../gateways/admin-gateway/marketing.go) |

接口与权限见[运营端接口](../../platform/06-运营端接口.md#5-营销)。新查询只核对**创建**平台券或场次，不把发行、预热或库存核对归因到创建请求。请求号与 `Idempotency-Key` 不同。秒杀预热遇传输或系统错误仍标为结果未知，不能判断每项是否已执行。

本地回归：

- `go test -count=1 -short ./...` 通过，[全仓输出](../../../eval/verification/go-ops-marketing-20261118/final-go-short.log)。[定向详细输出](../../../eval/verification/go-ops-marketing-20261118/final-integration-skip.log) 确认查询边界用例通过；涉及 MySQL 审计重放、落库核对与 Kitex 的用例在 `-short` 下跳过。
- 使用平台主工作区已有的 Web `node_modules`，在当前工作区解析本地包源码；未重新安装。运营端 `tsc -p` [通过](../../../eval/verification/go-ops-marketing-20261118/verified-web-types.log)，运营端 Vitest [4 个文件、20 项通过](../../../eval/verification/go-ops-marketing-20261118/verified-web-test.log)。新增用例覆盖只读核对、404 不等于失败、活动和报名降级、预热混合结果、独立核对 POST、比例换算和发行确认。早期测试因[异步路由未预加载](../../../eval/verification/go-ops-marketing-20261118/coupons-web-test.log)及[查询按钮的可访问名称含空格](../../../eval/verification/go-ops-marketing-20261118/final-web-test-recheck.log)失败；保留原始记录，最终已复测。
- [源码与测试指纹](../../../eval/verification/go-ops-marketing-20261118/source.txt)。证据为工作区本地文件。本轮未运行开发 Docker，未验证 MySQL/Redis 的真实联调、运行效果或生产指标。

启用与回滚：继续使用已有 marketing `0008_campaign_metadata` 迁移及索引，不新增配置或迁移；联调或部署时先启动支持新 RPC 的 marketing 服务，再更新运营网关和页面。回滚时可先回滚页面及网关，再回滚服务，不回滚数据库迁移或改写历史券折扣、活动与审计数据。旧模拟网关不在本轮范围，其券接口仍使用旧单位，不能代替真实网关联调。未改动入驻、支付或完整报名列表；没有推送或部署。

## 6.2 Astra High 复审修复

复审从 `ea0b60c` 开始。五项验收分别是折扣显示精度、未知写入锁定、重复 JSON 字段拒绝、活动翻页与核对后发行，以及能查看和处理第 101 条之后的秒杀活动。

| 版本 | 变更 | 关键源码 |
|---|---|---|
| `d366842` | 买家网关保留实付百分比的小数位，营销默认券名和试算券名保留两位折数，TS 券面不显示浮点尾数。千分比 999 显示为 9.99 折，数据库和金额计算保持原口径。 | [买家网关](../../../gateways/buyer-gateway/marketing.go)、[券名](../../../services/marketing/internal/service/quote.go)、[券面](../../../web/apps/buyer/src/lib/labels.ts) |
| `041e142` | 确认框在未知结果后锁定表单。按原提交核对时复用提交内容、目标和幂等键。仅显示经网关确认的原审计请求号，后续鉴权失败返回的编号不会覆盖它。锁定保存在挂载的确认框内，关闭再打开仍可核对，刷新或卸载页面后不保留。本次未使用 `sessionStorage`。 | [确认框](../../../web/apps/admin/src/components/ActionModal.tsx)、[提交状态](../../../web/apps/admin/src/lib/action.ts) |
| `d647feb` | 解码新操作前逐个对象检查重复字段，包括大小写别名、转义和数组内对象。历史幂等重放先返回保存的结果，沿用原指纹函数。 | [运营 HTTP](../../../gateways/admin-gateway/http.go)、[历史重放测试](../../../gateways/admin-gateway/http_test.go) |
| `6da28de` | 平台活动首页根据平台券和秒杀场次各自的总数翻页。请求号核对查到未过期草稿时，可在结果内确认发行，发行权限及网关校验继续生效。 | [运营营销网关](../../../gateways/admin-gateway/marketing.go)、[平台活动页面](../../../web/apps/admin/src/routes/_app/marketing/campaigns.tsx) |
| `0b3d8a1` | 运营秒杀详情、状态和手动预热按活动 ID 翻页，每页最多 100 条。手动预热以提交时该页的活动为准，整页目标先记审计。定时任务每轮最多处理 100 条，下轮继续其余活动，覆盖预热、预约转运及结束处理。 | [分页](../../../services/marketing/internal/service/flash.go)、[定时任务](../../../services/marketing/internal/service/flash_jobs.go)、[102 条活动回归](../../../services/marketing/internal/service/flash_test.go) |

验证记录以 `0b3d8a1` 为准。

- 全仓 `go test -p 1 -count=1 -short ./...` 通过。复用平台 Web 现有依赖，运营端与买家端类型检查通过，运营端 Vitest 22 项、买家端定向 1 项通过。[Go 短测](../../../eval/verification/go-ops-marketing-review-20261118/final-go-short.log) · [运营端](../../../eval/verification/go-ops-marketing-review-20261118/final-admin-web.log) · [买家端](../../../eval/verification/go-ops-marketing-review-20261118/final-buyer-web.log)
- Docker 恢复后用 `-p 1` 跑定向用例，MySQL、Redis 和 Kitex 场景通过，覆盖历史请求重放、按请求号查原记录、活动后续页和预热、102 条活动的后台轮询。另复测秒杀后台任务的故障隔离、积压转运和超时预约，均通过。[集成结果](../../../eval/verification/go-ops-marketing-review-20261118/final-docker-targeted.log) · [后台任务复测](../../../eval/verification/go-ops-marketing-review-20261118/flash-jobs-regression.log) · [源码与测试指纹](../../../eval/verification/go-ops-marketing-review-20261118/source.txt)
- 首轮 Docker 用例修正了 JSON 比较及普通账号的准备步骤。MySQL 会调整存储的 JSON 空白，普通账号必须先创建待登记记录。分页组件用例也调整了页码点击目标及嵌套确认框的定位。保留失败并用新日志记录复测。[Docker 首轮](../../../eval/verification/go-ops-marketing-review-20261118/replay-integration.log) · [Docker 复测](../../../eval/verification/go-ops-marketing-review-20261118/replay-integration-recheck.log) · [分页控件用例](../../../eval/verification/go-ops-marketing-review-20261118/pagination-web.log) · [嵌套确认框用例](../../../eval/verification/go-ops-marketing-review-20261118/pagination-web-recheck.log) · [页面复测](../../../eval/verification/go-ops-marketing-review-20261118/pagination-web-confirm.log)

部署顺序仍为 marketing 服务、网关、Web，运营翻页依赖新增 RPC。回滚先回滚 Web 和网关，再回滚 marketing。本轮没有新增配置或迁移。全栈 Compose 由主线程验证，生产负载下的轮询间隔和效果未测。
