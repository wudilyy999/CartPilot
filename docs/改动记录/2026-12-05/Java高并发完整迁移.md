# Java 高并发完整迁移

## 需求与版本

用户要求把上游已落地的系统高并发测试完整迁移到 Java，包含实际业务链路、对账、吞吐和延迟证据。上游固定在 `8fea70cfde094c29b122e52ae2bcb98c5b98cd71`，不建立后续更新跟踪。

本日先整合 GitHub 实际 `main` 提交 `739deb91bfe0c8a79e0bec80e37898b11f3b8b29` 与本地同内容提交的历史，保留本地 `archive-before-capacity`，使用正常合并。没有覆盖远端提交或移动旧版本标签。

## 迁移矩阵

| 上游已经实现的场景 | Java 入口 | 核心验收 |
| --- | --- | --- |
| `go_burst/soak.go` 持续结算／下单 | `checkout-soak` | 固定 500／1000 买家、60 秒负载、3 秒首次预算、原键查单与恢复、逐交易流水与取消对账 |
| `go_burst/main.go` 同键突发与丢回执 | `checkout-retry` | 每买家两个同时提交、交易号稳定、重放不重复预占、丢弃一份回执后仍可读回 |
| 同一热点 SKU 对照分散 SKU | `stock-hot` / `stock-spread` | 热点库存为买家数的 60%，精确赢家、零负库存、逐 SKU 回补 |
| 秒杀突发、预约与库存对账 | `flash` | 审核预留、正式预热／令牌／抢购、预约与交易一致、售罄、取消及结束回补；对账发生修正即失败 |
| `agent_notice/burst.go` 千笔关单 | `cancel` | 不同买家／订单真实并发取消、原键重放、支付关闭、券恢复、无到期残留、投影追平及无误提醒 |
| `agent_notice/wave.sh` 千条物流异常／重投 | `notice` | 真实下单、模拟支付、商家发货、买家明确跟进、签名事件、异步通知、会话与买家列表读回、重复事件一次副作用 |

源码：[Capacity.java](../../../src/test/java/cartpilot/Capacity.java)、[CapacityReport.java](../../../src/test/java/cartpilot/CapacityReport.java)、[StockLedger.java](../../../src/main/java/cartpilot/StockLedger.java)。压测驱动及审计保持在测试源码树，不打包进生产业务 JAR。

## 运行与统计

- 独立打包应用进程，Java 21 虚拟线程客户端，经真实 HTTP/1.1 和登录身份进入业务。默认保留 10 连接 Hikari、事务 `write_guard`、风控、订单投影和物流轮询。
- H2 使用回环 TCP 文件库并立即落盘；MySQL 使用本机专用实例、随机专用验收库。拒绝已有 `records` 表，避免接触业务库。
- 夹具额外添加 3,602 个合成商品及 SKU，保留原目录；100,000 初始可用库存，500／1000 合成买家经过正式密码登录和领券。库存紧张场景使用独立热点库存基线。
- 每个阶段保存首次响应、恢复、重放、准备、审计和清理的独立分类。`requests.csv` 保存每次开始／结束纳秒、HTTP／业务码、买家序号、尝试次数和业务引用。
- 每个 phase 的 RPS 分母使用自身首个请求到最后一个回执的窗口；主测另保存 `measurement_start_ns` / `measurement_end_ns`，CPU 在主测结束冻结。公开主测吞吐使用该窗口，不混入准备、恢复和对账。
- 超时与传输未知结果可按原键恢复；首次明确 5xx、错误解析或意外业务拒绝使验收失败。正常售罄与精确库存不足独立计数。
- 取消冻结首次波次后再进行重放与对账。跨规模用库存、券与消息的本场基线，保留上一场已付款订单与消息。
- 订单／库存／券状态从主库逐笔核对；取消后等待默认后台投影，再核对投影的状态与归属。等待上限按实际堆积确定，最多 30 分钟，不调高生产消费者批次获得通过。
- `resources.csv` 每秒保存应用累计 CPU、驱动堆、整机可用内存及在途请求，`gc.log` 保存独立应用的 GC 记录。
- 失败保留 `failed` 终态及 `failure-phases.json`；自动按本轮原键清理已提交未付款交易，另写 `recovery.json`，恢复不会改写初始失败结论。
- 独立复核检查计划阶段完整性、请求总数、分类、实际在途峰值、百分位、分母和逐单／逐条审计文件。负向测试覆盖伪造指标、缺失请求／阶段／文件及失败终态。

