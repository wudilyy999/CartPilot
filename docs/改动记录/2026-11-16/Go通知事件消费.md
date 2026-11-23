# Go 通知事件消费

## 需求与范围

买家与商家站内信此前只能由调用方直接发送，订单关键节点没有任何消息。本次让 notify 消费订单事件自动发信（docs/platform/10 §1：`vc_order` → notify）。售后、物流异常、库存预警与商家审核结果的消息尚未接入。

## 变更

- order 的 `order.paid` 载荷只增字段：`buyer_id`（字符串）、`pay_cents`、`orders[{order_no, shop_id}]`，与本事务内迁移为已支付的店铺单一致；原有 `trade_no` 不变，inventory 与 marketing 消费者不受影响。
- notify 新增 `HandleEvent`，`cmd` 接入消费组 `cg_notify`（订阅 `vc_order` 的 `paid || shipped`）：
  - `order.paid`：买家收到“支付成功”（多店铺交易链接到订单列表，单店铺链接到订单详情）；每个店铺收到“新订单待发货”，提示 48 小时发货承诺。商家收件人是店铺 ID，店铺员工共享。
  - `order.shipped`：买家收到“你的包裹已发出”。
  - 每位收件人以事件 ID 为幂等键调用 `Send`，消息重投或部分收件人写入后失败，重试不会重复发信。
  - 载荷不合法、缺少店铺单、未知事件、参数被拒或幂等冲突按永久失败写入新增的 `mq_dead_letter`（迁移 `0003_dead_letter`）；数据库错误等待重投。
- 文案与前端模拟数据一致，金额按分精确格式化。

关键源码：`services/notify/internal/service/events.go`、`services/notify/cmd/main.go`、`services/order/internal/service/service.go`（`markPaid`）。

## 验证

- notify 串行 race 全量通过，新增两条用例：同一支付事件处理 3 次只产生 1 条买家消息和每店 1 条商家消息、金额 ¥873.10 格式与链接正确；六类非法事件均带 `ErrPermanent` 且不发信（[记录](../../../eval/verification/2026-11-16-go-modules/notify-consumer.txt)）。
- order：`TestOutboxEvents` 断言 `order.paid` 新字段与交易单一致；支付、超时、关单相关用例复跑通过（[记录](../../../eval/verification/2026-11-16-go-modules/order-paid-payload.txt)）。首次复跑的过滤条件漏掉了被修改的 `TestOutboxEvents`，已补跑，同一文件保留两次输出。
- 未在 Compose 中验证真实投递；独立审阅尚未进行。

## 启用与回退

先执行 notify 的 `0003_dead_letter` 迁移，部署新版 order（只增字段）后再启动 notify 消费者；旧版 order 产生的 `order.paid` 缺少新字段，会被判为永久失败进入死信，可在新版 order 部署后按需重放。回退时停止 `cg_notify` 消费者即可，已发出的消息保留。

## 未完成

售后进度、物流异常、库存预警、商家审核结果、券到期等消息待接入；商家消息页的 `audit/platform` 类型目前没有生产者。
