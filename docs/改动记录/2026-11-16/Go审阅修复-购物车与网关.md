# Go 审阅修复：购物车、买家网关与物流签收

前次记录：[Go 购物车与站内信网关](Go购物车网关.md)、[Go 物流与通知审阅修复](Go物流与通知审阅修复.md)。本记录处理这两部分的代码审阅问题，基于 `a73abd2`，分支 `codex/go-cart-fix`，未推送。

## 需求

- P0：`PATCH /cart/items/:id` 把缺省数量或 0 当作删除，导致前端发 `{selected}`、`{sku_id}` 时误删整行。
- P1：购物车写接口返回 204，与前端契约不符（加购应返回 201 `{count, quantity, notice?}`，其余写操作返回完整购物车视图）；缺少 `GET /cart` 聚合；失效行从未标记，所以 `ClearInvalid` 实际不生效。
- P1：下游超时被当作 500 并释放幂等键；cart 锁等待 5 秒，长于 3 秒 RPC 超时；部分客户端没有设 RPC 超时，服务端也不按期限取消处理。
- P1：cart 持锁连接之外又借一个连接开事务，连接池小时会死锁；设置相同数量时影响 0 行，被误报为不存在。
- P1：物流晚于最后一条轨迹到达的签收只写入轨迹历史，运单一直停在运输中。
- P1（补充）：cart、product、user 进程停机顺序为先关存储、后停 Kitex。
- P2：GetSku 店铺、图片、限购口径；锁超时可重试且不缓存；释放锁与缓存失效的错误不能吞；Redis 故障时角标回源；错误体带 `request_id`；非法 `shop_id` 提示；站内信空链接；`{all:true, ids:[]}`；可信代理。

## 具体变更（实现）

| 提交 | 内容 |
|---|---|
| `8df00ad` | PATCH 字段全部改为可选：`{}`、`quantity<1` 返回 400；只给 `selected` 时调用 `Select`；给 `sku_id` 时调用新增的 `cart.ChangeSku`（同一事务删除旧行并合并到新行，沿用旧行勾选，数量沿用或用给定值，并截断到限购）；只给 `quantity` 时调用 `SetQuantity`。`cart.SetQuantity` 拒绝 ≤0，删除只能走 `Remove`。 |
| `0f42074` | 新增 `GET /cart`：cart 提供行和勾选，product `GetSku` 逐行提供标题、图片、当前价、规格和店铺（errgroup 并发上限 8），inventory `GetStock` 提供可售数，`GetShop` 提供店铺信息。结果按店铺分组，只合计勾选的有效行，并给出 `price_changed_cents`。下架行标为 `off_shelf`，无库存行标为 `out_of_stock`，进入失效区并通过新增的 `cart.SetValidity` 回写 `valid`（恢复可售时回写 1）。`cart.Add` 返回最终数量、件数和是否截断。网关加购按 `min(限购, 可售)` 截断并返回 201 与 notice；无库存返回 422 `INVENTORY_INSUFFICIENT`，下架返回 422 `ITEM_UNAVAILABLE`，不再返回 `PURCHASE_LIMIT`。改量、换规格、删除、勾选、清空失效都返回完整视图。`GetSku` 改为取 `spu.shop_id`，图片走 `imageURL`，限购取 `[1,10]`，与商品详情一致。修正了非法 `shop_id` 的提示文案。 |
| `ec4d654` | `fail` 把 kitex 超时和 `context.DeadlineExceeded` 映射为 504 `OUTCOME_UNKNOWN`，错误体带 `request_id`，日志带请求上下文。504 时保留“处理中”记录，同键重试返回 409；带 `retryable` 的错误不缓存。下游客户端统一 3 秒 `WithRPCTimeout`，并通过 TTHeader 传递期限。cart `GET_LOCK` 等待改为 1 秒，拿不到锁时返回可重试的 409 `CART_BUSY`。 |
| `a69a409` | `withUserLock` 改为在持锁连接上 `BeginTx`；`SetQuantity` 影响 0 行时用 `SELECT 1` 确认行是否存在；`RELEASE_LOCK` 和缓存删除失败时记日志；`Count` 在 Redis 失败时回源数据库。 |
| `4d24a61` | 物流：未签收时 `delivered` 一律转为终态并只发一次 `logistics.delivered`；已签收后再到达更早的签收，只把 `delivered_at` 修正为最早时间。0002 已在提交历史中，所以新增 `0004_late_delivery` 修正旧数据（`COALESCE(LEAST(最早签收, delivered_at), 最早签收)`）。 |
| `7057177` | cart、product、user 三个服务端增加 `WithMetaHandler(ServerTTHeaderHandler)` 和 `WithEnableContextTimeout(true)`。注册顺序为 etcd → idgen → mysql → redis → kitex → probes（cart、product 没有 etcd、idgen），停机按逆序执行。 |
| `66fb437` | 站内信 `link` 缺省或为空串时输出 `null`；`{all:true, ids:[]}` 返回 400；新增 `TRUSTED_PROXY_CIDRS`，默认不信任任何代理。 |

关键源码：`gateways/buyer-gateway/cart.go`、`gateways/buyer-gateway/app.go`、`gateways/buyer-gateway/main.go`、`gateways/buyer-gateway/messages.go`、`services/cart/internal/service/service.go`、`api/idl/cart.thrift`、`services/product/internal/service/sku.go`、`services/logistics/internal/service/service.go`、`services/logistics/migrations/0004_late_delivery.up.sql`，以及 `services/{cart,product,user}/cmd/main.go`。

