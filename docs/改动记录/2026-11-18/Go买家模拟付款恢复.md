# Go 买家模拟付款恢复

## 需求与计划

在 `e9b99cb` 的买家复审分支补 P1。创建请求响应丢失、回查发现支付单仍在 `paying` 时留在收银台。收银台和支付结果页允许已认证买家恢复同一张模拟支付单。验收要求核对买家、交易号、原支付单号、金额和支付状态，恢复不能新建支付单、发起确认回调或扣款。承接 [买家支付回调](Go买家个人中心评价资格与支付回调.md)。

## 实现

- `POST /trades/{trade_no}/payments` 新增与 `channel` 互斥的 `resume_payment_no`。复用交易归属校验后，只读取 payment 当前的原单。只有 `paying` 且交易、金额、支付单号相符才重签。缺单或已关闭返回业务错误，不进入创建分支。示例响应中的跳转是主线签名规范下的本站模拟支付页，凭证最多 5 分钟，并受交易付款截止时间约束。
- 状态回查在确认原单可恢复时返回 `resume_available`。收银台回查 `paying` 后保留原单并展示继续按钮，结果页也可恢复。点击只请求原支付单的凭证，浏览器校验同源、支付单路径及凭证字段后打开模拟确认页。
- 源码见 [网关](../../../gateways/buyer-gateway/trade.go)、[收银台](../../../web/apps/buyer/src/routes/pay.$tradeNo.tsx)、[结果页](../../../web/apps/buyer/src/routes/pay.result.tsx) 和 [恢复按钮](../../../web/apps/buyer/src/components/ResumePayment.tsx)。

## 回归与外部验收

- [Go 首轮](../../../eval/verification/2026-11-18-buyer-high-review/11-payment-go.txt) 发现 payment 返回查无原单时生成 getter 不能处理 nil。修复后 [Go 短测](../../../eval/verification/2026-11-18-buyer-high-review/12-go-final-short.txt) 通过。覆盖同源短链、签名绑定、过期时间、拒绝别人的交易、拒绝错误支付单和已关或缺失的原单，确认恢复不调用创建。订单与支付 RPC 使用测试替身。
- [前端回归](../../../eval/verification/2026-11-18-buyer-high-review/13-web-payment.txt) 的 25 个测试通过，覆盖 504 后收银台恢复、直接打开结果页恢复，以及拒绝不符合本交易原支付单的跳转。测试捕获 HTTP 请求与跳转目标。未运行真实浏览器和 paymock 的跨进程确认链路，未涉及真实支付通道。
- [主线临时索引试应用](../../../eval/verification/2026-11-18-buyer-high-review/17-pay-mainline-apply.txt) 成功，未改主线工作区。[最终源码指纹](../../../eval/verification/2026-11-18-buyer-high-review/source.sha256) 只保存在买家工作区。

## 启用、回滚与版本

- 前提是主线 `6109538` 已提供同源 paymock 与签名校验。网关继续使用 `VC_PAYMOCK_CONFIRM_KEY_FILE`，内容须与 paymock 侧相同。先更新网关再更新前端。旧前端仍可正常提交 `channel`。回滚时可先回退前端以撤下恢复按钮，再回退网关；原单和支付状态仍保留。
- `373e054` 只摘录主线已有的网关与签名依赖，用于原分支验证。已含 `6109538` 的主线只需应用恢复后端 `66f2886` 与前端 `5533f7f`。
