# Go 商家网关：入驻与店铺设置

- 基线：`d7ac996`，在账号与验权提交 `e288b64` 上扩展。入驻草稿、分步更新、版本冲突、提交和当前申请按登录员工处理；企业类型在 HTTP `company` 与 RPC `enterprise` 间转换。
- 接入真实类目、店铺资料、退货地址、员工邀请/角色/移除与运费模板。员工操作人来自令牌并交 merchant 事务内复核；列表不返回激活码。运费模板删除先确认本店归属，再在 product 排他锁下查引用并退役，成功后删除 merchant 记录。商品运营可读取模板；售后操作员可读取本店退货地址。
- 源码：[入驻](../../../gateways/merchant-gateway/onboarding.go)、[店铺设置](../../../gateways/merchant-gateway/shop.go)。接线用 `VC_PRODUCT_SERVICE_ADDR`（默认 `127.0.0.1:8890`），未改部署或数据库结构。
- 回归：`GOCACHE=/tmp/voyacart-gocache go test -count=1 -v ./gateways/merchant-gateway ./services/merchant/internal/service ./services/product/internal/service` 通过。[原始日志](../../../eval/verification/2026-11-18-merchant-gateway-shop/go-test.log)、[源码指纹](../../../eval/verification/2026-11-18-merchant-gateway-shop/source.txt)。HTTP 回归使用临时 Redis 并替代 RPC；领域回归用独立 MySQL/Redis 验证真实事务与冻结权限。未跑浏览器到领域的全链路；尚需接入真实资质图片上传与存在性校验才能完成前端入驻全流程。
