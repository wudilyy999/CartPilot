# Go 智能体与模型网关（2026-11-16）

## 需求与范围

按 docs/platform/07（智能体设计）、04 §12（B-AG-01..12）、05（M-AG-01/02/05/06/07）、06 §9（A-AI-01/02 读侧）、09 §13（agent_db）、10（cg_agent_trigger）实现 Go 版智能体服务 `services/agent` 与模型网关 `services/llm-gateway`，数据结构对齐前端 `web/packages/contracts` 与模拟网关 `web/mock-server/src/store/{agent,insight}.ts`。

开发分支 `codex/go-agent`，基于主线 `6f6ad7c`（worktree `voyacart-worktrees/go-agent`）。本分支只写 `services/agent`、`services/llm-gateway`、`api/idl/{agent,llm}.thrift`、`api/gen/{agent,llm}` 与本记录；网关内部入口、网关路由、部署编排和日期索引由 root 维护，本记录第“网关内部入口契约”节给出 root 需要实现的接口。

核心边界（全部由代码与测试约束，不依赖提示词）：

- 价格、库存、券、运费、可退金额、物流只来自平台正式工具；每个工具结果、卡片和预览都必须带来源与核对时间，超过 5 分钟或比当前时间晚 1 分钟以上即拒收。
- 写操作只生成改动预览。用户在自己的会话里确认后，平台以预览 ID 为幂等键执行；确认时核对版本、有效期与内容指纹，事实变化标记 stale 并列出差异；结果未知保持 executing，后台只用同一幂等键查单收敛，绝不再次执行。
- 智能体不能下单、支付、退款、发货、提现；委托身份（act=agent）不能确认预览、不能改托管任务、不能删记忆、不能提交反馈。
- 身份只来自网关传入的已鉴权主体（Kitex `Principal`、SSE `X-Principal`）与委托令牌；请求 JSON 里的身份一律不信任。

## 具体变更

### 1. 接手的半成品（`57e443c`）

上一位子 agent 留下、已编译但未经数据库测试的初版：运行准入与租约、事件 outbox → Redis Stream、工具 Schema 校验、预览与确认、HTTP 窄端口、OpenAI 兼容提供方与配额账本。原样提交作为基线。

### 2. 真实库集成测试与修复（`efdfba9`）

新增 14 个用 testkit 真实 MySQL/Redis 的集成测试（假平台端口与脚本化模型见 `helpers_test.go`），覆盖：同会话唯一活动运行与并发争抢、幂等键、每用户两个活动运行、全局队列上限；运行租约与 fence（旧 worker 失去租约后写入全部拒绝，扫描把失联运行标为 interrupted、不重放模型）；事件从 MySQL outbox 投递到 Redis Stream 的去重与 `Last-Event-ID` 续传、SSE 转发；用户取消传到在途模型请求；工具权限与 Schema 校验、循环保护、过期事实与错配卡片拒收；模型协议异常；跨用户与跨店铺一律 404；预览只生成不执行、确认只执行一次且使用用户会话凭据、拒绝/过期/篡改不调用执行、stale、结果未知只查单。

测试暴露并修复的问题：

- 迁移把 MySQL 保留字 `usage`、`lines` 用作列名，建表报 1064；改为 `run_usage`、`preview_lines`。
- `run.started` 事件缺 `type` 字段。
- 会话详情没有带回工具活动、卡片、预览最新状态、运行状态与 `active_run_id`，前端无法恢复会话；补 `Messages` 与 `ActiveRun`。
- 确认接口原先要求前端回传内容指纹；改为服务端按落库的 payload 与快照重算核对，前端只提交看到的版本。
- 领域执行结果在系统边界校验：executed 必须带 `result.message`，stale 必须带非空 `diff` 字符串数组，与前端 `Proposal` 一致；不合规时报错且保持 executing 等下次查单。

### 3. 页面内助手提示 B-AG-12 与 M-AG-07（`0683c9c`）

`insights.go` 按 `web/mock-server/src/store/insight.ts` 的规则实现，不调用模型、不产生写操作，所有数字取自平台读工具，本服务只做组合与校验：

- 商品页：同一二级分类在售商品不少于 2 件时提示价位（中位价取排序后第 n/2 个）与评分排名（比它高的件数 + 1 的占比，整数向上取整）；价位在 0.5–2 倍之间的同类先有实拍图、再按评分取两件，交给 `compare_products` 生成对比表。
- 购物车：只看已勾选商品。先按顺序试算领取每张能用上的券，再为差一点满减的店铺挑一件最便宜的凑单品；每一步“多省”是相邻两次平台试算的差值，合计等于前后对比。对话里的 `plan_cart_savings` 与页面提示是同一实现，卡片数字一致。
- 订单页：已付款看发货等待时长，已发货看物流 48 小时停滞，已完成找第一件仍可申请售后的商品并展示平台算出的可退金额上限。
- 商家：工作台按发货时限、售后处理时限、补货、周转慢四类汇总，其他页面各取本类；每类要求对应查看权限，没有权限不调用也不返回，平台没有命中项（不返回卡片）时不提示。
- 平台不可用（5xx 或非业务错误）统一为 503 `DEGRADED`，页面据此隐藏提示；4xx 业务错误（如商品已下架 404）原样返回。
- 买家返回 `{insight: AgentInsight|null}`，商家返回 `{items: AgentInsight[]}`。

