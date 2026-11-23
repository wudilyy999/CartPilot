# Go 交易运费与地址快照

普通结算和秒杀读取商家维护的运费模板。同一店铺、同一模板合并计算首续件或首续重，不同模板各自计费后相加。每个模板使用所属商品的券前金额判断包邮。旧精选商品欠缺模板时沿用满 99 元包邮、否则 8 元的规则。现有模板固定计费方式，商家可新建模板后替换商品引用。重量由 SKU 维护，按重量计费的商品须填写重量。

结算会话遇到无法配送的地址时保留换址入口，提交校验阻止落单。正式下单用同一份收货快照复算、校验配送范围并落单。Redis 保留带密钥的地址内容指纹和配送标记。秒杀遇到确认无法配送的订单，记录预约失败并进入名额回收链路。

- 源码 [结算](../../../services/order/internal/service/checkout.go)、[模板计算](../../../services/order/internal/service/freight.go)、[秒杀](../../../services/order/internal/service/flash.go)。
- 验证 [金额和地区测试](../../../eval/verification/2026-11-18-go-platform-compose/address-freight-race.txt)、[隔离环境试算到支付](../../../eval/verification/2026-11-18-go-platform-compose/buyer-compose-e2e-first.txt)。首轮地址复审发现 Redis 刻意省略地址详情，调整后用计划内指纹复核。
- 启用随网关、商品和订单同批发布。既有会话可重新加载报价，需要按新模板计费的商品应已保存有效模板。回滚请配套回滚对外入口，防止页面与交易金额规则混用。
- 代码版本 `76ccc90`、`5c9d377`、`94be7fd`。
