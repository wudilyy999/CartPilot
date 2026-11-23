# Go 商家资质与提现上下文

- 入驻资质使用商家库的私有文件。上传绑定账号、校验 5 MB 上限和图片格式。本人可查看自己的文件。有权限的运营人员只能凭申请与版本读取关联文件。元数据和内容一起写入，资质内容不进入审计日志。[资质服务](../../../services/merchant/internal/service/license.go)
- 提现表单固定提交资金页所见的员工及店铺。服务端拒绝与当前身份不一致的写入；同个浏览器标签重开弹窗可保留原申请号和金额。店铺冻结后只核对已有原单，权威状态查询与结算投影落库仍有跨服务并发窗口。[商家提现](../../../gateways/merchant-gateway/finance.go)
- 验证 [MySQL 资质权限](../../../eval/verification/2026-11-18-go-platform-compose/private-license-mysql.txt)、[商家实库竞态回归](../../../eval/verification/2026-11-18-go-platform-compose/merchant-race-retest.txt)、[三端类型检查](../../../eval/verification/2026-11-18-go-platform-compose/private-license-types.txt)。一期发现旧测试资质编号碰撞和超长，调整夹具后实库通过。
- 启用先应用 merchant 0006，再发布网关和页面。历史资质 URL 需按实际来源另行安全迁移，或者由商家重传。版本回退保留资质表及数据，若要恢复历史申请证据，应从已备份数据核对。商品和店铺图片上传及外部对象存储仍单独验收。
- 代码版本 `ddf6311`、`9242be3`。
