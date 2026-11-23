# Go 购物车与站内信网关

## 需求与变更

补齐买家购物车加购、改量、删除、勾选、清理失效和角标 HTTP 接口，使用原有会话鉴权与幂等中间件。

新增 product `GetSku` RPC，从商品、SKU 和店铺状态获取可售规格快照。购物车写入的用户 ID 来自登录会话，价格、店铺、标题和限购来自商品服务，不接受客户端指定。空 `sku_ids` 不能扩大成全选；店铺选择与商品选择互斥。

站内信（B-MSG-01/02）：`GET /messages?type=&cursor=` 与 `POST /messages/read`，与买家端页面已在用的模拟接口格式一致——列表每页 20 条，返回 `read` 布尔、RFC 3339 毫秒时间和全部未读数 `unread`；对外游标是内部消息 ID 的 base64url。已读必须二选一：`all=true`（可带 `type` 只读某一类）或 1–200 条 `ids`；空列表、同时传两者、按 ID 时附带类型均返回 400，不会触达通知服务。收件人始终取自会话。

通知服务同步调整：消息类型改为按收件端区分，买家 `trade/aftersale/promotion/assistant/system`，商家 `order/aftersale/audit/platform`，与两端消息页分类一致（原先的 `order/aftersale/stock/system` 与前端页面对不上）；`MarkReadReq` 新增可选 `type`，只在全部已读时生效。删除了尚未发布的 `/messages/unread-count`，角标计数由列表和后续个人中心聚合提供。

关键源码：`gateways/buyer-gateway/cart.go`、`gateways/buyer-gateway/messages.go`、`services/product/internal/service/sku.go`、`services/notify/internal/service/service.go`、`api/idl/product.thrift`、`api/idl/notify.thrift`。

## 验证

真实 Redis 会话下，购物车 HTTP 用例通过：伪造身份和价格无效、同键重试仅调用一次加购、超过限购被拒绝、空选择被拒绝、未登录读角标被拒绝。[原始记录](../../../eval/verification/2026-11-16-go-modules/cart-gateway.txt)。

商品规格快照（冻结店铺不可加购）：首次运行业务断言已通过，但测试结束清理测试缓存时连接被其他进程占用的端口，报 `can't parse map reply: "HTTP/1.1 400 Bad Request"`，判为失败（[失败记录](../../../eval/verification/2026-11-16-go-modules/sku-snapshot.txt)）；单独复跑通过（[复测](../../../eval/verification/2026-11-16-go-modules/sku-snapshot-rerun.txt)）。

站内信网关用例通过：伪造 `user_id` 无效、游标往返、`type=all` 不下传、六类非法已读请求均为 400 且不触达通知服务、全部已读传 nil、未登录 401（[记录](../../../eval/verification/2026-11-16-go-modules/buyer-gateway-messages.txt)）。通知服务真实 MySQL 全量用例通过，新增跨端类型拒绝与按类型全部已读用例；首次复跑时旧并发用例用 `order` 给商家与买家发同一载荷，因类型分端被拒，改用两端共有的 `aftersale` 后通过（[记录](../../../eval/verification/2026-11-16-go-modules/notify-types.txt)）。独立审阅尚未进行。

## 未完成

购物车页面的完整聚合读取仍需实时库存、营销试算和运费服务；本次没有用固定优惠或零运费伪装完整报价。订单、支付、售后等其余买家网关路由仍在待办清单。商家及运营网关尚未实现。
