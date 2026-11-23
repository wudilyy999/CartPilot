# Go 模型网关熔断与未知用量

主模型打开熔断后，Redis 原子分配单个半开试探，其他实例走既有备用路由。试探完成时只允许持有当次凭据的请求改变状态。模型请求已发出但结果不明时保留预算与账本状态，随后统计依赖报错不会让预留误退回。

- 源码 [模型网关](../../../services/llm-gateway/gateway.go)和[并发测试](../../../services/llm-gateway/gateway_test.go)，版本 `153502a`、`0b7e15d` 和 `30dcf3e`。应用沿用原熔断阈值、额度和模型策略。[隔离真实 Redis 复测](../../../eval/verification/2026-11-18-go-module-close/llm-breaker-epoch-redis.txt)覆盖首次熔断及迟到回执。
- [Redis、MySQL 与模拟提供方联测](../../../eval/verification/2026-11-18-go-module-close/llm-breaker.txt)覆盖跨实例并发试探及半开恢复。没有真实模型评测凭据。Harness 保存了[基线报告](../../../eval/verification/2026-11-18-go-module-close/harness-baseline/report.html)和[最后一次评测](../../../eval/verification/2026-11-18-go-module-close/harness-latest/report.html)，真实模型质量及消耗未知。
- Redis 继续复用现有熔断键，新增短租约只绑定活动探测。回退网关实例后，保留调用账本与预算，到期探测凭据可自然释放。涉及账本及缓存的回退不执行数据库删除操作。
