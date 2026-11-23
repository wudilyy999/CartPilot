# Go 买家助手提案执行

## 需求与验收条件

从 `2e583e9` 的买家网关降级入口接通订单提交和可独立提交的购物车操作。预览需绑定所属助手运行及发起时的买家登录会话。批准时核对提案版本和内容指纹，领域核对原业务快照，以同一提案 ID 查询执行回执。超时或无回执时保持待核对，后台只查结果。承接 [买家助手 HTTP 与内网适配](Go买家助手HTTP与内网适配.md) 和 [Go 智能体安全核心](../2026-11-16/Go智能体安全核心.md)。

## 实现与接线

- `checkout_submit` 是买家主动发起的提案。用当前买家令牌和 `Idempotency-Key` 调用 `POST /api/buyer/v1/agent/runs/{run_id}/checkout-submit-preview`，请求体为 `{"checkout_session_id":"<已有结算会话>"}`。要求该运行已成功结束，且属于当前登录会话。返回 201 和待批准提案，含商品、件数、收货地区、运费和应付金额。模型的 `propose_checkout` 工具合同及提交、支付政策沿用原定义。
- 买家通过既有 `POST /api/buyer/v1/agent/proposals/{id}/decision` 送交 `proposal_version` 和 `decision=approve`。创建和批准的 HTTP 幂等缓存按登录会话隔离。Agent 确认归属、权限、会话、版本与内容指纹后切换到 `executing`。内部预览支持对应的买家或委托凭据，内部执行只接收与原登录会话匹配的真实买家凭据。
- 下单复用 order 的 Redis 结算和定价逻辑。Redis 在同一脚本原子核对版本并持有认领，认领期间普通结算改版无法覆盖该份快照。订单服务在重新试算、校验价格及地址后走正式库存、券和订单流程。订单成功以主库唯一交易回执为准，订单和 outbox 同事务提交。订单服务按买家和提案 ID 保存指纹、内部交易请求号和确定性失效回执。原键重复只能读取结果。有成功回执时返回 `/pay/{trade_no}`，付款仍由买家在收银台进行。
- `cart_changes` 只开放每项均为 `action=remove, quantity=0` 的整行删除，支持整批。预览读取 cart 主库的规格、标题、数量、勾选、有效标记、加入时价格及时间。执行同事务锁定并重读全部行、逐项核对、整批删除和写入回执。任一行变化返回整批失效，回执写入失败时整批回滚。加购、改数量、混合批次及旧格式提案沿用不可用行为。领券、售后及模型的结算会话提案继续降级。
- `POST /internal/agent-executions/by-request` 使用原有主体、提案 ID 合同，按买家查 cart 或 order 回执。成功、失效才收敛，`processing` 或 `not_found` 保持 `executing`。若已接单但在领域写入前失去进程，可能长期处理中，需线下核对，系统不会重发。网关记录已收到回执的类型、提案 ID 和状态。

对应 [买家网关预览与执行](../../../gateways/buyer-gateway/agent_execution.go)、[Agent 提案](../../../services/agent/proposals.go)、[cart 移除事务](../../../services/cart/internal/service/agent_remove.go)、[order 下单回执](../../../services/order/internal/service/agent_checkout.go) 和 [Redis 结算认领](../../../services/order/internal/service/checkout.go)。

## 回归与外部链路

- Go 1.27.3，`GOCACHE=/tmp/voyacart-gocache`，按包串行开启隔离 MySQL 8.4、Redis 8.2 和回环 Kitex/HTTP。cart 回归刻意使回执插入报错，验证两行均保留，再复测整批删除、规格变化、同键和跨买家回执。order 在测试商品、库存、地址及营销适配下核对 Redis 改版、下单交易回执、已成单但响应未知、未成单的未知结果和普通结算回归。
- 买家网关经过真实 Agent Kitex、Agent MySQL 和 Redis，在购物车与订单下游夹具上核对发起、跨登录会话、HTTP 幂等缓存、错误版本、委托执行拒绝、原指纹及批量降级。模拟订单首次响应未知后，Agent 只读恢复收银台链接。阶段原始记录见 [cart 首测](../../../eval/verification/2026-11-18-go-buyer-agent-execution/cart-first.log)、[order 首测](../../../eval/verification/2026-11-18-go-buyer-agent-execution/order-first.log) 和 [网关及 Agent 首测](../../../eval/verification/2026-11-18-go-buyer-agent-execution/gateway-first.log)。
- 最终 22 个 [目标实库回归用例](../../../eval/verification/2026-11-18-go-buyer-agent-execution/targeted-final.log)、[全仓 Go 短测](../../../eval/verification/2026-11-18-go-buyer-agent-execution/go-short-final.log) 和 [源码指纹](../../../eval/verification/2026-11-18-go-buyer-agent-execution/source.sha256) 保存在工作树。默认系统 Python 缺少 AgentScope，改用仓库现有 Python 环境完成 [Harness 影响检查](../../../eval/verification/2026-11-18-go-buyer-agent-execution/harness-impact.log)，结果为 `harness_changed=false`。本轮未跑真实模型、支付、端到端 Compose 或生产效果验收，外部链路和生产指标未知。

## 启用、回滚与版本