### 4. 托管任务（`9a585ac`）

- 迁移 `0002_automation`：`agent_run.run_trigger`，`agent_automation`、`automation_watch`（事件扇出索引）、`automation_trigger`（每次核对结论）、`automation_check`（待核对，可延迟到期）、`mq_dead_letter`。
- 买家：`propose_automation` 生成降价提醒（`price_drop`，目标到手价须低于当前到手价，最多提醒 3 次）、到货提醒（`restock`，1 次）、物流跟进（`logistics_follow`，物流异常或 48 小时无更新，最多 5 次）的预览；用户确认后在本服务事务内按预览 ID 幂等创建（`uk_proposal`）。确认后进程中断时由 `ReconcileProposals` 补完。
- 商家（M-AG-06）：库存预警（可售低于阈值 1–9999 件）、差评提醒（评分不高于 1–3 星）、售后即将超时提醒（距截止不足 1–47 小时），可在助手页直接新建，同一幂等键重放返回原任务，内容不同返回 `IDEMPOTENCY_KEY_REUSED`。
- B-AG-08..10：列表只返回本人任务并附最近 20 条触发记录；暂停/恢复（已完成的不能改，409）；删除连同索引、待核对与触发记录一起删除。每个主体最多 50 个任务。
- `cg_agent_trigger` 只做本地扇出：事件 → `automation_watch` 找候选任务 → 写 `automation_check`；trigger 角色到期后以任务主人的委托身份查询正式工具、由代码判断规则，再写 `automation_trigger` 并投递站内信。物流跟进在创建时与每次核对后安排 24 小时后的定时检查，用来发现“48 小时无更新”。
- 去重与限频：同一事件对同一任务只处理一次（主键 `(automation_id,event_id)`）；同一对象（规格、订单、评价、售后单）24 小时冷却；每个主体每天最多 20 条提醒；达到次数上限自动完成。
- 失败处理：委托身份 401/403 时暂停任务并写明原因；其他 4xx 记为“平台核对未通过”；5xx 按 2^n 分钟退避，最多 5 次后记为本次未核对；核对租约 60 秒，进程中断后到期重来。字段缺失或未订阅的事件返回包装 `mq.ErrPermanent` 的错误，进入本服务 `mq_dead_letter`。
- 物流异常提醒会在原会话排一次后台运行（`run_trigger=automation`），让助手查询原因；对话正忙或队列已满时照常提醒，请用户打开对话再问。
- 站内信经 `HTTPNotifier` 投递，幂等键 `agent-automation:<任务ID>:<事件ID>`；投递失败保留，下一轮补发，不重复核对。

### 5. 长期偏好、地址摘要与反馈（`e4d12bb`）

- 迁移 `0003_memory`：`agent_memory`、`agent_feedback`。
- `remember_preference` 必须带用户本轮原话 `quote`，代码核对原话逐字出现在本轮用户消息里，否则拒绝；同内容去重；每人最多 50 条，满了提示先删除。`forget_preference` 只能删本人的。`recall_preferences` 查看列表。
- 最近 10 条偏好作为不可信数据注入上下文；商家没有记忆工具，也不注入买家偏好。
- “我的 › 助手记忆”：`ListMemories`、`DeleteMemory`（软删除，委托身份不能删）。
- `list_addresses` 在系统边界投影为 `{address_id, region, is_default, summary}`；上游多给的收件人、手机号、详细地址不会写入工具记录或交给模型；缺 `id` 或 `region` 时返回 `TOOL_RESULT_INVALID`。
- B-AG-11 `SubmitFeedback`：只能对本人会话里的助手回复点赞或点踩，重复提交以最后一次为准；点踩按 `idx_rating_time` 进入评测候选池。

### 6. 模型网关路由与可靠性（`6c8a5a6`）

