# Go 商家网关：登录、激活与店铺鉴权

- 基线：`d7ac996`；本记录所在提交为网关身份边界的首次实现。按商家登录页的四位图形验证码、`session.access_token` 与选店请求接线。
- 实现：Hertz HTTP 通过 Kitex 调用 merchant 登录、激活、员工和权限接口；验证码仅存带密钥的指纹且原子消费；Ed25519 令牌绑定店铺，退出吊销同一会话的所有店铺令牌，进入业务路由前按 merchant 当前角色及店铺状态重新授权。Redis 幂等记录按账号和店铺隔离，账号相关的幂等响应与验证码答案均不明文保存。
- 关键源码：[HTTP 与幂等](../../../gateways/merchant-gateway/http.go)、[账号与验证码](../../../gateways/merchant-gateway/auth.go)、[进程配置](../../../gateways/merchant-gateway/main.go)。
- 回归：`GOCACHE=/tmp/voyacart-gocache go test -count=1 -v ./gateways/merchant-gateway` 通过（Hertz + 独立真实 Redis，merchant RPC 为测试替身）。[原始输出](../../../eval/verification/2026-11-18-merchant-gateway-auth/go-test.log)、[源码指纹](../../../eval/verification/2026-11-18-merchant-gateway-auth/source.txt)。默认执行权限下 Docker 只读检查被套接字权限拒绝，获准后用独立临时容器跑通。
- 启停：`VC_HTTP_ADDR` 默认 `:8080`，`VC_PROBE_ADDR` 默认 `:8081`，探针 `/healthz`、`/readyz`（检查 Redis）。商家专用 `VC_MERCHANT_JWT_PRIVATE_FILE`、`VC_MERCHANT_JWT_PUBLIC_FILE`，`VC_MERCHANT_JWT_KID` 默认 `merchant-k1`；`VC_MERCHANT_GATEWAY_PII_KEY_FILE`、`VC_MERCHANT_GATEWAY_PII_MAC_KEY_FILE` 分别挂载 64 位十六进制密钥。配置 `VC_MERCHANT_SERVICE_ADDR`、`VC_REDIS_ADDRS`；可选 `VC_REDIS_PASSWORD_FILE`、`VC_REDIS_PREFIX`、`VC_TRUSTED_PROXY_CIDRS`。回滚可停止该进程，不改数据库与部署文件。
- 未完成：当前前端只消费访问令牌，未接入刷新令牌和 JWKS；私钥限定为商家网关专用，不能与买家或运营共用。未验证真实 merchant Kitex 至商家 MySQL 的端到端链路，未发布，生产效果未知。
