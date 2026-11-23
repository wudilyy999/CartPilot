# Go 商家财务流水与结算单

2026-11-20（Asia/Shanghai），分支 `codex/close-payout`。本批从提现复修 `a1cf844` 开始，代码、测试与本记录在同一提交。此前的资金写入规则见[结算批次内核](../2026-11-18/Go结算批次内核.md)和[提现审核后模拟打款](Go提现审核后模拟打款.md)。

## 需求与实现

商家在「资金」页面按类型翻查本店流水、翻页查看结算单，并能从周期汇总核到各笔订单和完整下载文件。四个读取入口均要求 `finance.view`，店铺取自当前登录会话，列表、详情、下载查询都限定该店铺。[接口约定](../../platform/05-商家端接口.md) · [网关实现](../../../gateways/merchant-gateway/finance_statements.go)

- 流水从待结算、可提现和冻结账户的借贷分录读取，店内划转在两个账户分别显示转出、转入。先按账户计算每笔变动后余额，再按类型筛选。相同毫秒、同一分录的两侧也能按游标逐条续页。[结算读取实现](../../../services/settlement/internal/service/shop_finance.go)
- 结算单按窗口截止时间倒序分页，返回真实总数。待审核和已批准周期对应页面的「待审核」和「已结算」。空周期、已驳回周期及暂缓订单不进入应结账单。金额按窗口固化的订单净额、原入账实付、佣金及补贴冲回规则逐分还原。保留有无运费字段两种入账格式。[原入账及退款计算](../../../services/settlement/internal/service/aftersale.go)
- 明细按订单号续页，页面支持前后翻页。下载通过带登录令牌的同源地址读取所有订单，金额单位为分，返回 CSV 前核对明细行数。[商家资金页面](../../../web/apps/merchant/src/routes/_app/finance.tsx) · [结算 RPC 定义](../../../api/idl/settlement.thrift)

## 实际验收

- MySQL 8.4 实际生成和批准结算周期。两笔订单销售额 2000 分、佣金 160 分、退款 450 分、净补贴 150 分，应结 1540 分。批准后再退款 100 分，旧单汇总和明细均保留当期金额。列表总数及第二页、订单明细续页、暂缓订单、空周期、跨店隔离均已核对。逐条翻过 16 条流水，三个账户的变动后余额分别逆推至零。另运行原混合资金池实库回归及新旧运费载荷取整用例。[实库与网关原始日志](../../../eval/verification/2026-11-20/merchant-finance/targeted.log) · [实库断言](../../../services/settlement/internal/service/shop_finance_test.go)
- 商家 HTTP 路由测试使用真实 Redis 会话及签名令牌、结算 RPC 测试替身。四个入口未登录返回 401、缺权返回 403；显式传入其他店铺也只按会话店铺读取。越权详情和下载返回 404。101 行 CSV 跨两个明细页完整返回。[网关断言](../../../gateways/merchant-gateway/finance_statements_test.go)
- 商家页面验证刷新提现进度、流水续页、打开结算单、前后翻页及下载入口。首轮和预加载调整后的第一轮均有提现用例超过默认 5 秒，保留失败日志。放宽单次运行时限的复测通过，随后按默认时限单独复测，两项分别耗时 1.25 秒和 1.24 秒。商家端与模拟服务类型检查、结算和两端网关 Go 短测通过。[首轮](../../../eval/verification/2026-11-20/merchant-finance/web.log) · [首次复测](../../../eval/verification/2026-11-20/merchant-finance/web-verified.log) · [放宽时限复测](../../../eval/verification/2026-11-20/merchant-finance/web-final.log) · [默认时限最终复测](../../../eval/verification/2026-11-20/merchant-finance/web-default-final.log) · [类型检查](../../../eval/verification/2026-11-20/merchant-finance/types-final.log) · [Go 短测](../../../eval/verification/2026-11-20/merchant-finance/go-short.log)
- 定向实库测试使用隔离容器，Go 包按 `-p 1` 串行运行。结束后按本任务测试会话标识核对，容器、网络及卷均无残留。原始日志和源码指纹按仓库规则保留在本工作区。[资源复核](../../../eval/verification/2026-11-20/merchant-finance/docker-after.log) · [源码指纹](../../../eval/verification/2026-11-20/merchant-finance/source.sha256)

## 启用、回退与未决项

先升级结算服务，再升级商家网关及商家前端；沿用已有账户、分录、周期表和商家权限。回退按前端、网关、结算服务的顺序操作。本批无需迁移、回填或新增配置。

本轮分层验证了页面、网关与结算实库。部署后的浏览器到真实结算 RPC 全链路尚待联调。大店铺的历史流水查询和完整 CSV 导出的耗时、内存占用未压测。
