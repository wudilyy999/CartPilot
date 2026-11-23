# Voyacart · 多商家电商平台

一个以 Go 微服务为核心的电商工程项目，覆盖买家选购、订单支付、商家发货与售后、平台审核及结算。购物和经营助手复用同一套业务数据、权限和确认流程。

**Go · Hertz · Kitex · MySQL · Redis · RocketMQ · Elasticsearch · etcd · React · Docker Compose**

```mermaid
flowchart LR
  Buyer[买家端] --> B[买家网关]
  Shop[商家端] --> M[商家网关]
  Ops[运营端] --> A[运营网关]
  B & M & A --> S[Go 领域服务 · Kitex RPC]
  S --> DB[(MySQL)]
  S --> R[(Redis)]
  S --> ES[(Elasticsearch)]
  DB --> O[本地消息表 Outbox]
  O --> MQ[RocketMQ]
  MQ --> S
  B & M --> Agent[购物与经营助手]
  MQ --> Agent
  Agent --> LLM[模型网关]
```

## 快速开始

需要 Go 1.27、Docker Engine 或 Docker Desktop、Compose v2、Buildx 和 Make。首次构建需要联网下载依赖和镜像，建议给 Docker 分配 8 GB 以上内存并预留足够的磁盘空间。

在仓库根目录启动独立的演示环境。下列变量让其他本地项目可以保留自己的镜像和数据库。

```bash
export COMPOSE_PROJECT_NAME=voyacart-demo
export VC_PLATFORM_IMAGE=voyacart-platform:demo-release
export VC_BUYER_WEB_IMAGE=voyacart-web-buyer:demo-release
export VC_MERCHANT_WEB_IMAGE=voyacart-web-merchant:demo-release
export VC_ADMIN_WEB_IMAGE=voyacart-web-admin:demo-release
make platform-up PLATFORM_BUILDER=voyacart-release-check PLATFORM_IMAGE_PRUNE=true
```

| 入口 | 用途 |
| --- | --- |
| [买家端](http://127.0.0.1:18080) | 商品、购物车、订单、售后、购物助手 |
| [商家中心](http://127.0.0.1:18081) | 入驻、商品库存、订单、售后及经营助手 |
| [运营平台](http://127.0.0.1:18082) | 审核、风控、结算及运营查询 |

首次启动创建空业务库并执行 SQL 迁移。本地模拟支付和承运商供业务联调用。买家可使用开发短信注册，商家和运营账号按[首次使用说明](docs/首次启动与账号.md)登记。默认未配置大模型，调用会返回 `LLM_UNAVAILABLE`。接入真实支付渠道、承运商或模型服务后，需分别验收回调、物流轨迹和模型调用。

## 现场演示

启动完成后直接运行：

```bash
bash scripts/loadtest/go_burst/interview.sh voyacart-demo
```

脚本独立创建当轮合成买家、店铺和商品，自动走真实下单和库存服务，并查询 MySQL 判定业务不变量。

- 同一买家以同一请求键并发提交 8 次，丢弃首个成功响应正文后重试，最终只有 1 笔交易。
- 12 个独立业务号争抢 3 件库存，恰好 3 笔成功、9 笔库存不足；两次释放后的库存和流水保持一致。

[演示完整步骤与 SQL](docs/面试演示/同键下单与热点库存.md)

## 工程设计

| 关注点 | 实现与文档 |
| --- | --- |
| 防重复交易、库存、券、付款、退款 | Redis 准入与请求状态、MySQL 唯一约束、事务、锁券/释放与补偿。[交易一致性](docs/platform/08-核心链路与一致性.md) |
| 跨服务可靠交付 | 本地 Outbox、MQ 消费去重、延迟关单、退款 Saga、失败回查。[消息与异步任务](docs/platform/10-消息与异步任务.md) |
| 秒杀和搜索 | Redis 原子库存操作、限量预约、Elasticsearch 变更索引。[数据模型](docs/platform/09-数据模型.md) |
| 领域助手 | 商品对比、凑单、订单跟进、商家经营提示，写入提案经用户确认并再次校验。[智能体设计](docs/platform/07-智能体设计.md) |
| 部署与观测 | Compose、独立构建缓存、OpenTelemetry、Prometheus、Kubernetes 配置。[部署与观测](docs/platform/11-部署与可观测性.md) · [K8s 清单](deploy/k8s/README.md) |

## 性能证据

历史验收在本地隔离 Compose、3,602 件合成商品的数据集上进行，保留了失败样本和不同准入配置的结果。

| 1000 并发工作负载 | 实测 |
| --- | --- |
| 普通下单（默认准入配置，单轮） | 首次成单 19,008 笔 / 23,254 次试算；295.47 笔/秒；提交 P95 2,106 ms |
| 秒杀提交 | 594 笔受理对应 594 笔实际订单；P95 54 ms |
| 热点库存（600 件） | 成功预占 600 件，逐笔核对无超卖；P95 1,772 ms |
| 助手物流提醒（1000 个符合条件的事件） | 1000 个不同消息，最后一个回调后 33.14 秒内从买家列表读齐 |

[指标口径与公开验收摘要](docs/面试演示/验收与性能.md) · [简历及面试讲解](docs/面试演示/简历与讲解.md)

## 开发

```bash
go test -short ./...
go vet ./...
cd web
corepack enable
pnpm install --frozen-lockfile
pnpm typecheck
pnpm test
```

买家提醒的浏览器测试还需要本机安装 Google Chrome。在上面的 `web` 目录完成依赖安装后，执行 `node --test ../scripts/loadtest/observe_buyer_notice.test.cjs`。

完整数据库回归命令为 `go test -race -p 2 ./...`，需要 Docker。项目内包含 [Go 工程 CI](.github/workflows/go-platform.yml)。

停止演示环境，在设置了上述环境变量的终端执行 `make platform-down`。数据库卷保留。项目专用构建器可用 `docker buildx prune --builder voyacart-release-check --max-used-space 6GB --reserved-space 1GB --all --force` 回收。

[设计文档](docs/platform/README.md) · [源码来源](SOURCE_PROVENANCE.md) · [MIT 许可证](LICENSE) · [第三方数据许可](third_party/esci-data/README.md)
