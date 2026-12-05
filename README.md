# CartPilot · 电商平台与购物助手

CartPilot 派生自 [Zesadv7/voyacart-agent](https://github.com/Zesadv7/voyacart-agent)，基线提交为 `8fea70cfde094c29b122e52ae2bcb98c5b98cd71`。买家、商家和运营前端沿用 React，后端使用 Java 21、Spring Boot 和 JDBC，默认使用本地 H2，另提供 MySQL 配置。购物与经营助手通过 AgentScope Java 1.0.12 调用模型。许可证及素材来源见 [来源说明](SOURCE_PROVENANCE.md)。

工程演示可从[商家 AgentScope 改价、热点下单与故障恢复](docs/面试演示/Java工程走读.md)开始。首版源码、可运行 JAR 和验收摘要见 [v1.0.0](https://github.com/wudilyy999/CartPilot/releases/tag/v1.0.0)。

## 本地运行

在项目根目录使用 JDK 21，第一次构建需要联网。Windows PowerShell 下执行以下命令。

```powershell
.\mvnw.cmd verify
$env:CARTPILOT_DEV_SMS = 'true'
java -jar target/cartpilot-1.0.0.jar
```

macOS 和 Linux 使用 `sh mvnw verify`。后端默认监听 `127.0.0.1:18100`，[健康检查](http://127.0.0.1:18100/health)返回进程状态，[就绪检查](http://127.0.0.1:18100/ready)读取事务数据库。H2 数据文件存放在项目的 `var/` 目录。使用已有 MySQL 8 实例时，为 CartPilot 创建独立数据库，设置 `SPRING_PROFILES_ACTIVE=mysql`、`CARTPILOT_DB`（JDBC URL）、`CARTPILOT_DB_USER` 和 `CARTPILOT_DB_PASSWORD`。开发短信开启时，买家可在登录页使用返回的本地验证码。

在另一个终端进入 `web/`，用 Node.js 24 及项目锁定的 pnpm 12.11.2 启动前端。

```sh
pnpm install --frozen-lockfile
pnpm dev
```

| 角色 | 本地页面 | 登录方式 |
| --- | --- | --- |
| 买家 | [购物商城](http://127.0.0.1:5180) | 开发短信，或注册后使用密码 |
| 商家 | [商家中心](http://127.0.0.1:5181) | 账号 `merchant`、环境变量 `CARTPILOT_MERCHANT_PASSWORD` 设置的密码和页面验证码 |
| 运营 | [运营平台](http://127.0.0.1:5182) | 账号 `admin`、`CARTPILOT_ADMIN_PASSWORD` 设置的密码和验证器的六位动态口令。将相同的 Base32 密钥配置给验证器和 `CARTPILOT_ADMIN_TOTP_SECRET` |

这些变量在启动 Java 进程前设置。也可执行 `docker compose up --build` 启动 API 和三个静态站点，买家、商家、运营的映射端口分别为 18080、18081、18082。若当前网络访问 Docker Hub 超时，可将 `CARTPILOT_IMAGE_REGISTRY` 设为 `public.ecr.aws/docker/library` 后重新构建。

## 配置 AgentScope

模型服务需支持 OpenAI 兼容的 Chat Completions 和工具调用。启动后端前设置 `MODEL_BASE_URL`（例如 `https://api.openai.com/v1`）、`MODEL_NAME` 和 `MODEL_API_KEY`。未配置模型时，助手状态接口返回 `available: false`，商城可以独立运行。

`Assistants.java` 按登录身份注册工具，买家可以查商品、试算券后价、查看购物车和自己的订单，商家可以对本店售价和库存提出调整。助手也可预览领券、结算、售后和商品提醒。模型生成的写入提案保存在数据库中，用户确认时服务端重新检查归属、版本、有效期和库存。对话与运行事件支持按会话读取，SSE 接口支持按 `Last-Event-ID` 续读。

如需按场景切换模型，可用 `CARTPILOT_MODEL_CHOICES` 提供同一模型服务支持的其他名称，以逗号分隔。运营台支持设置主备模型、超时和每日预算，运行开始时保存配置快照。评测页接受经运营确认的合成输入，按评测集版本记录逐项结果。[计量、熔断及评测记录](docs/改动记录/2026-12-02/智能体计量与运营回放.md)

要在浏览器演示 AgentScope 工具调用，可在构建后执行 `node web/e2e/java-platform.mjs --agent`。该流程在本机启动协议夹具，通过页面保存和删除偏好，并在两个标签页中核对加购提案获批前后的购物车。

Windows PowerShell 可执行 `./scripts/verify/package.ps1` 导出当前 Git 提交，在独立目录完成 Maven 验收，并将源码包、可运行 JAR 和测试摘要写入 `target/distribution`。本机已有 Maven 依赖缓存时可追加 `-Offline`。

## 高并发验收

七类 Java 压测入口覆盖持续结算下单、同键重复提交／丢回执、热点／分散库存、秒杀、千笔关单与千条物流异常通知。驱动启动独立业务 JAR，经真实 HTTP 与隔离数据库执行，保留逐请求 CSV、逐交易库存流水和逐条通知审计，并独立复算吞吐、P50／P95／P99、超时和实际在途峰值。

```powershell
./scripts/verify/capacity.ps1 -Concurrency @(500,1000) -DurationSeconds 60
./scripts/verify/mysql.ps1 -MySqlHome '本机 MySQL 目录' -Capacity -Concurrency @(500,1000) -DurationSeconds 60
```

H2／MySQL 的 500／1000 买家共 28 阶段、442,796 条请求已独立复核，库存、券、回执与消息一致性通过；首次超时和排队瓶颈保留在 [完整实测报告](docs/面试演示/Java高并发实测.md)。迁移矩阵、失败／复测和资源记录见 [Java 高并发完整迁移](docs/改动记录/2026-12-05/Java高并发完整迁移.md)。买家在已发货订单页可明确开启物流异常提醒，也可让 AgentScope 提出待确认的跟进提案；承运商签名配置和死信恢复见 [物流跟进与通知](docs/改动记录/2026-12-05/物流跟进与通知.md)。

## 本地复核

| 场景 | 复核方式 | 本次结果 |
| --- | --- | --- |
| Java 打包与 H2 | 在根目录运行 `./mvnw.cmd verify` | 69 个测试通过，含 SDK、购物和经营流程、路由对照与查询成本 |
| MySQL 8.4.6 | Windows 执行 `./scripts/verify/mysql.ps1 -MySqlHome '本机已解压的 MySQL 目录'` | 脚本启动独立回环实例、新建测试库、执行 HTTP 业务回归并关闭实例。覆盖员工、文案补全、优惠券、结算和余额核对的 39 个业务用例及 15 个物流／库存用例在独立库通过 |
| 三端生产构建联调 | 构建前端及 Java 包后，在 `web/` 执行 `pnpm e2e:java` | Edge 在三端生产构建中完成同一笔订单的购物车下单、模拟支付、商家发货、买家收货及运营查单，另覆盖员工邀请、结算审核、账单核实。加上 `--pages` 可巡检 58 个已登录静态页面入口 |

容器部署也可复核同一笔订单。验收用 Compose 环境和运行步骤见[容器部署与浏览器验收](docs/改动记录/2026-12-02/容器部署与浏览器验收.md)。

当前 Java 进程统一处理入驻及资质审核、商品草稿与运营审核、上下架、购物结算、库存预占、履约、退货、优惠券和本地资金模拟。运营强制下架会同步影响买家详情和下单复核。商家在编辑器中逐字段采纳 AgentScope 文案建议，保存和送审仍由商家发起。

工程取舍、失败记录与复现实验见[数据库与恢复验收](docs/改动记录/2026-12-02/数据库与恢复验收.md)、[目录与库存查询](docs/改动记录/2026-12-02/目录与库存查询.md)和[商品审核与智能补全](docs/改动记录/2026-12-02/商品审核与智能补全.md)。上游独立微服务架构与历史指标保存在 `docs/`，本地实现的行为覆盖持续以网关对照和业务验收核实。