- 场景路由：`buyer_chat`、`merchant_chat` 各自配置主模型、备用模型、首包超时、单次最大输出与每主体日 token 配额；agent 按 `<角色>_chat` 传场景。
- 配额：先按请求上限预占，结束后按提供方 usage 结算；日配额键为 `{llm}:day:<日期>:<场景>:<主体>`；全局每分钟 token 预算跨实例共享。
- 限流：每个模型按 RPM 令牌桶（`pkg/ratelimit`），超限直接走备用。
- 熔断：Redis Lua 实现连续失败计数、打开、半开；半开一次失败立即重新打开，一次成功关闭。
- 有限重试：只在没收到任何内容、且提供方返回 429 或 5xx 时，切备用模型，没有备用时对同一模型重试一次，最多两次；400 不重试、不计熔断、退回预占。
- 首包超时：返回 504 `LLM_TIMEOUT`，视为消费未知，保留预占并计入熔断；已输出内容后中断同样不重试。
- 没有任何可用模型（未配置密钥、全部熔断或被拒）返回 503 `LLM_UNAVAILABLE`，不返回伪造回答；超配额返回 429 `LLM_QUOTA_EXCEEDED`。
- 计量：迁移 `0002_routing` 给 `llm_call` 加 `scene`、`provider`、`attempts` 与索引；`Metering(from,to)` 按日、场景、提供方、模型汇总调用数、成功/失败/未知/拒绝、token、成本与平均延迟，区间不超过 31 天。`Routes()` 返回各场景主备模型、超时、日配额与主模型熔断状态，供运营端 A-AI-02 读侧。
- HTTP 错误体统一为 `errs.Error` JSON，Client 解析后原样返回给 agent。

### 7. 进程装配（`f747030`）

agent 按 `VC_AGENT_ROLES` 装配，可在同一进程或分开部署：

| 角色 | 内容 |
| --- | --- |
| server | Kitex（`AgentService`）、SSE HTTP（`GET /internal/runs/{id}/events`）、每 5 秒 `ReconcileProposals` |
| worker | `VC_AGENT_WORKERS` 个消费协程从 Redis 消费组领取运行；每 5 秒 `Recover`（过期租约标 interrupted）与 `Requeue`（10 秒未领取的排队运行重新投递） |
| trigger | `StartConsumer("cg_agent_trigger")`；每秒 `RunChecks`（含补发站内信） |
| 所有角色 | 每 200ms 把事件 outbox 发布到 Redis Stream |

停机顺序（`lifecycle` 逆序）：摘除就绪 → 停 SSE（先取消处理器上下文，网关凭 `Last-Event-ID` 重连其他实例）与 Kitex → 停消费者与 worker（在途运行以 interrupted 收尾，队列消息仍被确认，见 `streams.go` 改用 `context.WithoutCancel` 做 `XAck/XDel`）→ 停后台循环 → 释放 idgen 租约 → 关 etcd、Redis、MySQL。

llm-gateway 停机顺序：停 HTTP 流与 Kitex → 关 Redis → 关 MySQL（在途流结束时还要写账本）。

### 8. 措辞（`331de86`）

系统提示与工具说明统一用“确认”，提示版本升为 `go-core-2026-11-16-v2`。

## 关键源码

- 运行时：`services/agent/runtime.go`（模型循环、预算、循环保护）、`store.go`（会话、准入、租约、fence、恢复）、`streams.go`（outbox、Redis Stream、worker）、`tools.go`（工具清单、Schema、执行）、`proposals.go`（预览、确认、查单收敛）、`types.go`。
- 电商融合：`insights.go`、`automations.go`、`triggers.go`、`memory.go`。
- 端口与接口：`ports_http.go`（`HTTPCommerce`、`HTTPDelegator`、`HTTPNotifier`）、`rpc.go`、`http.go`、`cmd/main.go`、`api/idl/agent.thrift`。
- 迁移：`services/agent/migrations/0001_init`、`0002_automation`、`0003_memory`。
- 模型网关：`services/llm-gateway/gateway.go`、`provider.go`、`http.go`、`rpc.go`、`cmd/main.go`、`migrations/0001_init`、`0002_routing`、`api/idl/llm.thrift`。
- 测试：`services/agent/{runs,proposals,insights,automations,memory}_test.go`、`helpers_test.go`，`services/llm-gateway/gateway_test.go`。

## 验证

均为回归测试：真实 MySQL 8.4 与 Redis 8.2（testkit 容器），平台端口与模型提供方为测试替身（`fakeCommerce`、脚本化模型、httptest 提供方）。数据库测试一次只跑一个包。命令：

```
GOCACHE=/tmp/voyacart-gocache go test -p 1 -race -count=1 -v ./services/agent/...
GOCACHE=/tmp/voyacart-gocache go test -p 1 -race -count=1 -v ./services/llm-gateway/...
```

当前代码（`331de86`）的最终结果：

- agent 全包 26 个测试全部通过（[24](../../../eval/verification/2026-11-16-go-agent/24-final-agent-after-wording.txt)）。
- llm-gateway 10 个顶层测试（含子测试共 14 个）全部通过（[23](../../../eval/verification/2026-11-16-go-agent/23-final-llm-gateway.txt)，`331de86` 未改动 llm-gateway）。
- `go vet` 与 `go build`（两个服务与两份生成代码）在 `331de86` 上退出码均为 0（[25](../../../eval/verification/2026-11-16-go-agent/25-final-vet-build.txt)）。之前的 [21](../../../eval/verification/2026-11-16-go-agent/21-final-vet.txt) 是空文件、没有记下退出码，不作为证据，以 25 为准。
- 配置检查：两个 cmd 缺少必填项、未知角色、场景引用未声明模型、模型缺 `BASE_URL` 时都以 exit=1 退出并一次列出全部错误（[16](../../../eval/verification/2026-11-16-go-agent/16-cmd-config-checks.txt)）。

