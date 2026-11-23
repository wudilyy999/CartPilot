# Go 商家助手的发货时限

商家需要看到本店 12 小时内到期和已经超时的待发货订单。订单域沿同一个付款时间计算 48 小时截止，最早到期优先。页面提示及经营助手用同一查询，卡片只带订单、商品和时限，不返回收货资料。列表和详情按已同步售后状态禁用发货，提交时订单服务仍会核对进行中的售后。

支付成功事件新增 `paid_at_ms`，与支付状态同事务保存。订单首次入账写入该时间；旧主题消息取支付事件信封的记录时间，已有订单不回填。超时关单同步查到已付款时使用支付服务返回的成功时间，同一支付号迟到重放不会改写。仅为新增可选事件字段，无数据库迁移，升级先上兼容的新订单消费者，再上支付生产者。回滚旧消费者会恢复以消费时间记录的旧行为。

[c99a210 后的 MySQL 排序](../../../eval/verification/2026-11-18-go-platform-compose/shipping-deadline-race.txt)核对临期和实际已到期数量及最急顺序。[网关首次断言](../../../eval/verification/2026-11-18-go-platform-compose/shipping-deadline-gateway-first.txt)把毫秒格式错写成整秒，[纠正后](../../../eval/verification/2026-11-18-go-platform-compose/shipping-deadline-gateway-retest.txt)通过店铺绑定、卡片字段及隐私检查。[支付生产者测试](../../../eval/verification/2026-11-18-go-platform-compose/authoritative-payment-time-race.txt)核对支付库与消息时间一致。该轮订单测试因临时库删除超时中断。[串行复测](../../../eval/verification/2026-11-18-go-platform-compose/authoritative-payment-time-retest.txt)通过新旧事件、原事件晚到、关单同步补记和商家发货临期排序。

实现版本 `c99a210`、`5ce524d`、`8f0ef5c`。跨服务投影存在延迟，页面可能晚于写入检查显示售后阻塞。外部承运商仍待接入验收。
