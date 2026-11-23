# Go 买家个人中心、评价资格与支付回调

## 需求与计划

按 [买家端接口](../../platform/04-买家端接口.md) 及买家前端调用，补齐本人资料、个人中心聚合、评价资格、内网模拟支付回调。继续使用既有服务；聚合失败项为空；订单与资料只能查本人；支付由原服务验签和幂等裁决。承接 [买家订单接线](../2026-11-17/Go买家订单与审阅修复.md) 和 [订单关单与支付裁决](Go订单关单与支付同步裁决.md)。

## 实现

- `GET /me/profile` 从账号服务读取当前买家资料并遮盖手机号。`GET /me/overview` 聚合各状态订单、活动售后、未使用券、收藏、足迹、未读通知和未过期待确认提案，待付款沿用按交易单合并；任何计数超时或失败只把对应字段置为空，资料失败返回错误。
- `GET /reviews/eligibility` 核对本人的订单行、订单已完成、15 天内、未评价。商品评价读接口继续使用现有服务。未接 `POST /reviews`：当前缺少评价落库、订单行已评价状态一致更新与内容审核，网关不能用普通写入代替。昵称编辑也无前端及账号 RPC 合同。
- `POST /internal/payments/notify/{channel}` 只在网关的内网监听注册，仅支持已有模拟系列。网关检查 JSON 的基础格式后转给 payment 服务，验签、时间窗口、金额、状态转换、回调去重由原服务处理。收银台和回调成功响应都明确标记模拟；不会实际扣款。

源码：[资料、聚合和评价资格](../../../gateways/buyer-gateway/overview.go)、[支付回调与渠道文案](../../../gateways/buyer-gateway/trade.go)、[支付服务](../../../services/payment/internal/service/service.go)。

## 回归、外部链路与未完成项

- [定向首轮](../../../eval/verification/2026-11-18-buyer-go-remaining/01-http-and-outbox.txt) 的网关测试替身修正后，[定向复测](../../../eval/verification/2026-11-18-buyer-go-remaining/02-http-and-outbox-retest.txt) 覆盖聚合失败字段为空、订单计数跨页、账号归属、评价截止及回调只在内网可见。网关回调测试使用 RPC 替身核对转发，payment 在隔离 MySQL 上用实际签名测试验证金额和幂等；[全量竞态回归](../../../eval/verification/2026-11-18-buyer-go-remaining/03-race-regression.txt)、[静态检查](../../../eval/verification/2026-11-18-buyer-go-remaining/04-static.txt) 通过。
- 未连接运行中的独立 paymock、真实支付机构或生产订单库，未验收从收银页到回调的跨进程链路。原始日志和 [源码指纹](../../../eval/verification/2026-11-18-buyer-go-remaining/source.sha256) 只留在本工作区。

## 启用、回滚与版本

- 模拟器回调目标可设为 `http://buyer-gateway:8083/internal/payments/notify/mockpay`；网关设 `VC_BUYER_INTERNAL_ADDR=:8083`。模拟器签名须与 payment 已有的 `VC_PAYMOCK_PUBLIC_FILE` 公钥匹配。内网回调没有发布到买家公网端口。回退网关前先停止向该地址发送回调，回退不会删除既有支付记录。
- 基线 `d7ac996`，本地实现 `2fbb74f`，未推送。

## Astra High 复审修复

- 基线 `e9b99cb`。保留订单归属、15 天窗口及未评价资格的查询。订单响应撤下评价操作，评价资格响应新增 `submission_available=false`。直接打开评价链接显示功能暂未开放，不显示提交表单。恢复写入仍需先实现可恢复幂等、正式内容审核与订单行状态更新。
- 变更提交 `e55733b`、`c99e3b1`，完成 [Go 短测](../../../eval/verification/2026-11-18-buyer-high-review/12-go-final-short.txt) 及 [前端回归](../../../eval/verification/2026-11-18-buyer-high-review/08-web-recovery-retest.txt)。Go 评价资格实库用例本轮随 Docker 跳过。本日另记 [模拟付款恢复](Go买家模拟付款恢复.md)。
