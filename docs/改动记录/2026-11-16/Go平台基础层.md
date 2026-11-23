# Go 平台基础层

## 需求

开始把多商家电商平台从前端模拟数据重写为可落地的 Go 后端，先交付各服务共用的基础能力。

## 变更

- 提交 `542cd12`：统一错误体、配置读取、发号器（etcd 租约分配全局机器号、28 位业务单号）、分库分表 SQL 改写、MySQL 连接与事务、本地消息表与投递器、RocketMQ 生产与消费、幂等、限流、分布式锁、健康检查与关闭、结构化日志、集成测试用容器。
- 本地编排 `deploy/compose`：MySQL、六节点 Redis Cluster、RocketMQ（含顺序主题、定时消息与消费组）、etcd、RustFS 对象存储；`make infra` 初始化集群与主题。
- 提交 `4df7e9a` 修复第一轮审阅：机器号改为全平台唯一租约、租约失效后发号停止；幂等键支持规范化指纹与旧持有者隔离；本地消息表按数据库序号顺序认领，调用方需持业务行锁；顺序消息主题显式创建顺序消费组并关闭自动建组；刷新令牌会话删除替代版本号；消息外壳补 `trace_parent`。
- 决策：本地对象存储用 RustFS（MinIO 镜像在环境里拉不到）；`topics.sh` 显式创建所有消费组（含测试组 `cg_test`），统一 `-o true` 顺序消费，broker 设 `autoCreateSubscriptionGroup=false`；`.artifacts` 下的证据不提交。

## 验证

- `go vet ./...`、`go test -race -count=1 ./pkg/...` 全部通过（证据：`eval/verification/2026-11-16-go-foundation/review-fix-race.txt`）。
- 新增并发消费仅应用一次、崩溃认领后租约到期重新投递，各跑 3 遍通过。
- 真实 RocketMQ：即时消息 74 ms、5 秒定时消息 5.79 s、死信回调均通过（证据：`eval/verification/2026-11-16-go-foundation/orderly-group-mq.txt`）。
- 审阅：子 agent（gpt-6-astra / high）对 `542cd12` 给出 P0/P1/P2 清单，修复后重新验证；本轮修复未再单独复审。

## 失败与修复

- 本地消息表顺序测试偶发失败：应用与数据库时钟相差几毫秒；调度列统一改取 `UTC_TIMESTAMP(3)`，重复 6 次通过。
- outbox JSON 字段比较失败：MySQL 会重排/格式化 JSON；改为比较语义。
- testcontainers 报 `port 3306/tcp not found`：增加端口可连的等待条件。
- RocketMQ broker 存储卷 root 属主导致启动失败：加卷初始化容器。
- RocketMQ Go 客户端默认开 TLS 导致 `context deadline`：`mq.Configure(false)` 显式关闭。
- Proxy 返回容器内部主机名，宿主机测试连不上：MQ 集成测试放进 compose 网络（`make go-test-mq`）。
- RustFS 读不了 0600 密钥文件：生成时设 0644。
- `make infra` 返回 1：新版 compose 把已正常退出的一次性任务视为失败；改为先 `up -d`，再分别等待两个任务容器退出码。
- 一次 `go list` 报标准库缺包与构建缓存文件丢失：重跑即恢复正常，未复现。

## 未完成

- 业务服务与网关尚未接入真实编排；账号服务是第一个模块。
- RocketMQ 管理接口、消费积压继续沿用 R1 的设计，未做生产压测。
