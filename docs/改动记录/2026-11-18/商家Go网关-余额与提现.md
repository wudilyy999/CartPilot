# Go 商家网关：余额与提现原请求核对

- 上接 `161bc20`。读取 settlement 的三个余额与店铺提现记录；提现使用身份、店铺、操作隔离后的领域业务号，同请求核对精确到原金额及原提现单。Redis 仍显示处理中时只读该原请求；店铺冻结后允许读取已受理的原请求，禁止创建新请求。结算领域再次检查冻结、余额，且同业务号金额不符时拒绝。没有改店铺事件、状态投影或迁移。
- 新 RPC 是 `GetWithdrawalByRequest` 与 `ListShopWithdrawals`；本地 Kitex 0.16.3 和 thriftgo 0.4.5 在临时目录生成并核对。初次用 `go run` 运行生成器因工具依赖不在项目 go.sum 未运行；改用本机同版本工具，工程依赖文件无变更。
- 配置 `VC_SETTLEMENT_SERVICE_ADDR`（默认 `127.0.0.1:8897`）。同时更新 settlement 和网关二进制才能启用新增 RPC；回滚需停止旧网关的提现入口并回退二进制，无数据迁移。
- 回归：`GOCACHE=/tmp/voyacart-gocache go test -count=1 -v ./gateways/merchant-gateway ./services/settlement/internal/service` 通过；真实临时 MySQL 验证原单与更新一笔区分、跨店和同键异额拦截。[原始输出](../../../eval/verification/2026-11-18-merchant-gateway-finance/go-test.log)、[源码指纹](../../../eval/verification/2026-11-18-merchant-gateway-finance/source.txt)。
- 未完成：账单流水、结算单及下载，银行卡、结算日程、运营审核与实际打款均未接入；现有已冻结待处理状态映射为前端的待审核，不承诺到账。未跑真实银行或三端联调，生产效果未知。