失败与复测（原始日志保留）：

| 证据 | 结果 | 原因与处理 |
| --- | --- | --- |
| [01](../../../eval/verification/2026-11-16-go-agent/01-llm-gateway-初测.txt) | 通过 | 接手代码的 llm-gateway 初测 |
| [02](../../../eval/verification/2026-11-16-go-agent/02-agent-集成测试-首轮.txt) | 14 个全部失败 | 迁移保留字列名，建表 1064；改列名后 [03](../../../eval/verification/2026-11-16-go-agent/03-agent-集成测试-第二轮.txt)、[04](../../../eval/verification/2026-11-16-go-agent/04-agent-集成测试-详细.txt) 通过 |
| [05](../../../eval/verification/2026-11-16-go-agent/05-agent-页面提示-首轮.txt) | 2 个失败 | 购物车测试在 `insights_test.go:192` 断言失败（日志显示卡片已落库）；商家测试构造的卡片 JSON 不完整（`unexpected end of JSON input`），被判为 `TOOL_CARD_INVALID`。当时判断两处都是测试缺陷，修正测试后 [06](../../../eval/verification/2026-11-16-go-agent/06-agent-页面提示-复测.txt) 通过 |
| [07](../../../eval/verification/2026-11-16-go-agent/07-agent-托管任务-首轮.txt) | 通过（未带 -v） | 只有 ok 一行，随后带 -v 重跑 |
| [08](../../../eval/verification/2026-11-16-go-agent/08-agent-托管任务-详细.txt) | 2 个失败 | `automation_check.next_at` 用进程时钟写入、用数据库时钟领取，时钟差导致漏领；改为统一用 `UTC_TIMESTAMP`。[09-1](../../../eval/verification/2026-11-16-go-agent/09-agent-托管任务-时钟修复后-1.txt)、[09-2](../../../eval/verification/2026-11-16-go-agent/09-agent-托管任务-时钟修复后-2.txt) 连续两次通过，[10](../../../eval/verification/2026-11-16-go-agent/10-agent-全包-托管任务后.txt) 全包通过 |
| [11](../../../eval/verification/2026-11-16-go-agent/11-memory-first.txt)、[12](../../../eval/verification/2026-11-16-go-agent/12-agent-full-after-memory.txt) | 通过 | 记忆测试与全包 26 个 |
| [13](../../../eval/verification/2026-11-16-go-agent/13-llm-gateway-routing-first.txt) | 1 个失败 | `TestGatewayFallbackAndRetry` 的期望写错（400 时预占已退回，计入应为 15 而不是 30）；另外慢上游测试耗时 5.1 秒，原因是测试服务端不读请求体、感知不到客户端断开。两处修测试后 [14](../../../eval/verification/2026-11-16-go-agent/14-llm-gateway-routing-retest.txt) 通过（0.29 秒） |
| [15](../../../eval/verification/2026-11-16-go-agent/15-agent-full-after-scene.txt) | 通过 | 加 `scene` 后 agent 全包 |
| [17](../../../eval/verification/2026-11-16-go-agent/17-agent-worker-after-ack.txt)、[18](../../../eval/verification/2026-11-16-go-agent/18-agent-worker-shutdown.txt) | 通过 | worker 停机：运行标 interrupted，队列无未确认消息 |
| [22](../../../eval/verification/2026-11-16-go-agent/22-final-agent.txt) | 通过 | 措辞修改前的 agent 全包 |

真实外部链路验证与效果验收均未进行：这些测试不证明真实模型、真实网关内部入口或 RocketMQ 链路可用，见“未完成”。

### Harness 影响检查

本次只改 Go 服务，按仓库约定检查是否落入 Python Harness 评测范围。系统 Python 缺依赖，第一次失败：

```
$ python3 -m scripts.eval.harness impact --files <下列 28 个 Go 文件>
ModuleNotFoundError: No module named 'agentscope'
exit=1
```

（[19](../../../eval/verification/2026-11-16-go-agent/19-harness-impact.txt)）改用锁定依赖重跑（[20](../../../eval/verification/2026-11-16-go-agent/20-harness-impact-uv.txt)）：

