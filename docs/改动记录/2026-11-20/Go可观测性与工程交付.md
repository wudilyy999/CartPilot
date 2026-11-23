# Go 平台监控与工程交付

为三端定位一次购物请求的慢点，并让代码审阅与数据迁移可以独立复核。

- 网关 HTTP、内部 RPC、订单与消息操作带有耗时直方图。商品详情缓存区分本地、Redis 与回源。消息指标区分历史写入、正在等待处理的死信、待投递事件数量与最老等待时间。
- `make platform-up VC_OBSERVE=1` 启动只监听本机端口的 Prometheus、Grafana 和 Jaeger。Collector 对错误和慢请求优先保留链路，普通请求按比例采样。相关源码在 `pkg/observe`、`pkg/gatewayobserve`、`pkg/runtime` 及 `deploy/compose/observability`。
- 实测 Prometheus 能加载全部六条规则，Collector 配置验证退出成功。[规则检查](../../../eval/verification/2026-11-20-observability/promtool.txt)
- Go 与 Web 工作流按变更范围运行。Kubernetes 清单从同一份服务配置生成，引用已有的 Secret，数据库迁移单独运行。[部署说明](../../platform/11-部署与可观测性.md)
- 压测暴露连接池参数插值将 JSON 字节串标为二进制的问题。出站事件现在以 JSON 文本写库。完整保留了第一版候选失败与修正回归。[首次持续负载](../../../eval/verification/2026-11-20-soak/candidate-500.jsonl) · [JSON 与历史迁移回归](../../../eval/verification/2026-11-20-delivery/driver-and-migration.txt)
- 数据库在备份、构建和多个临时测试库重叠时内存不足退出；从原卷恢复后核对了 3,602 件商品，并通过独立、限内存客户端完成升级业务库备份。Elasticsearch 同期退出后从原卷恢复，搜索、订单、MySQL 重新达到健康状态。[恢复检查](../../../eval/verification/2026-11-20-compose/current-health.txt) · [备份校验](../../../eval/verification/2026-11-20-compose/backup-domains.txt)
- 保留确定性检查、机制实测与最终三端联调的各自口径。本机 Compose 记录不能证明多节点可用性；Kubernetes 集群运行与外部模型效果需要各自的环境和实测。
