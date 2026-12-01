# CartPilot Java 平台与 AgentScope 迁移

上游版本 `8fea70c`，本地分支 `cartpilot-java`。项目保留原始 Git 历史和许可，三端共用 `/api/{side}/v1` 网关前缀。Java 后端从原仓库的精选和导入目录初始化商品。所有金额以分存储和计算。

## 实现与验证

| 链路 | 实现 | 验证 |
| --- | --- | --- |
| 购买与交易 | `Catalog`、`Marketing`、`Trade`、`Store` | 本地 HTTP 集成测试覆盖开发短信、加购、结算、并发使用同一请求键下单、库存扣减、订单归属和模拟付款 |
| 助手 | `Assistants`、AgentScope `ReActAgent`、`OpenAIChatModel` 和 `Toolkit` | 本地模型协议夹具驱动真实 SDK 完成提案工具调用和第二轮回复。测试检查 SSE、跨用户确认被拒、重复批准只执行一次 |
| 商家与运营 | `Auth`、`Credentials`、`Backoffice`、`Returns` | Java 构建覆盖库存、发货、签收、退款状态流转和平台查询。单独记录端到端验证范围 |
| 部署 | Maven Wrapper、Dockerfile、Compose、三端静态站点 | 标准脚本版 Wrapper 与本机 PowerShell 不兼容，改用 Java 版 Wrapper 后 `verify` 通过。三个前端的生产构建通过，Compose 配置可解析 |

运行 `mvnw.cmd verify` 可复核 Java 回归；测试使用内存库和本地模型协议夹具。原始日志位于本地 [验证目录](../../../eval/verification/)。真实供应商调用、实际支付渠道、生产吞吐及三端全量功能尚待验收。当前范围和启动方式见[项目首页](../../../README.md)。

## 启用与回滚

本地 H2 数据位于 `var/`，容器使用 `cartpilot-data` 卷。停服后备份相应目录或卷可保存业务状态。上游基线保存在 `upstream/main`，可以另建检出目录运行上游版本，其业务数据库与本地演示库分别维护。

## 联调与复测

- `mvnw.cmd verify` 运行 6 个用例。新增回归覆盖发货、签收、退货入库、提现冻结和驳回、动态口令标准向量、提醒批准后的单次投递，以及活动库存的预留、抢购、取消和到期释放。
- 已运行三个前端的生产构建、工作区 TypeScript 检查和 112 个前端测试。使用 `web/e2e/java-platform.mjs` 启动独立内存库的 Java 服务并登录三个角色，验证买家商品详情、商家库存和运营实时看板。初次联调发现空库时运营分钟序列为空，修复为按真实订单聚合的 60 个分钟桶后复测通过。
- 复核前端命令为 `pnpm -r typecheck`、`pnpm test` 和 `pnpm build`。完成 Java 和三端生产构建后在 `web` 目录运行 `pnpm e2e:java`。默认使用本机 Edge，可用 `CARTPILOT_BROWSER=chrome` 选择 Chrome。
- 运行日志保存在 [Java 回归](../../../eval/verification/flash-verify.log)、[前端测试](../../../eval/verification/frontend-tests.log) 和 [浏览器复测](../../../eval/verification/final-browser.log)。MySQL 连接配置和建表脚本已提供，本机集成测试使用 H2。Compose 配置通过解析，本次机器上的 Docker Engine 未启动。
- 当前 Java 后端以单一进程交付。上游 15 个服务的独立部署、分布式事件和搜索索引，全量商家入驻、商品审核及其他尚未移植的页面接口，仍是完整迁移的差距。

## 网关对照与业务回归

冻结的上游网关清单收录了 292 条公开路由，每行附有上游文件和行号。`RouteInventoryTest` 将清单逐条交给 Spring MVC 的运行时路由表，并把结果写入 `target/acceptance/gateway-routes.tsv`。本轮买家匹配 91/98，商家匹配 47/94，运营匹配 20/100。业务回归另由 `PlatformTest` 验证。

助手回归覆盖真实 SDK 工具开始与结束事件、模型协议夹具报告的两轮用量、重连后的事件续读、运行及提案归属、批准结果回查。账号回归验证了令牌轮换、设备隔离、换绑和密码重置。评价回归经过下单、付款、发货、收货、买家提交、审核公开、店铺回复及申诉隐藏，验证重复评价和跨店回复会被拒绝。

执行 `mvnw.cmd verify` 后可查看路由明细和 JUnit 报告。此次执行共 9 个测试通过，日志位于 [本地验收记录](../../../eval/verification/reviews.log)。完整验收仍需补齐清单中的缺口，并对照每个业务入口验证行为。

## 独立 MySQL 与本轮覆盖

Java 打包与 H2 验收累计 16 个用例通过。更新后的网关对照同时检查字面路径与标识符参数，记录买家 98/98、商家 78/94、运营 35/100。每个覆盖数字指 Spring 路由匹配，业务断言见 `PlatformTest`。商家文案补全经 MySQL 8.4.6 和 H2 复核。原始执行及复现步骤分别见[数据库验收](数据库与恢复验收.md)、[目录与库存](目录与库存查询.md)与[商品审核](商品审核与智能补全.md)。

## 商品种子与通知连接关闭

目录种子已移到 `src/main/resources/catalog`。Maven 按标准资源路径打进 Java 包，API 镜像只需复制 `pom.xml` 和 `src`。前端开发模拟服务及两份离线目录生成脚本共用该位置，数据卡已更新。三端类型检查和 112 个前端用例通过。[前端测试记录](../../../eval/verification/seed-move-front-tests.log) · [Java 清理构建记录](../../../eval/verification/java-owned-catalog.log)

服务收到 Spring 上下文关闭事件后即结束买家及商家通知连接。完整回归此前因通知连接等待到服务器停机宽限期，总用时 45.6 秒。调整后同组 31 个用例通过，总用时 15.3 秒。[通知连接关闭复测](../../../eval/verification/graceful-notification-stop.log)

当前分支的复现与讲解路径汇总于 [Java 工程走读](../../面试演示/Java工程走读.md)，可分别验证商家改价、热点下单、故障恢复和三端交易。源代码来源说明已链接这份 Java 版记录。