```
$ uv run --frozen python -m scripts.eval.harness impact --files services/agent/automations.go services/agent/automations_test.go services/agent/cmd/main.go services/agent/helpers_test.go services/agent/http.go services/agent/insights.go services/agent/insights_test.go services/agent/memory.go services/agent/memory_test.go services/agent/migrate.go services/agent/ports_http.go services/agent/proposals.go services/agent/proposals_test.go services/agent/rpc.go services/agent/runs_test.go services/agent/runtime.go services/agent/store.go services/agent/streams.go services/agent/tools.go services/agent/triggers.go services/agent/types.go services/llm-gateway/cmd/main.go services/llm-gateway/gateway.go services/llm-gateway/gateway_test.go services/llm-gateway/http.go services/llm-gateway/migrate.go services/llm-gateway/provider.go services/llm-gateway/rpc.go
{
  "harness_changed": false,
  "files": [],
  "required": [],
  "release": "参数、策略或模型调整上线前需 release --require-benefit"
}
exit=0
```

结论：这些 Go 文件不在 Python Harness 范围内，`make eval-harness` 未运行。这只说明 Python Harness 的门禁不适用，不代表 Go 智能体做过真实模型评测。`uv` 在 worktree 根目录创建了被 git 忽略的 `.venv`。

## 网关内部入口契约（root 实现）

agent 通过 `HTTPCommerce`、`HTTPDelegator`、`HTTPNotifier` 访问网关内部入口（`VC_AGENT_COMMERCE_URL`、`VC_AGENT_DELEGATION_URL`、`VC_AGENT_NOTIFY_URL`，后两个默认同前者）。

通用约定：

- 所有请求为 `POST`、`Content-Type: application/json`，带 `X-Internal-Authorization: Bearer <内部密钥>`（与 `VC_AGENT_INTERNAL_KEY_FILE` 同一份）。需要用户或委托身份的入口另带 `Authorization: Bearer <用户会话凭据或委托令牌>`。
- 网关必须自己验证 `Authorization` 并按其中身份与当前权限执行；请求体里的 `authority.principal` 只用于核对一致性，不能当作身份来源。
- 非 200 响应必须是 `errs.Error` JSON `{code, message, details?, retryable}`，`code` 必填；否则 agent 记为 502 `TOOL_UPSTREAM_INVALID`。4xx 视为业务结论（例如 404 商品下架、403 权限不足），5xx 视为平台暂时不可用（页面提示降级、托管核对退避）。
- 成功响应体最多 512KB，只能有一个 JSON 值；工具 `data` 最多 256KB。
- 事实（工具结果、卡片、预览）必须带 `source` 与 `verified_at`（RFC3339），超过 5 分钟或比当前时间晚 1 分钟以上即被拒收（`TOOL_FACTS_INVALID`）。
- 所有 ID 用字符串。

### POST /internal/agent-tools/{name}

平台只读工具。请求 `{"authority":{"principal":Principal,"run_id":"..."},"args":{...}}`，响应 `{"data":{...},"source":"...","verified_at":"...","card":{...}?,"products":[...]?}`。

- 对话中调用时 `Authorization` 是委托令牌，`principal.act=agent`；页面提示（B-AG-12、M-AG-07）调用时是用户会话凭据，`act=user`，`run_id` 为空；托管核对时是委托令牌，`run_id=automation:<任务ID>`。
- 网关按工具名校验所需权限（buyer：`product.read`、`cart.read`、`coupon.read`、`order.read`、`aftersale.read`、`address.read`；merchant：`product.read`、`data.read`、`order.read`、`aftersale.read`、`inventory.read`），并只返回本人或本店数据。
- 卡片 `kind` 必须与工具一致：`compare_products`→`compare`、`get_tracking`→`tracking`、`check_aftersale_eligibility`→`aftersale_quote`、`list_low_stock`→`restock`、`list_slow_movers`→`slow_movers`、`list_shipping_deadlines`→`ship_deadline`、`list_aftersale_deadlines`→`aftersale_deadline`；卡片自身也要带 `source`、`verified_at`。只有 `search_products`、`get_product` 可以返回 `products`。

买家工具 `data` 约定（agent 依赖的字段）：

