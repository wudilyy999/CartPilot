# Go 平台本地编排与迁移

## 需求与实现

- [Go Compose 扩展](../../../deploy/compose/docker-compose.platform.yml)增加交易服务、买家网关、代理、Agent 和模型网关，依赖 MySQL 迁移成功与基础设施就绪。Go 二进制通过 [固定构建镜像](../../../deploy/compose/platform.Dockerfile)生成，容器以非 root 用户运行。外部端口绑定回环，RPC 与探针留在容器网络。
- [迁移入口](../../../cmd/platform-migrate/main.go)使用 MySQL 会话锁。按服务库记录已执行 SQL 内容指纹和失败中的版本，重跑跳过一致的已执行版本。遇到无登记旧库、历史文件变化或部分 DDL 成功时终止，要求人工先核对。这不是自动执行向下迁移的工具。
- [本地密钥](../../../cmd/platform-secrets/main.go)保留已有私钥和对称密钥，生成文件挂载给需要的进程。Compose 开发环境的各数据库账户仅获自身库读写权限，使用一份本地随机口令。生产须用独立账号口令与独立的密钥管理。
- [本地模拟支付](../../../cmd/paymock/main.go)提供用户明确确认的页面，读取支付服务的记录金额，用隔离的 Ed25519 密钥调用支付状态机。仅本地测试使用，无法对接或结算真实支付通道。

## 已执行验证

- [入口竞态测试](../../../eval/verification/2026-11-18-go-platform-compose/commands-race.txt)中，模拟支付金额和签名检查通过，真实临时 MySQL 验证迁移重放、改动拒绝与部分 DDL 防误重跑。
- [隔离基础设施](../../../eval/verification/2026-11-18-go-platform-compose/infra.txt)启动。对新建 MySQL 完成服务库迁移，原样重跑通过。[首次](../../../eval/verification/2026-11-18-go-platform-compose/real-migrate.txt) · [重跑](../../../eval/verification/2026-11-18-go-platform-compose/real-migrate-rerun.txt)
- 买家 Web 镜像构建通过。首轮本机 OpenSSL 对 Ed25519 不支持，密钥准备已改为 Go。[镜像构建](../../../eval/verification/2026-11-18-go-platform-compose/web-build.txt)

## 启用、回滚与边界

用 `make platform-up` 准备本地密钥、构建镜像和启动应用。依赖外部数据库、容器或公网服务的非本机构建要以环境结果为准。单节点开发 Redis 用于兼容现有领域客户端，独立的六节点 Redis Cluster 仍保留用于专项测试；当前联调不代表交易服务已适配 Redis Cluster。Go 后端本地一库 64 张订单分表。没有指定模型时，模型调用明确不可用，不产生假模型结果。

用 `make platform-down` 停止同项目服务，保留卷和密钥。迁移失败时保留失败标记和数据库，核对备份与已执行 DDL 后由操作者决定恢复路径。未验证生产升级、真实短信、支付、物流服务和 Kubernetes 发布。