- 部署先应用 cart `0002_agent_remove_receipt` 与 order `0016_agent_checkout_receipt`，再升级 cart、order、Agent 和 buyer-gateway。IDL 已按此版重新生成，两次生成指纹一致，沿用既有私网地址和密钥配置。[IDL 生成记录](../../../eval/verification/2026-11-18-go-buyer-agent-execution/idl-regeneration.log)。买家前端尚未加入发起 `checkout_submit` 的按钮，现可通过上述买家 API 发起并走原提案确认。
- 回滚时先停止新提案写入，再用本版查清已有待核对提案，随后回退 gateway 和 Agent，再回退 cart 和 order。保留回执表和已建订单。删除表的下行迁移只适用于不用保留任何本版回执的隔离环境。
- 基线 `2e583e9`，实现提交 `d037e5e`。

## 平台分支合入

合入 `890465d` 后，订单提案回执迁移顺延为 0017，排在运营查询索引 0016 之后。独立工作树的实库报告仍对应原 0016 文件内容。


## P1 审阅修正

在 `9102d1b` 上补齐授权和回执收敛。买家批准仍绑定提案归属、所属运行、原登录会话、提案版本及快照指纹。订单仍只创建待支付交易。购物车仍仅支持确认后的整批整行移除。

- `VC_AGENT_EFFECTS_RPC_KEY_FILE` 仅挂至 buyer-gateway、cart、order。网关经 Kitex TTHeader 传递 `voyacart-agent-effects-key`。cart 的 `PreviewAgentRemove`、`ExecuteAgentRemove`、`GetAgentRemoveReceipt` 和 order 的 `ExecuteAgentCheckout`、`GetAgentCheckoutReceipt` 均校验该密钥。
- `VC_AGENT_BUYER_WRITE_KEY_FILE` 仅挂至 buyer-gateway 与启用了 `server` 角色的 Agent。Agent 向网关内部执行和查单路由发送 `X-Internal-Authorization: Bearer <写入密钥>`，执行同时携带买家 JWT。反向的买家 `DecideProposal` 与 `PreviewCheckoutSubmit` 经 Kitex TTHeader 传递 `voyacart-agent-buyer-write-key`。两把密钥均为独立随机 32 字节，文件存放其 64 位十六进制文本。常规读取、预览、委托和 SSE 继续使用原内部凭据。
- cart 用户锁忙时按原买家、提案 ID 和指纹持久化失败回执。失败与删除共用回执唯一键，先写成功回执的执行结果可重放，先写失败回执时在途删除事务回滚。order 已确定的结算失效和 Agent 已收到的终态用独立短时上下文写入。只有明确拒绝收敛为失败；没有持久回执的中断和结果未知继续只读核对。
- 对账按提案类型查对应领域，按独立的最后尝试时间推进队列。单项异常会随当轮日志报告，后续提案继续核对。业务状态时间仍用于批准与终态变更。

启用前应用 Agent `0020_proposal_reconcile` 和 cart `0020_agent_remove_failed`，合入时沿用主线 order `0016` 运营索引与 `0017` 回执迁移。本轮没有新增 order 迁移。切换时暂停新确认并协调更新四个进程，内部查单请求新增提案类型。回退时先暂停确认并核对在途提案，保留购物车失败回执和对账字段。cart 下行迁移只用于没有失败记录的隔离环境。

对应 [Agent 决策与对账](../../../services/agent/proposals.go)、[网关授权](../../../gateways/buyer-gateway/agent_internal.go)、[领域 RPC 密钥](../../../pkg/rpc/operations.go)、[cart 回执](../../../services/cart/internal/service/agent_remove.go) 和 [order 回执](../../../services/order/internal/service/agent_checkout.go)。

### P1 回归与证据

- Go 1.27.3 使用共享缓存，以 `-p 1 -parallel 1 -count=1` 串行跑专项。隔离测试使用 MySQL 8.4、Redis 8.2 和回环 Kitex/HTTP。首轮 22 个顶层用例通过。收窄写入密钥的进程挂载范围并增加类型路由断言后，第二轮 21 个用例通过，既有 SSE 回归在 `StartRun` 的 3 秒 RPC 期限内未完成。保留 [首轮日志](../../../eval/verification/2026-11-18-go-buyer-agent-p1/first/targeted.log) 和 [失败日志](../../../eval/verification/2026-11-18-go-buyer-agent-p1/final/targeted.log)。
- 最终源码串行复测 22 个顶层用例全部通过。覆盖通用密钥被拒绝、受保护 RPC 接收专用密钥、确定失败与重放、结算取消后的持久回执、跨批次轮转和回执按类型查询。cart、order、Agent 命令包编译通过。核对 24 项源码指纹一致。Harness 影响检查为 `harness_changed=false`。未执行 Compose 部署或真实支付验证，生产效果未知。详见 [最终复测](../../../eval/verification/2026-11-18-go-buyer-agent-p1/retest/targeted.log)、[源码指纹](../../../eval/verification/2026-11-18-go-buyer-agent-p1/retest/source.sha256) 和 [Harness 影响检查](../../../eval/verification/2026-11-18-go-buyer-agent-p1/retest/harness-impact.log)。