| 工具 | args | data |
| --- | --- | --- |
| `get_product` | `{spu_id}` | `{spu_id, shop_id, title, image, status, category, min_price_cents, rating, review_count, has_photo, skus:[{sku_id, spec_label, available}]}` |
| `list_similar_products` | `{spu_id}` | `{items:[同 get_product]}`（同一二级分类在售） |
| `compare_products` | `{spu_ids}`（2–4） | 任意；返回 `compare` 卡片 |
| `view_cart` | `{}` | `{items:[{sku_id, spu_id, shop_id, price_cents, quantity, selected}]}` |
| `quote_price` | `{items:[{sku_id,quantity}], coupon_ids?, template_ids?}` | `{price:{items_cents, shop_discount_cents, platform_discount_cents, shipping_cents, payable_cents}}`；`template_ids` 表示假设领取，不锁券、不占库存 |
| `list_coupons` | `{shop_ids?, spu_id?}` | `{owned:[...], claimable:[{template_id, title, issuer, shop_id, shop_name, threshold_cents}]}` |
| `find_add_on_items` | `{shop_id, min_price_cents, exclude_spu_ids?}` | `{items:[{sku_id, spu_id, title, spec_label, image, price_cents}]}`，有货、按价格升序 |
| `get_order` | `{order_no}` | `{order_no, status(paid/shipped/completed/…), shop_name, paid_at, items:[{order_item_id, title, image}]}` |
| `get_tracking` | `{order_no}` | 任意；返回 `tracking` 卡片 `{carrier, waybill_no, status, quiet_hours, events:[{description,…}]}` |
| `check_aftersale_eligibility` | `{order_item_id}` | 任意；返回 `aftersale_quote` 卡片 `{item:{title}, max_refund_cents, types, deadline}`，有进行中售后或已退完时 `types` 为空 |
| `list_addresses` | `{}` | `{items:[{id, region, is_default, …}]}`；agent 只保留 `address_id/region/is_default/summary` |
| `search_products`、`get_reviews`、`list_orders` | 见 `tools.go` Schema | 原样交给模型 |

商家工具 `data` 约定：

| 工具 | data |
| --- | --- |
| `list_shipping_deadlines` | `{overdue}`；有命中时返回 `ship_deadline` 卡片 `{total, items:[{order_no, deadline}]}` |
| `list_aftersale_deadlines` | `{}`；有命中时返回 `aftersale_deadline` 卡片 `{total, items:[…, deadline, on_expire]}` |
| `list_low_stock` | `{sold_out}`；有命中时返回 `restock` 卡片 `{total, items}` |
| `list_slow_movers` | `{stock_value_cents}`；有命中时返回 `slow_movers` 卡片 `{total, items}` |
| `get_inventory` | `{sku_id, title, spec_label, available}` |
| `get_shop_product` | `{spu_id, title}` |
| `get_aftersale` | `{as_no, title, waiting_merchant, merchant_deadline}` |
| `list_shop_products`、`get_shop_metrics`、`list_shop_orders` | 原样交给模型 |

四个规则工具没有命中项时不返回卡片，agent 据此不提示。

### POST /internal/agent-previews/{kind}

`kind` 取 `cart_changes`、`checkout`、`coupon_claims`、`aftersale`（买家）、`price_changes`、`inventory_adjustments`（商家）。`Authorization` 为委托令牌，网关校验对应写权限（`cart.write`、`checkout.write`、`coupon.write`、`aftersale.write`、`product.write`、`inventory.write`）。只做 dry-run，不得改任何数据。

请求 `{"authority":{...},"args":{...}}`（args 即工具参数，已去掉 `rationale`）。响应 `{"payload":{...},"snapshot":{...},"title":"...","lines":[ProposalLine],"effect":"...","source":"...","verified_at":"..."}`。`payload` 是确认后要执行的内容，`snapshot` 是执行时要核对的事实快照；agent 用 `kind`、`payload`、`snapshot` 计算内容指纹。`lines` 与前端 `ProposalLine` 一致。

### POST /internal/agent-executions/{kind}

只接受 `act=user`，`Authorization` 必须是用户会话凭据（委托令牌必须拒绝）。请求：

```
{"authority":{...},"execution":{"idempotency_key":"<预览ID>","kind":"...","payload":{...},"snapshot":{...},"snapshot_fingerprint":"..."}}
```

领域服务必须在同一事务内：按 `(主体, idempotency_key)` 记幂等账本 → 用 `snapshot` 核对当前事实 → 执行。同一键重放返回第一次的结果。响应 `{"status":"executed|stale|failed|processing","result":{"message":"...","link":"..."}?,"diff":["..."]?}`：executed 必须带 `result.message`；stale 必须带非空 `diff`（面向用户的差异文案）。超时或 5xx 时 agent 保持 executing，不会再次调用本入口。

### POST /internal/agent-executions/by-request

只读查单，不带 `Authorization`。请求 `{"owner":"<role>:<id>:<shop_id>","idempotency_key":"<预览ID>"}`，响应同上，另允许 `not_found`（尚未收到执行请求）；`processing`、`not_found` 时 agent 下一轮继续查，绝不改为再次执行。

### POST /internal/agent-delegations

签发委托令牌，不带 `Authorization`。请求 `{"principal":Principal,"run_id":"...","ttl_seconds":N}`，响应 `{"token":"..."}`（为空时 agent 报 `DELEGATION_INVALID`）。网关必须按用户当前权限重新签发（scope 取当前权限与 `principal.scopes` 的交集），令牌内 `act=agent`，只能用于只读工具与预览入口。对话运行 ttl = 运行墙钟 + 30 秒（买家 120 秒、商家 210 秒）；托管核对 `run_id=automation:<任务ID>`，ttl 120 秒。用户已无权限时返回 401/403，agent 会暂停对应托管任务。

