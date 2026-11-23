# Go 运营主库订单核对

运营按完整订单号查询主库，检索和详情无需补录买家 ID。旧请求仍可携带买家 ID，并须与订单实际买家一致。按单号绑定物理分片，可读取买家已隐藏的订单。运营 HTTP 需要 `order:view`，订单服务检查专用运营密钥后才进入查询。

[订单领域](../../../services/order/internal/service/shop_orders.go)复用商品、实付、佣金、运费、退款和发货记录，返回前清除姓名、地址和备注，只提供脱敏手机号。[运营网关](../../../gateways/admin-gateway/domain.go)保留分页响应，精确单号没有命中时返回空列表。前端兼容尚未查询到的地区及售后明细，展示已知售后状态。

[Go 短竞态回归](../../../eval/verification/2026-11-18-go-platform-compose/ops-exact-order-short.txt)及[前端类型检查](../../../eval/verification/2026-11-18-go-platform-compose/ops-orders-web-types.txt)通过。主库回归包含订单隐藏后仍可核对、错误买家匹配失败及脱敏返回。手机号索引、跨店条件检索和生产查询延迟待验收。

启用时在订单服务和运营网关挂载订单域专用的 `VC_ORDER_LOOKUP_RPC_KEY_FILE`。升级时停止旧调用并切换两项服务及对应 Compose 配置。无数据库迁移。前端识别旧版 `order_platform_search` 与新版 `order_index` 两种降级标记，只提供可用的完整单号筛选。迁移前遗留的明文收货快照需要单独核对与补迁。现有复核使用合成快照验证了该兼容缺口，存量是否存在此类记录未知。

关联 `7e9f0b8`。
