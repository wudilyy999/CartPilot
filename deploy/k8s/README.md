# Kubernetes 内网集成环境

从同一份 Compose 配置生成 Go 应用、三个网关、两个模拟渠道与三端 Web 的 Deployment 和 ClusterIP Service。数据库迁移单独生成 Job。开发短信和模拟付款在此环境启用，只供内网联调。

1. 本地预览运行 `make k8s-render`。发布时用 `make k8s-render K8S_RENDER_DIR="$release_dir" K8S_PLATFORM_IMAGE="$platform_digest"`，每次发行使用单独目录。`platform_digest` 填写已推送的 `仓库名@sha256:64位摘要`，迁移和全部 Go 工作负载共用该镜像。检查输出，并在应用清单中固定三端 Web 镜像。
2. 在目标命名空间接入持久化的 MySQL、Redis、RocketMQ、Elasticsearch、etcd 和 S3 兼容对象存储（Compose 使用 RustFS，服务名 objectstore、端口 9000）。内网 Compose 首次上传可建私有桶。目标集群预建私有桶 `voyacart-images`，在商家网关设置 `VC_OBJECTSTORE_ENDPOINT`、`VC_OBJECTSTORE_TLS`、`VC_OBJECTSTORE_ACCESS_KEY`，通过 `objectstore_secret_key` 挂载仅能读写该桶的密钥。三端 Web 从商家网关读取公开商品及店铺图片。接入这些服务时，按 Compose 内部名称建立 Service DNS。准备应用库凭据、签名和加密密钥，使用名为 `voyacart-platform` 的 Secret。键名与本地密钥文件名一致，包含 PEM 扩展名。每个应用只挂载自己的键。
3. 初始化 RocketMQ 主题。备份数据库并排空旧版本写入。在同一命名空间串行发布。执行 `python3 deploy/k8s/release.py "$release_dir" --context "$cluster" --namespace "$namespace"`。脚本申请本版 Job，按完整 Job 名等待 Complete，最长 42 分钟，成功才应用事先渲染的应用清单。镜像摘要或迁移模板变化生成新名；相同版本可复用已成功的 Job。失败或等待超时后查看该 Job 的条件和日志，再决定重试方式。保留历史 Job 供查证。部署变更前复核单机数据库连接预算与副本数。
4. 使用端口转发查看三个 Web Service 的 8080 端口。核对买家下单、商家发货、运营查询、超时关单和对账。应用可按镜像版本回滚；涉及不可逆业务状态时，按模块变更记录处理数据库。

本仓验证清单可以用 kubectl 本地渲染。集群存储、真实模型、生产短信、Ingress、证书及灾备由目标环境提供。