### POST /internal/agent-notifications

转发到 `notify.Send`，不带 `Authorization`。请求 `{"user_type":"buyer|merchant","user_id":"...","type":"assistant|platform|aftersale","title":"...","body":"...","link":"...","idempotency_key":"agent-automation:<任务ID>:<事件ID>"}`，响应 `{"id":"..."}`。按 `(user_type,user_id,idempotency_key)` 幂等。类型：买家提醒为 `assistant`；库存预警、差评提醒为 `platform`；售后即将超时为 `aftersale`。

### cg_agent_trigger 事件 data

| 主题 / 标签 | 事件 | data 必填字段 |
| --- | --- | --- |
| `vc_product` / `price_changed` | `product.price_changed` | `spu_id` |
| `vc_coupon` / `template_activated` | `coupon.template_activated` | `template_id`、`issuer`（platform/shop）、店铺券带 `shop_id` |
| `vc_stock` / `low \|\| restocked` | `stock.restocked`、`stock.low` | `sku_id`；`stock.low` 另需 `shop_id` |
| `vc_logistics` / `updated \|\| delivered \|\| exception` | `logistics.updated`、`logistics.delivered`、`logistics.exception` | `order_no`；`updated` 另需 `event_time_ms` |
| `vc_order` / `completed \|\| closed` | `order.completed`、`order.closed` | `order_no` |
| `vc_review` / `created` | `review.created` | `review_id`、`spu_id`、`shop_id`、`rating`（1–5） |
| `vc_aftersale` / `opened` | `aftersale.opened` | `as_no`、`shop_id`、`merchant_deadline`（RFC3339） |

字段缺失或事件未订阅时消息进入 agent 库 `mq_dead_letter`。注意 10 §1 的 `vc_logistics` 分区键是 `waybill_no`，但托管任务按订单号匹配，物流事件 data 必须带 `order_no`。

### 网关 /agent 路由转发（root 实现）

- 买家与商家网关在 `/agent` 下按 04 §12、05 转发到 Kitex `AgentService`，`Principal` 由网关从已鉴权会话填写；确认预览与页面提示需把用户会话凭据放入 `user_credential`。
- SSE：网关转发到 agent `GET /internal/runs/{id}/events`，带 `Authorization: Bearer <内部密钥>`、`X-Principal: <Principal JSON>`（网关覆盖写入）、`Last-Event-ID`。
- 删除托管任务与记忆返回 `{"deleted":true}`，网关转为 204；反馈返回 `{"accepted":true}`。

## llm-gateway 内部接口

- HTTP（`VC_LLM_HTTP_ADDR`，`Authorization: Bearer <内部密钥>`）：`POST /stream`（请求 `{call_id, run_id, subject, scene, messages, tools?, max_tokens}`，SSE 返回 OpenAI 兼容分片，以 `[DONE]` 结束；未开始输出前出错返回 `errs.Error` JSON）、`GET /status`（204 可用 / 503 `LLM_UNAVAILABLE`）、`GET /routes`（`{items:[{scene, primary, fallback, timeout_ms, daily_quota_tokens, breaker, available}]}`）、`GET /metering?from=&to=`（RFC3339，`{items:[{date, scene, provider, model, calls, succeeded, failed, outcome_unknown, rejected, input_tokens, output_tokens, cached_tokens, cost_micros, avg_latency_ms}]}`）。
- Kitex（`VC_LLM_ADDR`）：`Generate`、`Status`、`Routes`、`Metering`。运营网关 A-AI-01/02 的读侧调用 `Routes`、`Metering`。

## 启用与回滚

配置（统一 `VC_` 前缀，`*_FILE` 指向密钥文件）：

| 服务 | 必填 | 可选（默认值） |
| --- | --- | --- |
| agent | `MYSQL_DSN`、`REDIS_ADDR`、`AGENT_INTERNAL_KEY_FILE`、`AGENT_COMMERCE_URL` | `AGENT_ROLES=server,worker,trigger`、`AGENT_DELEGATION_URL` 与 `AGENT_NOTIFY_URL`（同 `AGENT_COMMERCE_URL`）、`LLM_GATEWAY_URL=http://127.0.0.1:8016`、`REDIS_PASSWORD_FILE`、`KEY_PREFIX=vc:`、`ETCD_ENDPOINTS=127.0.0.1:2379`、`AGENT_ADDR=127.0.0.1:9015`、`AGENT_HTTP_ADDR=127.0.0.1:8015`、`PROBE_ADDR=:8082`、`AGENT_WORKERS=4`、`AGENT_QUEUE_LIMIT=200`、`MQ_ENDPOINT=127.0.0.1:8081`、`MQ_TLS=false`、`MIGRATE_ONLY=false` |
| llm-gateway | `MYSQL_DSN`、`REDIS_ADDR`、`AGENT_INTERNAL_KEY_FILE`；每个声明的模型需 `LLM_MODEL_<M>_PROVIDER`、`LLM_MODEL_<M>_BASE_URL` | `LLM_MODELS`（空）、`LLM_MODEL_<M>_{ID=标签, API_KEY_FILE, RPM=60, INPUT/OUTPUT/CACHED_MICROS_PER_MILLION=0}`、`LLM_SCENES=buyer_chat,merchant_chat`、`LLM_ROUTE_<S>_{PRIMARY, FALLBACK, TIMEOUT, MAX_OUTPUT=4096, DAILY_TOKENS}`（买家 30s/200000，商家 45s/600000）、`LLM_MINUTE_TOKENS=2000000`、`LLM_BREAKER_FAILURES=5`、`LLM_BREAKER_WINDOW=1m`、`LLM_BREAKER_OPEN=30s`、`REDIS_PASSWORD_FILE`、`KEY_PREFIX=vc:`、`LLM_ADDR=127.0.0.1:9016`、`LLM_HTTP_ADDR=127.0.0.1:8016`、`PROBE_ADDR=:8082`、`MIGRATE_ONLY` |

