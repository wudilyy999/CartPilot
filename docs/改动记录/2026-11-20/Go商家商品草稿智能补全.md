# 商家商品草稿智能补全

2026-11-20（Asia/Shanghai）。在经营分析交付 `61368d2` 之后，`9564e52` 接入商家网关、Go agent 和模型流，`6e19e59` 接入 ProductEditor 的逐字段采纳、限时轮询与错误展示。

## 接口、权限与状态

- `POST /agent/product-drafts` 接收编辑中的标题、类目、副标题、详情、属性，以及可选商品 ID。对于已有商品，网关用当前店铺调用商品域读取编辑资料；请求提供的空字符串也能覆盖原值。类目名称和可建议的属性取正式类目模板。
- POST、`GET /agent/product-drafts/:id` 均以当前商家员工身份重新验证 `products.edit` 和 `assistant.use`。Agent 的对应 RPC 要求商家网关凭据，且 principal 必须为有 `product.write` 的商家用户；任务按店铺和员工共同归属。其他店铺或员工即使拿到任务 ID 也得到 404。
- 一次生成使用同一个 Idempotency-Key。任务 ID 按身份和请求号派生，Redis 原子占位，重复请求读取同一任务，内容不同返回 409。记录保留 24 小时。模型调用独立于短 HTTP 创建请求；网关处理上限 3 秒，模型任务 30 秒、输出上限 1000 token，前端一次生成和轮询总计 38 秒。进程中断时，超时任务读出失败；迟到的执行者不能覆盖已确定的终态。
- Agent 通过当前商家聊天 `merchant_chat` 的 Go llm-gateway 流式客户端调用已配置的供应商与配额。请求只携带本商品字段、类目模板和编辑说明，不携带会话令牌或工具。服务器严格解析单个 JSON 对象，最多八条建议，拒绝未知字段、重复建议、工具调用、截断或越界结果。可采纳字段为标题、副标题、详情、模板属性；理由引用提交的商品原文，属性值须有该引文支持且符合选项。内容质量仍需员工核对。
- ProductEditor 区分运行中、成功、失败和读取超时。建议先展示差异，点击一条或全部采纳后只更新本地表单；持久化仍由员工点击原有保存或提交审核操作完成。模型服务不可用和结构校验失败均有可见反馈。切换商品、类目或离开编辑器会取消原轮询。

关键源码为 `gateways/merchant-gateway/product_drafts.go`、`services/agent/product_drafts.go`、`services/agent/cmd/main.go`、`api/idl/agent.thrift` 和 `web/apps/merchant/src/components/ProductEditor.tsx`。

## 启用与回滚

先合并 IDL 源，再生成 Go 绑定。经营分析另有三条 IDL，完整生成清单见[经营数据记录](Go商家经营数据与买家商品访问.md)。本功能使用 Kitex v0.16.3、thriftgo v0.4.5，生成结果与测试时的四个 Agent 文件指纹一致。[生成校验](../../../eval/verification/2026-11-20-merchant-draft/verify-gen.log)

```sh
PATH="$HOME/go/bin:$PATH" GOCACHE=/tmp/voyacart-gocache "$HOME/go/bin/kitex" -module github.com/Zesadv7/voyacart-agent -gen-path api/gen api/idl/agent.thrift
```

部署顺序为 agent、商家网关、商家前端。使用现有商家 agent 写入凭据和商家模型路由，复用 agent Redis，无数据库迁移。回滚前端及服务后，草稿任务键按 TTL 自行到期，已由商家保存的商品仍按商品域正常版本规则处理。

## 实际验收

- Go 全仓短测通过。针对性测试在本机临时原生 Redis 上运行，Kitex 使用回环 TCP。商家 HTTP 经真实 Go agent、模型流客户端读取受控 SSE 成功响应；未配置供应商的失败路径使用真实 llm-gateway HTTP handler。测试覆盖八个并发重放仅调用一次、参数冲突、跨店及跨员工读取、既有商品归属、权限收回、买家凭据被拒、原文与字段白名单、孤立任务超时和迟到写回。成功响应来自测试供应商夹具。[网关及领域证据](../../../eval/verification/2026-11-20-merchant-draft/redis-rpc-final.log) [全仓短测](../../../eval/verification/2026-11-20-merchant-draft/full-short-final.log)
- 商家与 mock-server 类型检查通过。商家前端 24 项组件用例通过，实际 ProductEditor 验证建议到达前后保持原表单值、点击采纳后填表、拒绝价格字段，以及整段交互中只有创建建议的 POST。首轮 JSDOM 缺少媒体查询和尺寸观察器，两次失败记录保留，补齐测试环境后复测通过。[逐字段验收](../../../eval/verification/2026-11-20-merchant-draft/web-adopt-final.log) [商家回归](../../../eval/verification/2026-11-20-merchant-draft/web-all.log) [类型检查](../../../eval/verification/2026-11-20-merchant-draft/web-final-types.log)
- 本轮使用短跑测试与本机临时 Redis，没有启动 MySQL 或重建业务环境。上一阶段两只测试容器按任务标签复核，剩余数量为 0。[资源复核](../../../eval/verification/2026-11-20-merchant-draft/prior-resource-check.log)

## Harness 基线、后测与缺口

新增草稿的结构化生成说明和输出预算。修改前固定原提交源码、模型配置和数据集，在排除环境文件的临时源码副本运行 `make eval-harness`。基线与最终后测均使用同一套件、相同网关配置指纹和 `qwen3-max` 评测配置。两次确定性契约各通过 1598 项。初次后测有两个共享熔断租约并发断言失败，原始报告已保留；相同源码单独复测通过。Go 功能源码及测试的独立版本指纹也已保存。[基线报告](../../../eval/verification/2026-11-20-merchant-draft/baseline/report.html) [初次后测](../../../eval/verification/2026-11-20-merchant-draft/candidate-timing/report.html) [最终后测](../../../eval/verification/2026-11-20-merchant-draft/candidate/report.html) [源码版本](../../../eval/verification/2026-11-20-merchant-draft/source-versions.json)

进程没有已授权的真实模型凭据，两次供应商请求账本均为零；完整冒烟与 verify 均未通过，compare 拒绝比较未完成的运行。实际供应商可用性、生成内容质量、生产耗时、真实 token 消耗和运营效果均未验收。实际部署使用该环境原有的 `merchant_chat` 配置。[后测命令输出](../../../eval/verification/2026-11-20-merchant-draft/candidate-recheck.log) [证据检查](../../../eval/verification/2026-11-20-merchant-draft/verify-candidate.log) [跨版本比较](../../../eval/verification/2026-11-20-merchant-draft/compare.log)
