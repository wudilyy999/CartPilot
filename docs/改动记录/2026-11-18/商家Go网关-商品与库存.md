# Go 商家网关：商品与库存

- 上接 `81ce6cd` 的店铺和运费模板接口。商品列表、编辑、草稿、送审、批量上下架与改价调用 product；列表库存以及库存查询、流水、调整和阈值均调用 inventory。网关从已验权上下文传店铺，商品保存另查模板实际归属；冻结店铺仍允许有对应角色的员工下架。
- 商品保存成功后先在 Redis 持久化已提交阶段，再同步规格库存和已有规格差额。超时后同请求号恢复库存阶段，不重复创建商品；库存流水业务号按员工、店铺和操作隔离。未收到 product 已提交响应的极端超时窗口仍不能根据请求号查到原商品；没有为商品新建增加领域幂等表。
- 商品导出、图片对象存储和文件头校验仍未接入。库存关键词搜索受 product 现有单次最多 500 个匹配规格限制。无部署和数据库改动；库存连接配置 `VC_INVENTORY_SERVICE_ADDR`（默认 `127.0.0.1:8891`）。
- 回归：`GOCACHE=/tmp/voyacart-gocache go test -count=1 -v ./gateways/merchant-gateway ./services/inventory/internal/service` 通过。HTTP 测试使用真实临时 Redis 和可控 RPC 超时；库存领域测试运行在独立容器上。[原始输出](../../../eval/verification/2026-11-18-merchant-gateway-catalog/go-test.log)、[源码指纹](../../../eval/verification/2026-11-18-merchant-gateway-catalog/source.txt)。未验证运行中的真实服务全链路。