## 验证（回归）

以下都是真实运行的结果。测试使用 testcontainers 启动的 MySQL 8.4 和 Redis 8.2，按包串行执行 `go test -race -p 1 -count=1`。

- 各项提交的单独验证：[1 购物车服务](../../../eval/verification/2026-11-16-go-modules/review-fix-1-cart-service.txt)、[1 网关](../../../eval/verification/2026-11-16-go-modules/review-fix-1-buyer-gateway.txt)；[2 购物车服务](../../../eval/verification/2026-11-16-go-modules/review-fix-2-cart-service.txt)、[2 商品](../../../eval/verification/2026-11-16-go-modules/review-fix-2-product.txt)；[3 网关](../../../eval/verification/2026-11-16-go-modules/review-fix-3-buyer-gateway.txt)、[3 购物车服务](../../../eval/verification/2026-11-16-go-modules/review-fix-3-cart-service.txt)；[5 物流](../../../eval/verification/2026-11-16-go-modules/review-fix-5-logistics.txt)；[6 编译与 vet](../../../eval/verification/2026-11-16-go-modules/review-fix-6-build-vet.txt)；[7 网关](../../../eval/verification/2026-11-16-go-modules/review-fix-7-buyer-gateway.txt)。
- 超时期限传递：临时在本机回环上启动 cart Kitex 服务，客户端设 300ms 超时，服务端看到的剩余期限约 299.99ms，客户端报 `IsTimeoutError=true`（[记录](../../../eval/verification/2026-11-16-go-modules/review-fix-6-deadline-probe.txt)）。这个探测测试文件没有入库。
- 最终版本 `66fb437`：`go build ./...` 和指定范围的 `go vet` 均无输出；cart、gateway、product、user 测试通过；logistics 中除 `TestConcurrentReportsAndCreation` 外全部通过（[记录](../../../eval/verification/2026-11-16-go-modules/review-fix-final.txt)）。该记录里各个 `exit=` 行为空，是记录脚本取退出码的方式写错了，以 `ok`/`FAIL` 行为准。

## 失败与复测

- 第 2 项首次运行网关测试失败：断言里的 JSON 字段顺序写错（Go map 序列化按键名排序），接口本身行为正确（[失败](../../../eval/verification/2026-11-16-go-modules/review-fix-2-buyer-gateway-fail.txt)）。修正断言后复测通过（[复测](../../../eval/verification/2026-11-16-go-modules/review-fix-2-buyer-gateway-rerun.txt)）。
- 第 4 项首次运行属于环境失败：测试 MySQL 容器启动后，Docker inspect 超时，报 `port: "invalid port"`，183 秒后全部失败（[失败](../../../eval/verification/2026-11-16-go-modules/review-fix-4-cart-service-env-fail.txt)）。代码未改，直接重跑后 15 项全部通过（[复测](../../../eval/verification/2026-11-16-go-modules/review-fix-4-cart-service-rerun.txt)）。
- 物流 `TestConcurrentReportsAndCreation` 间歇失败：`CreateShipment` 并发插入时出现 MySQL 1213 死锁。本次没有改动这段代码。当前版本重复 10 次通过 8 次（[记录](../../../eval/verification/2026-11-16-go-modules/review-fix-final-logistics-concurrency-x10.txt)），基线 `a73abd2` 重复 10 次只通过 4 次（[对照](../../../eval/verification/2026-11-16-go-modules/baseline-a73abd2-logistics-concurrency-x10.txt)），可以确认是既有问题，不是本次引入的回归。
- 本次运行没有出现 testkit Redis 清理时的 `can't parse map reply` 问题。

## 配置与数据

- 新增环境变量：网关 `INVENTORY_SERVICE_ADDR`（默认 `127.0.0.1:8891`）、`TRUSTED_PROXY_CIDRS`（默认为空，即不信任任何代理；部署在负载均衡之后时必须配置该负载均衡所在网段，否则按 IP 限流会把所有请求算到负载均衡上）。
- 网关到下游的协议改为 TTHeaderFramed。cart、product、user 的服务端已兼容；inventory 和 notify 服务端没有配置 TTHeader 元信息处理器，Kitex 服务端会自动识别 TTHeader 编码，但本次没有对这两个服务做真实联调。
- 新增 `services/logistics/migrations/0004_late_delivery`：会把已有签收轨迹的运单改为签收终态，可以重复执行。down 是空操作，不恢复非终态。历史上漏发的 `logistics.delivered` 事件不会补发，需要人工核对。
- cart IDL 新增 `ChangeSku`、`SetValidity`，`Add` 的返回由 `Empty` 改为 `AddResp`。这是不兼容变更，网关和 cart 服务需要一起发布。

## 未完成

- `GET /cart` 中店铺券摘要、平台券、运费都没有接入：`summary` 里这几项如实为 0，`payable_cents` 等于勾选商品金额，需要结算试算接入后补齐。逐行 `GetSku` 等批量 `GetSkus`（由主分支实现）合入后再替换。
- 物流 `CreateShipment` 并发死锁未修（既有问题，需要重试或调整加锁顺序）。
- 本次没有做真实服务联调（网关 → cart/product/inventory），也没有前端接入验收；上面的测试通过不代表线上链路已可用。
- 其他服务入口（order、inventory 等）的停机顺序和服务端超时由他人处理，本次未修改。
- 独立审阅尚未进行。
