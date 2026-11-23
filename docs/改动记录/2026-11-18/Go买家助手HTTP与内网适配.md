# Go 买家助手 HTTP 与内网适配

## 需求与计划

以 `d7ac996` 为基线，对照 [买家接口 §12](../../platform/04-买家端接口.md) 和 [买家前端](../../../web/apps/buyer/src/)，先接通买家助手，再交付站内信与交易 HTTP。验收要求：用户不能读写别人的会话、运行或提案；同键重试不会重复创建；断线续传保留游标；内部 HTTP 只发往配置的地址，同时保留现有 Harness Prompt、工具合同和执行策略。承接 [Go 智能体安全核心](../2026-11-16/Go智能体安全核心.md)。

## 实现

- 买家网关把状态、页面提示、会话/历史、运行/取消、提案、托管任务、记忆和反馈接到既有 Kitex，复用买家鉴权及写入幂等。会话分页只有实际存在下一页时才返回下一页游标。状态查询真实 Agent RPC 和 LLM 网关的 `buyer_chat` 路由配置，不代表模型供应商在线。
- 运行 SSE 使用固定内网路径转发，保留原事件、续传游标及过期错误。上游使用内部密钥和由鉴权产生的买家主体；不转发浏览器的买家凭据或自报主体，不跟随跳转，不使用环境代理。
- `/internal/agent-delegations` 绑定买家、运行、登录会话和允许的范围，最多 120 秒。`/internal/agent-tools/:name` 在调用下游之前还会核对实时会话；购物车、券、订单、物流、售后资格和地址只能读本人数据，地址只给地区摘要。商品、同类商品、搜索、评价、比价和常规试算使用已有正式服务。规则提示无需模型生成。`/internal/agent-notifications` 将托管提示写进真实站内信，保留通知幂等。

源码：[公开入口](../../../gateways/buyer-gateway/agent.go)、[内部入口](../../../gateways/buyer-gateway/agent_internal.go)、[读适配器](../../../gateways/buyer-gateway/agent_tools_read.go)、[Agent HTTP 适配器](../../../services/agent/ports_http.go)。

## 回归、外部链路与未完成项

- 使用 Go 1.27.3、`GOCACHE=/tmp/voyacart-gocache`、独立临时 MySQL 和 Redis、回环 Kitex/HTTP。依次通过 [公开 HTTP 首测](../../../eval/verification/2026-11-18-buyer-go-agent/01-agent-http.txt)、[公开 HTTP 复测](../../../eval/verification/2026-11-18-buyer-go-agent/02-agent-http-final.txt) 及 [内部委托复测](../../../eval/verification/2026-11-18-buyer-go-agent/03-agent-internal.txt)。覆盖同键重试、跨用户拒绝、真实订单提示、委托与运行绑定、注销后拒绝访问、事件最终帧及续传。
- 接完通知与交易 HTTP 后，[全量竞态回归](../../../eval/verification/2026-11-18-buyer-go-remaining/03-race-regression.txt) 和 [静态检查](../../../eval/verification/2026-11-18-buyer-go-remaining/04-static.txt) 通过；Harness 影响检查返回 `harness_changed=false`。未执行真实模型、生产 Compose 或上线验收，模型效果和生产指标未知。原始日志及 [源码指纹](../../../eval/verification/2026-11-18-buyer-go-remaining/source.sha256) 只保存在本工作区。
- 仍不能预览或批准执行购物车变更、领券、提交结算和发起售后。现有领域 RPC 没有在同一个事务内核对快照、记录执行幂等并提交变更的能力；内部入口和批准路径明确返回不可用。历史跨域提案如果已经进入执行中，也不能通过此版适配器查询执行结果。拒绝提案、Agent 自有的托管任务审批和任务管理可用。
- `find_add_on_items` 缺真实 SKU 价格和库存筛选，试算也不支持指定券/模拟领券，相关购物车提示可能降级。旧运行无原登录会话记录时不能领取委托；托管核对也不绕过原会话的注销和过期。持久托管授权需要独立设计。前端未使用会话删除，Agent Kitex 没有持久化删除能力，本轮不接。

## 启用、回滚与版本

