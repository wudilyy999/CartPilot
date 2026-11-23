# Go 商家网关：提现权威店铺状态

- 基线 `8497e68`（含 `5203b64` 版本投影、`4a39158` 原单核对）。商家 HTTP 提现对会话所绑定店铺调用 `Merchant.GetShop`；权威状态为 `active` 且员工有 `finance.withdraw`，才调用 `Settlement.Withdraw`。否则仅用原始领域请求号、店铺和金额核对原单，员工仍须有访问该店铺及读取财务的权限。
- 结算事务先锁本地店铺投影行，再核对原提现。相同请求及金额只应用一次；同键异金额返回 `PAYLOAD_MISMATCH`。没有原单时必须存在 `active` 投影；缺投影返回可重试的 `DEGRADED`，冻结返回 `SHOP_FROZEN`，其他非营业状态返回 `SHOP_NOT_ACTIVE`。原单核对不依赖投影状态。
- [网关](../../../gateways/merchant-gateway/finance.go)、[结算事务](../../../services/settlement/internal/service/service.go)、[结算原单核对](../../../services/settlement/internal/service/withdrawals.go)。
- 离线编译网关与结算入口成功；两处 `go test -short -count=1 -v` 成功，权威状态回归实际运行，涵盖检查顺序、过时快照、缺失、冻结、非营业、超时及正常核对。结算 MySQL 并发、金额和冻结回归在短测中跳过；原容器回归因 Docker VM 只读而终止（退出码 143），本轮未完成真实链路。见[短测日志](../../../eval/verification/2026-11-18-merchant-gateway-withdrawal-state/short.log)、[编译记录](../../../eval/verification/2026-11-18-merchant-gateway-withdrawal-state/build.log)、[源码指纹](../../../eval/verification/2026-11-18-merchant-gateway-withdrawal-state/source.txt)。
- 无新增配置、迁移和部署改动。历史店铺若缺版本投影，需先按商家权威快照补齐，期间可核对已存在提现。结算行锁只保证提现与本地投影更新的提交顺序；商家在权威查询后、结算写入前冻结且事件尚未投影时，仍可能有新单提交。跨库线性顺序需要两个服务共同参与的栅栏，当前未实现。
