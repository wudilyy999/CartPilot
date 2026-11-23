# Agent 消费组停机迁移与上线接管

基线 `8cc84ec`，处理 `5d572ca` 的五项迁移审阅意见。迁出六主题共 48 队列，订单八队列继续由原组消费。首次切换校验已有目标与原起点完全一致，检查订单原位点、顺序 POP 持久化 ACK、可见重试和在途投递；回退需要原起点仍可用且新组尚未推进。普通入口只凭已核验回执接受上线后的前进。

[引导脚本](../../../deploy/compose/rocketmq/topics.sh) · [队列门禁](../../../deploy/compose/rocketmq/AgentOffsets.java) · [启用、历史接管及回退手册](../../platform/Agent消费组迁移.md)

已离线核对 12:10 的 `d4240fc` 三阶段原始记录，48 个目标从缺失写到准确源点，立即复查完整。本次四文件清单的审核摘要为 `252202b8348dcbd7ff3db0a9ce285f555998dbcbae79f0e8ee3b466f596fe469`。现场执行者通过 `CUTOVER_REVIEW_SHA256` 显式传入此值，并只读挂载上述原件。通用入口逐项检查原件内容与当前 Broker 后签发凭据。实际主栈接管由运维执行。[历史证据核对](../../../eval/verification/2026-11-21-agent-mq-cutover/historical-audit.txt)

独立 5.3.3 Broker 首次引导已通过，Go 消息包测试已通过。初次验证时保留该阶段结果。最终复测见下。[首次引导](../../../eval/verification/2026-11-21-agent-mq-cutover/fresh.log) · [Go 测试](../../../eval/verification/2026-11-21-agent-mq-cutover/pkg-mq.txt)

## 上线门禁复审

在 `94b794e` 上追加两项门禁。普通引导和显式接管逐主题比较 Broker 返回的过滤类型及完整 Tag 集合。首次离线初始化仅对范围为 `[0,0]`、原提交缺失的订单队列写零，并在签发凭据前读回；保留已有提交。历史原件中八条订单提交均非空。隔离用例覆盖首单后的重复引导、物流漏订和错误过滤类型。

## 本机已有栈接管

主线在核验四份历史原件后，以审核摘要接管了同一个持续在线的 Broker。读回 48 个已有目标位点，待初始化为零，普通引导通过。所有订单原位点均已存在，本机无需补写空订单队列起点。[接管记录](../../../eval/verification/2026-11-21-assistant/adopt-reviewed.log) · [在线复核](../../../eval/verification/2026-11-21-assistant/bootstrap-final-online.log)
## 隔离 Broker 最终复测

核心 `94b794e` 已合入主线 `2a53c0a`。独立分支在追加提交 `4426882` 上重新完成全套用例，日志含 26 条 PASS。复用固定 5.3.3 镜像，运行正式 Go 客户端、内嵌 Proxy、真实队列与顺序 POP/ACK。首单进入后原订单位点仍为 0。首次无凭据超前、未确认顺序投递、重试积压、订单源点缺失或越界、错误摘要、漏订 Tag、过滤类型不符及不安全回退均被拒绝。迁移复制物流起点 2，保留队尾 3 的积压；三个正式 Go 客户端在线、目标真实 ACK 到 3 后普通初始化成功。历史接管夹具重放完整三阶段格式；采用后目标 4、旧物流 3、订单 1，随后普通入口通过。真实主栈历史原件仅做离线解析。[最终隔离日志](../../../eval/verification/2026-11-21-agent-mq-cutover/planck.log) · [原件解析](../../../eval/verification/2026-11-21-agent-mq-cutover/historical-java.txt) · [代码指纹](../../../eval/verification/2026-11-21-agent-mq-cutover/fingerprints.txt)

保留了阶段失败。构造 POP V2 重试主题被管理接口拒绝，V1 特殊主题发送被 Broker 拒绝，最终以实际传统重试主题造积压，并独立制造真实未 ACK 顺序 POP。两轮中途变更挂载源的开发运行分别出现脚本读取错误和 Java 编译错误；另一次负例未得到预期的错误断言。最终在固定版本重跑，显式接管错误摘要、正确摘要但订阅错误和成功采用均已通过。[V2 失败](../../../eval/verification/2026-11-21-agent-mq-cutover/cases-1.log) · [V1 失败](../../../eval/verification/2026-11-21-agent-mq-cutover/cases-2.log) · [脚本错误](../../../eval/verification/2026-11-21-agent-mq-cutover/cases-3.log) · [编译错误](../../../eval/verification/2026-11-21-agent-mq-cutover/cases-final.log) · [负例断言](../../../eval/verification/2026-11-21-agent-mq-cutover/verified.log)

本轮临时容器、网络和卷全部回收，镜像未构建，共享缓存 705.6 MB。主栈 34 个运行容器、0 个 unhealthy；复核仅查看容器元数据。[资源复核](../../../eval/verification/2026-11-21-agent-mq-cutover/resources-after.txt)