### 复现

```powershell
# H2：先完整 Maven 回归，再运行七场景、两个并发规模。
./scripts/verify/capacity.ps1 -Concurrency @(500,1000) -DurationSeconds 60

# 真实 MySQL 8.4.6：隔离实例、专用数据库，结束后关闭实例。
./scripts/verify/mysql.ps1 -MySqlHome '本机 MySQL 目录' -Capacity `
  -Concurrency @(500,1000) -DurationSeconds 60

# 已有原件单独复算，不再次发送业务请求。
./scripts/verify/capacity-report.ps1 -RunDirectory '本次容量验收目录'

# 小规模排查，可显式选择场景。
./scripts/verify/capacity.ps1 -Concurrency @(8,16) -DurationSeconds 3 -Scenarios all
```

`-SkipBuild` 只用于已经回归的同一份 `target`，正式源码验收先构建；每次复制业务 JAR 和驱动到新目录。MySQL 的基础回归与迁移夹具使用两个专用库，避免最小状态机夹具污染完整系统测试。输出默认位于被忽略的 `eval/verification/`。

手动 CI：[capacity.yml](../../../.github/workflows/capacity.yml)，可选择 H2 / MySQL、买家数与持续秒数，保存 JSON / CSV / 日志，无定时跟踪任务。

## 分阶段验证

| 阶段 | 状态与证据 |
| --- | --- |
| 业务实现与定向回归 | 14 个库存／物流用例通过：[原始日志](../../../eval/verification/capacity-targeted-tests.log) |
| H2 原有完整回归 | 扩展 AgentScope 提案后 64 个用例通过：[日志](../../../eval/verification/capacity-full-regression-3.log)；补报告负向用例后 65 项通过：[复测](../../../eval/verification/capacity-final-regression-2.log)；内存修复及分批查询断言后 67 项通过：[最终回归](../../../eval/verification/capacity-memory-regression-3.log) |
| H2 8／16 买家七场景 | 14 阶段、9,390 请求，驱动和独立复算通过：[原件](../../../eval/verification/capacity-20261205-140417-f2d79e/) |
| MySQL 8／16 买家七场景 | 14 阶段、5,286 请求，驱动和独立复算通过：[启动日志](../../../eval/verification/capacity-pilot-mysql.log) |
| 真实浏览器 | 买家明确开启／暂停／恢复，三端订单与结算主路径、58 个页面入口通过：[日志](../../../eval/verification/capacity-browser.log) |
| 前端 | 全工作区类型检查、三端生产构建、买家 49 个用例通过：[类型](../../../eval/verification/capacity-web-typecheck-2.log)、[测试](../../../eval/verification/capacity-buyer-tests.log)、[构建](../../../eval/verification/capacity-web-build.log) |
| 内存修复与完整 MySQL 回归 | 67 项 H2 回归、7 阶段分批审计试跑通过；MySQL 39 项完整业务及 14 项物流／库存用例通过：[H2](../../../eval/verification/capacity-memory-regression-3.log)、[试跑](../../../eval/verification/capacity-memory-pilot-3.log)、[MySQL](../../../eval/verification/capacity-mysql-final-regression.log) |
| 原键意图恢复复测 | 69 项 Java 回归和 7 场景通过；MySQL 39 项业务及 15 项物流／库存用例通过：[Java](../../../eval/verification/capacity-client-recovery-regression.log)、[七场景](../../../eval/verification/capacity-client-recovery-pilot.log)、[MySQL](../../../eval/verification/capacity-mysql-final-regression-2.log) |
| 500／1000 完整容量验收 | 源码 `784c7e4`，H2 14 阶段／265,768 请求，MySQL 14 阶段／177,028 请求，均正常退出且独立复核通过；首次超时与传输异常全部保留。[H2 原件](../../../eval/verification/capacity-20261205-150052-61010a/)、[MySQL 原件](../../../eval/verification/mysql-run-45e3676e7b0b49609fe87822253b2211/capacity/)、[公开完整矩阵](../../面试演示/Java高并发实测.md) |

### 失败与复测

1. 初次新增跨角色 HTTP 用例预期 403，实际按角色隔离的会话认证返回 401；保留拒绝断言并修正预期，[失败](../../../eval/verification/capacity-full-regression.log)、[63 项复测](../../../eval/verification/capacity-full-regression-2.log)。
2. 初次 MySQL 将最小物流夹具与完整系统放在同一数据库，导致订单投影与运营账号用例受不完整合成订单影响；拆分迁移夹具专用库后 52 项全部通过，[失败](../../../eval/verification/capacity-mysql-regression.log)、[复测](../../../eval/verification/capacity-mysql-regression-2.log)。
3. 加强逐条轨迹对账时编译发现循环索引被 lambda 捕获，改为固定本条事件键；保留 [编译日志](../../../eval/verification/capacity-final-regression.log)。
4. 本机 pnpm 包装器无法启动已安装的 12.11.2，改用该版本原生入口；类型、49 项买家测试、构建和浏览器均已通过，未改依赖版本。

5. 500／1000 完整 H2 首轮在 `cancel-500` 审计期间，驱动 JVM 发生内存耗尽，业务 JVM 正常。此前五个场景通过，60 秒持续负载核对 16,860 个交易，首次明确业务错误为零；没有计为完整通过。[原始运行目录](../../../eval/verification/capacity-20261205-142624-339458/)、[启动与异常日志](../../../eval/verification/capacity-full-h2.log)。原件保留当时的 running 状态，未伪造完整终态。修复统计保留完整 HTTP 回执及全表回执审计的内存负担：统计只保留时延／码，按本轮业务号 256 条分批审计，已完成阶段释放统计与恢复日志，业务配置与应用堆保持不变；后续启动器另写 JVM 退出状态，资源故障也明确失败。

6. 分批审计版本的 H2 完整复测在持续负载结束后有一个原键恢复返回 409，明确保留失败。买家 418 的第 0 笔结果未知时，驱动继续发起了后续订单，产生旧报价券竞争；恢复清理完成 16,924 笔本轮未付款交易，失败结论保持不变。[目录](../../../eval/verification/capacity-20261205-145120-aed8cf/)、[日志](../../../eval/verification/capacity-full-h2-2.log)。新增确定性券竞争复现，买家结果未知时先以原键查单／重放，在当前负载预算内确认该意图后再准备下一笔；首次响应与 load-recovery 仍单独统计，保留 3 秒预算和券检查。新增逐错误 JSONL，后续恢复失败同时记录具体业务原因。

## 完成结果与容量结论

2026-12-05 16:00（Asia/Shanghai）两种数据库、两个并发规模、七场景全部到达业务通过终态，驱动退出码均为 0；独立复算分别核对 265,768 与 177,028 条请求，共 28 阶段／442,796 条请求。代码及运行环境冻结在 `784c7e42425b3e820d11e3e132f23e87c8caf2c4`，工作区干净。[H2 日志](../../../eval/verification/capacity-full-h2-3.log)、[MySQL 日志](../../../eval/verification/capacity-full-mysql.log)。

首次响应与恢复后的一致性分开报告。MySQL 1000 买家持续负载首次结算 366／52,242，首次订单 0／366，恢复核对 366 个交易，当前写锁与排队配置的容量限制明确保留。最终 500／1000 关单及物流异常分别核对了库存、券、支付、默认后台投影、消息编号、会话、读列表与重投一次副作用；没有取消业务检查或调大首次预算。[完整实测报告](../../面试演示/Java高并发实测.md)、[脱敏指标](../../../eval/capacity/2026-12-05/results.json)。

本轮新脚本及对账器无 Go 工具链依赖，代码均在 Java 测试源码树；生产 JAR 不包含容量驱动。69 项 Java 回归、54 项真实 MySQL 回归、买家 49 项前端用例、三端生产构建与 58 页面浏览器验收的原件见阶段表。真实外部模型及支付／承运商生产联调没有纳入此容量结果。

## 链路口径与启用／回滚

本次负载采用真实 HTTP；上游部分直接调用领域 RPC，历史 Go 吞吐不作为 Java 成绩。支付与承运商事件使用隔离合成夹具；真实外部承运商、支付提供方和付费模型不在本次容量测量中。新流水限定新建业务，已有历史交易不自动伪造预占流水；原始日志与数据库不提交公开仓库。

应用变更新增 `logistics_outbox` 与库存事务流水，回调默认关闭，启用配置见 [物流跟进与通知](物流跟进与通知.md)。回滚应用时保留新增表与历史证据；撤去承运商密钥可立即关闭新回调入口，已授权任务可从“我的提醒”暂停。
