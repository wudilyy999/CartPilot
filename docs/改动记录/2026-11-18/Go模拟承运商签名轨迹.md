# Go 模拟承运商签名轨迹

## 需求与实现

依据平台 04 B-LOG-01、10 和 13，沿用发货事件建立的真实订单运单，把模拟承运商发送的签名轨迹写入 logistics，再按订单号读回。验收覆盖伪造、过期、重放与冲突，同一有效签收只写一条签收事件。

- 新增独立 carriermock。内网 `POST /internal/carriermock/tracking` 读取指定承运商、运单和一批已有发生时间的轨迹，对整批和签名时间做 Ed25519 签名，调用 logistics 的 Kitex `ReportEvents`。受理成功返回 204，未知运单返回 404，同一轨迹键的不同描述返回 409，网络失败可重发原批次。
- logistics 依承运商与运单号查找订单运单，验证签名和前后 5 分钟窗口。事务内写轨迹、运单状态与 outbox。精确重放不重复写入，同时间同事件码但内容变化时回滚该批次。乱序签收仍进入终态，保留最早签收时间；同时间异常可覆盖运输状态。运单创建仅重试 MySQL 明确回滚的死锁，其他错误原样上抛。
- 商家发货仍由现有 `order.shipped` 执行 `CreateShipment`。买家订单详情和物流接口继续使用 `GetByOrder`、`GetTracking`，商家详情继续读原承运商与运单绑定的轨迹。签名写入从既有读接口可见。

关键源码见 [承运商独立入口](../../../cmd/carriermock/main.go)、[签名及提交处理](../../../services/logistics/mockcarrier/handler.go)、[运单与轨迹状态机](../../../services/logistics/internal/service/service.go)和 [logistics IDL](../../../api/idl/logistics.thrift)。

## 主代理接入与回滚

- logistics 挂载 `VC_CARRIERMOCK_PUBLIC_FILE`，使用 Ed25519 PKIX 公钥 PEM。未配置时仍支持创建和查询运单，轨迹写入返回降级。
- Compose 中运行 `carriermock`，设置 `VC_CARRIERMOCK_ADDR=0.0.0.0:8100`、`VC_LOGISTICS_SERVICE_ADDR=logistics:8898`、`VC_CARRIERMOCK_PRIVATE_FILE`（对应 Ed25519 PKCS#8 私钥 PEM）、`VC_CARRIERMOCK_API_KEY_FILE`（至少 32 个可打印随机字符，避免空白字符）。可使用 `GET /readyz` 作进程健康探针。
- 注入路径 `POST /internal/carriermock/tracking` 只留内网，使用 `Authorization: Bearer <承运商密钥>`。其 JSON 包含 `carrier`、`waybill_no`、`events`。每条轨迹用 `event_time_ms`、`event_code`、`description`，时间为 UTC 毫秒。发送商家已发货并登记的承运商编码和原运单号，重试时保持事件时间、码和描述。买家继续走既有 `GET /api/buyer/v1/orders/{order_no}/tracking`，路由无额外代理要求。
- 停用时撤下模拟注入入口并移除 logistics 的模拟公钥配置，保留已落库的运单、轨迹、事件。无需新物流数据库迁移。旧的上报客户端需随服务更新。

## 验证与待接

基线 `3f3ba19`，代码提交 `dde622f`。按 Go 短测和串行隔离 MySQL 8.4 竞态测试核对。早期物流夹具缺少签名密钥字段，修正后通过。第二轮并发创建触发真实 InnoDB 1213，加入限定重试后复测通过。原始输出保留。[夹具编译失败](../../../eval/verification/2026-11-18-go-payment-logistics-close/01-short.log) · [并发运单失败](../../../eval/verification/2026-11-18-go-payment-logistics-close/06-final-mysql-race.log) · [最终 MySQL 竞态日志](../../../eval/verification/2026-11-18-go-payment-logistics-close/14-retest-module-mysql-race.log) · [全仓短测与静态检查](../../../eval/verification/2026-11-18-go-payment-logistics-close/13-retest-short-vet.log)

- 本机独立 carriermock 进程对真实 Kitex 接口上报，logistics 通过实际运单创建 RPC 登记合成订单号并在隔离 MySQL 持久化。测试通过 `GetByOrder` 和 `GetTracking` 读回该订单的两条轨迹，且只产生一条签收 outbox。还验证缺签、过期、篡改、未授权、重放和同键改内容。[首轮进程日志中的物流通过项](../../../eval/verification/2026-11-18-go-payment-logistics-close/08-process-mysql-race.log) · [最终进程执行](../../../eval/verification/2026-11-18-go-payment-logistics-close/11-final-process-mysql-race.log)
- 本轮由测试人员显式注入轨迹。自动订阅／生成轨迹、签收后自动确认、物流无更新检查、生产承运商配置和外部物流效果待接。完整商家发货、MQ、买家网关与浏览器组合验收由主代理完成，生产指标未知。

## 审阅修复 · 签收后自动确认

从 `0e8f7bd` 增量，代码提交 `3e805d6`。`cg_order` 订阅 `vc_logistics` 的 `delivered` 标签。订单服务核对发货记录的承运商和运单号，按首次签收事件中的实际时间加七天写入 `auto_confirm_at`。重放不会覆盖到期时间或售后顺延结果。

选主任务每小时按索引查到期的已发货订单，锁订单行后检查售后投影。投影无进行中售后时，再用订单买家和订单行向售后服务核对全部类型。存在进行中售后则顺延一小时，核对失败时保留到期记录。自动确认与买家手动确认共用同事务的状态日志和 `order.completed` 事件。

- **接线**　启用前执行订单自动确认索引迁移。本工作树验证的是 order 0017，主分支的 0017 已被助手提案回执使用，合入时把自动确认的 up/down 一并顺延到 0018。对既有订单如需补排期，可重放与原发货记录匹配的签收事件。没有历史签收事件的订单需另行核对。
- **回滚**　回退 order 进程后保留已有 `auto_confirm_at` 和完成事件。迁移 down 只移除自动确认索引。
- **本地验证**　启用竞态检测，串行使用隔离 MySQL 8.4 和 Redis。首轮把两家店的商品行数都假定为一行，订单专项因此报错。同轮既有发货测试和签名 HTTP→Kitex→物流库回归通过。修正夹具断言后，订单专项复测通过，覆盖不匹配运单拒绝、按原签收时间排期、售后投影和实时核对顺延、签收重放、并发确认与单次完成事件。[首轮原始日志](../../../eval/verification/2026-11-18-go-payment-logistics-recovery/02-order-logistics.log) · [订单专项复测](../../../eval/verification/2026-11-18-go-payment-logistics-recovery/03-order-retest.log)
- **关键源码**　[签收消费入口](../../../services/order/internal/service/events.go) · [自动确认](../../../services/order/internal/service/auto_receipt.go) · [订单进程接线](../../../services/order/cmd/main.go) · [索引迁移](../../../services/order/migrations/0018_auto_receipt.up.sql)
- **全仓回归**　使用 `/tmp/voyacart-gocache` 串行执行 Go 短测，通过。[短测日志](../../../eval/verification/2026-11-18-go-payment-logistics-recovery/04-short.log) · [源码指纹](../../../eval/verification/2026-11-18-go-payment-logistics-recovery/source.sha256)
- **外部链路与效果**　本轮用合成签收事件执行订单消费入口，未执行生产承运商、生产凭据、RocketMQ 组合部署或实际结算效果验收。
