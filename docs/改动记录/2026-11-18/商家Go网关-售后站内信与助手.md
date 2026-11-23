# Go 商家网关：售后、站内信与助手接口

- 上接 `3f4b910`。售后列表、详情、同意、拒绝与确认收货调用 aftersale；退货地址按当前店铺取快照。站内信读取与标记已读调用 notify，以店铺为商家收件人。助手会话、运行、SSE、提案、主动提示与自动化列表调用 agent；员工、店铺和权限来自会话，SSE 续读重新查授权。
- 源码：[售后](../../../gateways/merchant-gateway/aftersales.go)、[站内信](../../../gateways/merchant-gateway/messages.go)、[助手](../../../gateways/merchant-gateway/agent.go)。地址配置 `VC_ORDER_SERVICE_ADDR`、`VC_AFTERSALE_SERVICE_ADDR`、`VC_NOTIFY_SERVICE_ADDR`、`VC_AGENT_SERVICE_ADDR`；`VC_AGENT_MODEL_LABEL` 可配置部署实际模型显示名。无部署改动。
- 回归：`GOCACHE=/tmp/voyacart-gocache go test -count=1 -v ./gateways/merchant-gateway` 通过；`GOCACHE=/tmp/voyacart-gocache go build -o /dev/null ./gateways/merchant-gateway` 通过。[原始输出](../../../eval/verification/2026-11-18-merchant-gateway-apps/go-test.log)、[源码指纹](../../../eval/verification/2026-11-18-merchant-gateway-apps/source.txt)。已有 HTTP 回归覆盖身份、入驻、模板与商品库存边界；新应用接口未跑真实 Kitex 服务及浏览器验收，助手仅做 HTTP 与现有 RPC 对接，未更改模型、提示词或工具定义。
- 缺口：商家订单视图、发货事务与收件资料审计没有商家领域 RPC；售后拒绝凭证与前端和现有 RPC 都未约定。店铺通知 SSE 缺 Redis 店铺事件发布端。助手工具执行依赖已有内网商务适配和委托，未接入商家工具端点；商品补全、售后建议未接入。现有商家权限没有自动化写权限，自动审批拒绝从 `assistant.use` 派生该权限；本提交仅开放自动化读取。