没有模型或模型未配置密钥时 llm-gateway 照常启动，`/status` 返回 503，对话运行以 `LLM_UNAVAILABLE` 失败；页面提示与托管任务的规则核对、站内提醒不依赖模型，仍可工作（物流异常时排的后台运行除外）。同机部署两个服务时须把其中一个的 `PROBE_ADDR` 改掉。

启用：空库用 `VC_MIGRATE_ONLY=true` 执行全部 up 迁移。迁移文件含多条语句，此时 `VC_MYSQL_DSN` 须带 `multiStatements=true`（testkit 同样设置），这一路径只在测试中经 testkit 走过，未用 cmd 实际执行（`MigrateFresh` 只用于空库，已有库重复执行会失败，需要迁移工具按序号增量执行 0002、0003）；然后先启 llm-gateway，再启 agent；最后由网关挂出 `/agent` 路由并发布事件。

回滚：先停 agent 的 trigger 角色（消费者），确认 `mq_dead_letter` 中没有待处理消息，再按序号倒序执行 down 迁移。`0003_memory` 的 down 会删除全部偏好与反馈；`0002_automation` 的 down 会删除全部托管任务、触发记录与死信；llm-gateway `0002_routing` 的 down 会删除计量的场景、提供方与尝试次数列。仍有 executing 状态的预览时不要回滚 agent，先等 `ReconcileProposals` 收敛。

## 未完成

- 真实链路未验证：没有接入真实模型，没有真实网关内部入口与 RocketMQ 端到端运行；现有测试是真实 MySQL/Redis 加测试替身。真实模型回答质量、延迟与成本未知。
- 前端已调用、Go 侧没有对应接口：`GET /agent/status`（可由网关组合 llm-gateway `/status` 与功能开关）、`DELETE /agent/conversations/{id}`（04 §12 未列，前端模拟网关有）。
- 10 §4 的“预览过期每分钟扫描”未做：过期只在用户确认时判定并返回 expired；待确认列表里可能出现已过有效期但仍为 pending 的预览（前端会显示有效期）。
- agent：会话滚动摘要（07 §8.1）未做；偏好只取最近 10 条，未做 ES 向量相关性召回；降价提醒触发时“可选生成加购预览”未做；A-AI-03 托管任务总开关未做；商家 `list_reviews`、`propose_product_patches` 工具与 M-AG-03/04 未做；只读工具仍串行执行。
- llm-gateway：A-AI-02 的 PUT（动态修改路由）未做，路由只读环境变量；按场景配置温度、mockllm 提供方、Responses API 适配、嵌入与嵌入缓存未做；全局降级状态没有推送给前端。
- A-AI-01 只提供模型调用计量，运行量、成功率、预览生成数与确认率、托管触发数等 agent 侧指标未汇总。
- 独立审阅未进行。

## 关联提交

分支 `codex/go-agent`，基于 `6f6ad7c`，未推送：

| 提交 | 内容 |
| --- | --- |
| `57e443c` | 接手的半成品（未经数据库测试） |
| `efdfba9` | 运行准入、租约 fence、事件续传、取消、工具权限与预览确认的真实库集成测试及修复 |
| `0683c9c` | 买家页面提示 B-AG-12 与商家提示 M-AG-07 |
| `9a585ac` | 托管任务与 cg_agent_trigger |
| `e4d12bb` | 长期偏好、地址摘要、反馈 B-AG-11 |
| `6c8a5a6` | llm-gateway 场景路由、配额、限流、熔断、有限重试、首包超时、计量 |
| `f747030` | agent 进程角色装配与停机顺序 |
| `331de86` | 提示与工具说明措辞 |

本记录随后单独提交。日期索引 `docs/改动记录/README.md` 与 `docs/改动记录/2026-11-16/README.md` 由 root 更新。
