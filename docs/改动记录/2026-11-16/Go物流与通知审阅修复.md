# Go 物流与通知审阅修复

## 范围与验收

本轮从 `ef4b1de` 开始，分支 `codex/logistics-notify`。仅修改两个服务、对应 Thrift/生成包与本记录；日期索引由 root 整合。目标是跨承运商同号隔离、串行化轨迹状态推进和同事务 outbox，以及收件人范围的通知幂等和已读边界。编译结果不代表功能或外部链路完成。

## 物流变更

- `api/idl/logistics.thrift`：查询、回报均必须提供 `carrier`。轨迹枚举限定 `picked/in_transit/out_for_delivery/delivered/exception`，整批最多 200 条，时间正数且最多容许未来 5 分钟；描述最多 500 个 Unicode 字符。
- `services/logistics/internal/service/service.go`：按 `(carrier, waybill_no)` 定位并在事务内锁定 shipment；轨迹按 `(shipment_id, event_time, event_code)` 去重，按时间排序处理，以 `last_event_time` 为严格递增水位。等于或早于水位的事件只补历史，不改当前状态；同批同毫秒的不同事件优先处理签收、异常，其余事件仍保留。`exception` 可由更新的运输/签收事件恢复，`delivered` 为终态，签收时间使用实际推进状态的签收事件时间。
- 创建按订单号幂等，承运商/运单不同报 `SHIPMENT_ORDER_CONFLICT`；同承运商运单已归属另一订单报 `WAYBILL_EXISTS`。
- 每条新轨迹与 outbox 同事务保存；完全重复不写入或重发。主题 `vc_logistics`，类型 `logistics.updated/delivered/exception`，数据含 `order_no/carrier/waybill_no/event_time_ms/event_code/status`。真正推进签收/异常状态时使用对应标签，历史补报、终态后的新轨迹使用 `updated`；真实事件时间在 `data.event_time_ms`，信封时间仍为写入时间。顺序键用唯一订单号隔离跨承运商同号；`cmd` 接入 `runtime.StartOutbox`。

## 通知变更

- `api/idl/notify.thrift`：`SendReq.idempotency_key` 为必填，长度 1–128 字符；标题 1–200、正文 1–2000、link 0–500 字符，类型仅 `order/aftersale/stock/system`。
- 唯一键 `(user_type,user_id,idempotency_key)` 加 SHA-256 载荷指纹，单条原子 INSERT 保证并发去重。同键同载荷返回原 message ID，异载荷返回 `IDEMPOTENCY_KEY_REUSED`。缺省 link 与空 link 规范化为相同的持久值；幂等键按大小写/重音/尾部空格精确区分。
- `List/UnreadCount/MarkRead` 均校验收件人类型与正数 ID；列表最多 50 条，过滤类型白名单、正数游标。`MarkRead` 的 nil 表示全读，非 nil 空列表不操作，最多 200 个正数消息 ID。保留收件人隔离条件；新增无类型过滤的 `(user_type,user_id,id)` 索引。

## 迁移、启用与回滚

- 物流 `0002_shipment_events` 在业务改表前检查每条旧轨迹是否恰好匹配一个 shipment；模糊或孤立轨迹触发具名约束 `legacy_tracking_requires_exactly_one_shipment` 并停止，禁止自动猜承运商。需停旧写者、备份、人工依原始承运商事实修复后重试。成功后绑定 shipment_id，回填最大事件时间，已有签收记录的 delivered_at 回填为最早实际签收事件时间。DDL 非事务性，中途异常必须检查实际结构后人工恢复，不能盲目重跑。
- 物流 `0003_outbox` 建立公共 writer/dispatcher 所需表。回滚顺序 0003→0002→0001；0002 down 在数据无法安全回到旧单号模型时拒绝回滚。删除 outbox 前必须处理/备份待投递记录。
- 通知 `0002_idempotency` 为历史消息保留 NULL 键/指纹，不伪造历史请求身份；旧消息仍可正常列表/已读。先迁移再切换要求新字段的调用方与服务，禁止继续运行无幂等旧写者。down 会丢失已保存的幂等身份，回滚前须备份，不能把随后升级视为保留了重放去重。

## 当前验证与失败

- 已通过：`GOCACHE=/tmp/voyacart-gocache go build ./...`；`go vet ./services/logistics/... ./services/notify/...`；`go test -p 1 -race -short ./services/logistics/... ./services/notify/...`（容器用例被显式跳过，只证明编译与不依赖 DB 的断言）。
- 首次未提权 DB 命令被 Docker socket 权限拒绝，没有启动容器。提权后的物流 `go test -p 1 -race -count=1 -v ./services/logistics/internal/service` 在 MySQL 8.4.13 初始化就绪前约 74 秒超时；全部数据库断言未运行，不能记作业务失败或通过。原日志保留 `/tmp/voyacart-logistics-race-1.log`，本次专属 MySQL `7c2ee05ce7f1`，testcontainers 会话 `afab87544b44e3550f527f6a024d02acf2ad76d9c6407bcdbc58a1a2a110b544`。未停删其他容器。
- 可供独立只读审阅的代码提交：物流 `4ac295c`（主线 `6566e8f`），通知 `0eb1c27`（主线 `43bf655`）。子分支另有一次短模式 race 通过，日志 `/tmp/voyacart-logistics-notify-short.log`。
- 公共测试库就绪等待修复（`c334a76`）后，主线一次只跑一组复测：物流 `go test -race -p 1 -count=1 -v ./services/logistics/...` 9 个用例全部通过（[记录](../../../eval/verification/2026-11-16-go-modules/logistics-race-serial.txt)）；通知在消息类型分端调整后全量通过（[记录](../../../eval/verification/2026-11-16-go-modules/notify-types.txt)，见 [Go 购物车与站内信网关](Go购物车网关.md)）。测试覆盖跨承运商同号、并发创建冲突、64 路轨迹回报/32 条唯一事件、乱序/终态/异常恢复、整批校验/未来时间/200 条上限、outbox 故障回滚、旧轨迹归属拒绝与上下迁移；通知覆盖 32 路同载荷/异载荷发送、指纹冲突、身份隔离、nil/空列表的实际 Thrift 编解码与已读语义、200 ID/50 条列表及字符长度、旧消息迁移。

## 未完成

独立只读审阅待完成。通知事件订阅由 root 实现；本轮不包含真实 RocketMQ 端到端投递、外部承运商回调/签名接入、前端网关验收、月分区与 180 天清理，不能据此宣称通知/物流全部平台功能完成。
