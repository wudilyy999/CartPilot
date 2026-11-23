# Go 助手领券领域

## 需求与实现

基于指定商品券提交 `b28dfb4`。新增三个 marketing RPC，网关与 Agent 接线及 Compose 密钥挂载由主代理负责。

- `PreviewAgentClaim(PreviewAgentClaimReq{user_id,template_ids}) -> AgentClaimPreview{lines}`。一批 1–50 个不重复模板，按模板 ID 升序返回 `AgentClaimPreviewLine{template,mine,template_fingerprint}`，任一模板不存在、未开始、已结束、余量不足或已达限领则整批预览拒绝。
- `ExecuteAgentClaim(AgentClaimReq{ref,fingerprint,lines}) -> AgentClaimReceipt`。ref = `AgentClaimRef{user_id,proposal_id}`，lines = `AgentClaimLine{template_id,expected_mine,template_fingerprint}`。fingerprint 为已授权提案指纹（64 位十六进制）；模板指纹原样使用预览返回值。领域使用模板身份、输入（包含 scope、有效期与券规则）、活动状态生成模板 SHA-256 指纹；全局已领量变化单独核实余量，不使仍可领取的预览无故失效。
- `GetAgentClaimReceipt(AgentClaimRef) -> AgentClaimReceipt{status,coupon_ids?,fingerprint}`。状态为 executed / stale / not_found；executed 的 coupon_ids 与升序模板号一一对应，stale 无领取记录；not_found 的 fingerprint 为空。查不到已提交回执可能是首次执行尚未提交，同一提案/指纹/执行行重试安全。
- `services/marketing/migrations/0010_agent_claim_receipt.up.sql` 新增以 (user_id, proposal_id) 唯一的回执表。事务内先占唯一回执，再按升序获取模板行锁，核对整批模板指纹、可领取时间、余量、已领张数和限领，全部满足才发券；普通 Claim 与批量领取共用发放规则、模板行锁及发券入库逻辑。领券记录、模板计数和成功回执同一 MySQL 事务提交。任一事实失效时提交 stale 回执，无部分发券；数据库错误回滚整笔数据并返回错误。相同提案重放校验提案指纹和规范化执行行摘要。
- `services/marketing/cmd/main.go` 使用已有 `AGENT_EFFECTS_RPC_KEY` 与 TTHeader 方法密钥中间件保护三个 RPC；普通 Claim 接口及原领取幂等键保留。IDL 使用 Kitex v0.16.3 生成。

## 验证

- Go 1.27.3，`GOCACHE=/tmp/voyacart-gocache GOPROXY=off go test -short -count=1 -v ./services/marketing/... ./services/order/... ./gateways/buyer-gateway ./gateways/admin-gateway ./gateways/merchant-gateway ./pkg/rpc` 通过。[短测](../../../eval/verification/2026-11-19-agent-claim/go-short-final.log)；模板指纹事实变化测试及现有三种 RPC 密钥 TTHeader 测试通过，涉及 MySQL/Redis 的用例在 short 档跳过。
- 同路径 `go vet` 通过。[静态检查](../../../eval/verification/2026-11-19-agent-claim/go-vet.log)。
- 首轮实现脚本语法失误导致公共领取方法未生成，编译失败。[原始失败](../../../eval/verification/2026-11-19-agent-claim/go-short-first.log)。修复后全量相关短测复测通过。
- 实库测试入口 `GOCACHE=/tmp/voyacart-gocache go test -count=1 -v ./services/marketing/internal/service -run '^TestAgentClaim'`。覆盖整批成功、范围/规则/领取额度/发放状态变化的整批 stale、并发重复提案和最后一张券的竞争、第二张发券数据库故障时整批回滚及恢复后重试。按约定未启动 Docker，实库与真实助手链路尚未验收。原始证据与哈希在 `eval/verification/2026-11-19-agent-claim/`。

## 启用与回滚

应用 0010 迁移、配置已有 `VC_AGENT_EFFECTS_RPC_KEY_FILE`，再成组启用营销服务与主代理的网关/Agent 接线。营销启动要求该密钥存在。回滚须先停止助手领券入口并保留已提交的唯一提案回执，以免同提案重复发券；已发普通券、批量券及模板计数保留。无 .env、Compose 或公共测试基础设施变更。

关联版本：基于 b28dfb4 的本独立助手领券提交。

## 合入后的回执语义

主线 `2cb58f6`、`2001712`、`2d2a580`。0011 前滚新增 failed 终态。确认事务未提交时，独立持久化失败回执，仍以原提案唯一键裁决；未知提交结果继续只读查单，用户用新预览和新确认重新领取。[真实 MySQL 最终回归](../../../eval/verification/2026-11-19-agent-writes/coupon-domain-final.txt)及[三端助手领券](../../../eval/verification/2026-11-19-platform-close/three-sides-final.txt)通过。