- 网关：`VC_AGENT_SERVICE_ADDR=agent:9015`、`VC_AGENT_SSE_URL=http://agent:8015`、`VC_LLM_SERVICE_ADDR=llm-gateway:9016`、`VC_AGENT_INTERNAL_KEY_FILE`、`VC_BUYER_INTERNAL_ADDR=:8083`。内部监听只放 Compose 私网。Agent、LLM 网关与此网关挂载同内容密钥。
- Agent：`VC_AGENT_ADDR=:9015`、`VC_AGENT_HTTP_ADDR=:8015`、`VC_AGENT_COMMERCE_URL=http://buyer-gateway:8083`、`VC_LLM_GATEWAY_URL=http://llm-gateway:8016`。委托和通知未单独配置时沿用交易适配器地址。接收会话和运行 SSE 的 Agent 实例启用 server，执行运行的实例启用 worker。LLM 网关跨容器监听使用 `VC_LLM_ADDR=:9016` 和 `VC_LLM_HTTP_ADDR=:8016`。
- 回滚时先停向这版网关发新的助手请求/运行，再回退网关与 Agent；也可暂不配置 `VC_AGENT_SERVICE_ADDR`，保留基础买家接口，助手不可用。现有数据库记录不需要删除，本部分没有新增 Agent 迁移。
- 本地实现 `df96b59`、`f1dce76`；内部 HTTP 禁止跟随跳转及会话字段收敛随 `2fbb74f` 提交。未推送。

## Astra High 复审修复

- 基线 `e9b99cb`。网关把当前 SSE 连接最初认证的 SID 发给 Agent。Agent 在发送每帧前检查该 SID，撤销后结束旧连接。同一买家使用有效的新登录会话仍可订阅自己的运行。终态从 MySQL 按原序号续传，运行中发现 Redis 缺口也回查 SQL。事件过期或 SQL 序号不完整时返回 410，已发送 HTTP 头的连接断开后由重连获得 410。
- 前端对暂时 5xx 和断流按 0.6、1.5、3 秒重连并沿用游标，收到 410 时回读会话历史。买家界面根据网关能力仅开放托管提案的批准，旧交易提案可以拒绝。已发出的不支持的批准返回明确业务错误。
- 恢复买家托管任务时，以本次受信请求中的登录会话替换数据库原 SID，保留任务的主体和权限范围。发现完成中的核对引用旧 SID 时保留原事件并按新 SID 重排。Redis 连接接受 `VC_REDIS_ADDRS`，一个地址默认单节点，多个地址启用 Cluster，单种子集群可设 `VC_REDIS_CLUSTER=true`。旧 `VC_REDIS_ADDR` 继续兼容。参与通知和会话复查的服务须使用同一 Redis 和键前缀。回滚客户端可恢复原单节点配置。更新的托管 SID 保存在现有 JSON 字段，无迁移。
- 验证：首轮 [Go 容器集成](../../../eval/verification/2026-11-18-buyer-high-review/01-run-sse.txt) 卡在 Docker 探活并超时。新运行流终帧丢失、已建连接撤销和托管恢复竞态用例均已编译，本次 Docker 不可用，未完成这些实库用例，也未验证实际 Redis Cluster。此前分支的隔离实库日志仍属于上一次版本。现有 [Go 短测](../../../eval/verification/2026-11-18-buyer-high-review/12-go-final-short.txt)、[前端回归](../../../eval/verification/2026-11-18-buyer-high-review/08-web-recovery-retest.txt) 和 [静态检查](../../../eval/verification/2026-11-18-buyer-high-review/14-go-static-final.txt) 通过。前端首轮新增用例类型错误已修复，原始 [失败日志](../../../eval/verification/2026-11-18-buyer-high-review/07-web-recovery.txt) 保留。
- [最终 Harness impact](../../../eval/verification/2026-11-18-buyer-high-review/16-harness-impact-final.txt) 返回 `harness_changed=false`。未修改 Prompt、模型配置、工具定义和执行策略。当前环境缺少独立真实模型评测凭据及端点，本轮没有真实模型冒烟或效果验收，历史评测结果不用于证明这些修复通过模型验收。
- 实现提交 `37c7817`、`7b1575a`、`e55733b`、`e407958`、`e69504e`、`c99e3b1`。[本地源码指纹](../../../eval/verification/2026-11-18-buyer-high-review/source.sha256) 和 [主线临时索引试应用](../../../eval/verification/2026-11-18-buyer-high-review/18-review-mainline-apply.txt) 可复核，后者不包含联调。
