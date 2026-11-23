# Go 买家营销与秒杀路由

前序记录：[Go 售后退款链路](Go售后退款链路.md)（本记录同时承接其“合并后测试复跑”）。分支 `codex/go-platform`，未推送。

## 需求

把买家端券、价格试算、到货提醒与秒杀接口从模拟网关迁到 Go 买家网关，响应对齐前端合同（`web/packages/contracts/src/index.ts`、`web/apps/buyer/src/lib/types.ts`）与模拟实现（`web/mock-server/src/routes/buyer.ts`）：

1. B-MKT-01..05：可领券、领券、领券中心、我的券、价格试算。
2. B-PROD-05：到货提醒订阅；商品详情返回本人已订阅的规格。
3. B-FS-01..04：秒杀会场、取资格、抢购、预约查询。
4. 商品详情、店铺页、首页聚合券与秒杀；营销不可用时主体照常展示，只隐藏营销块并标注。

## 具体变更

| 模块 | 变更 | 关键源码 | 提交 |
|---|---|---|---|
| marketing | 可领券改为偏移分页（limit 1–50）并按店铺过滤，`shop_only` 只要本店券；每张模板带当前用户已领张数；模板增加展示用 `title`（与试算同一口径）；领券响应带完整“我的券”；我的券按买家视角分组（锁定在待付款订单上的券算未使用，库里仍为 unused 但已过期的算已过期）并返回三组计数；秒杀活动增加 `budget`（报名数减 1% 安全余量）与 `remaining`（已预热读 Redis，未预热为 budget − reserved）；新增 `ListMyFlashReservations`（每个活动商品返回本人最近一次已落库的预约，1–100 个） | `api/idl/marketing.thrift`、`services/marketing/internal/service/service.go`、`flash.go`、`quote.go` | `27e8e88` |
| order | 新增 `QuotePrice`：复用结算的定价与选券逻辑，不写结算会话、不锁券 | `api/idl/order.thrift`、`services/order/internal/service/checkout.go` | `502e489` |
| inventory | 新增 `ListRestock(user_id, sku_ids)`，返回其中已订阅到货提醒的规格 | `api/idl/inventory.thrift`、`services/inventory/internal/service/service.go` | `486a1ae` |
| buyer-gateway 券 | 新文件 `marketing.go`。可领券必须给 `spu_id` 或 `shop_id`，否则 400；折扣券服务端存千分比（850），网关换成合同的百分比（85）；`remaining_ratio` = 1 − 已领 / 发行量；店铺券附店铺名。领券必须带 `Idempotency-Key`（≤64 字符）作为领取幂等键，成功 201；营销的 `COUPON_*` 错误码透传，说法换成买家能懂的中文。领券中心与我的券每页 20 条，我的券带 `counts` | `gateways/buyer-gateway/marketing.go` | `2bd34cb` |
| buyer-gateway 试算与到货提醒 | 试算 `items` 1–50 个、每个数量 1–99，非法时 400 且不调用 order；响应附 `after_coupon_cents`。到货提醒：规格不存在 404，有货 422 `IN_STOCK`（不写订阅），成功 `{"subscribed": true}` | 同上 `quotePrice`、`subscribeRestock` | `2bd34cb` |
| buyer-gateway 聚合与降级 | 商品详情用 `sync.WaitGroup.Go` 并行拉取券、所在进行中场次的秒杀价、本人到货提醒（仅登录）；店铺页只拉本店券；首页拉秒杀条（`flash` 优先进行中场次，否则即将开始，另附 `next_flash`）。任一部分失败只把该部分置空，在 `degraded` 中列出（`coupons` / `flash` / `restock`），并按部分记告警日志；全部成功不带 `degraded` | 同上 `degraded`、`productExtras`，`catalog.go` `getProduct`、`getShop`、`home` | `2bd34cb` |
| buyer-gateway 秒杀 | 新文件 `flash.go`。会场在进程内缓存 5 秒，并发请求用 singleflight 合并为一次回源（场次 → 各场活动并行 → 商品快照每批 100 个规格），回源用 `context.WithoutCancel`，避免第一个请求断开拖垮同批请求；已下架商品不进会场；`sold_ratio` = 1 − 剩余 / 预算（截断两位小数），剩余为 0 时 `sold_out`；场次名按北京时间写成“HH:mm 场”。登录用户按活动商品批量查本人预约。取资格：同一用户每秒 2 次、突发 5 次，同一活动商品全网每秒 2000 次（Redis 令牌桶），超限 429；地址取默认地址，没有地址 422 `ADDRESS_REQUIRED`；设备号取 `X-Device-Id`，缺失时以会话号代替。抢购数量固定 1，可选 `address_id` 必须属于本人，成功 202，预约号为“活动编号-令牌”。预约查询：编号格式不对或不存在 404；created / paid 都显示 created 并附交易号，订单超时关闭显示 failed | `gateways/buyer-gateway/flash.go`、`app.go`、`main.go`（`MARKETING_SERVICE_ADDR`，默认 `127.0.0.1:8893`） | `2bd34cb` |
| 错误码 | 营销拒绝原因映射：SESSION_CLOSED 按场次时间区分 `FLASH_NOT_STARTED`（附 `starts_at`）与 `FLASH_ENDED`；SOLD_OUT → `SOLD_OUT`；LIMIT_REACHED → `FLASH_LIMIT_REACHED`；INVALID_TOKEN → `FLASH_TOKEN_INVALID`。新增两个合同里没有的码：`FLASH_PAUSED`（活动被对账冻结）、`FLASH_ADDRESS_CHANGED`（同一资格换了地址，30 秒后重试）。均 422 | 同上 `flashErrors`、`flashError` | `2bd34cb` |
| 平台文档 | 04 §3 B-PROD-05、营销块降级说明，§4 B-MKT-01..05 实现说明，§9 秒杀实现说明与错误码 | `docs/platform/04-买家端接口.md` | 本记录同一提交 |

## 验证方式与证据

均在本机 Docker 中由 testcontainers 启动真实 MySQL / Redis，`go test -race -p 1 -count=1`；网关的下游 RPC 为测试替身。原始输出在 `eval/verification/2026-11-17-go-marketing/`（被 git 忽略）。

| 阶段 | 结果 | 原始输出 |
|---|---|---|
| marketing、inventory 改动后（`486a1ae` 前的工作区） | 两个服务全包通过 | [marketing-inventory-test-1.txt](../../../eval/verification/2026-11-17-go-marketing/marketing-inventory-test-1.txt) |
| order `QuotePrice`（工作区） | order 全包通过 | [order-quote-test-1.txt](../../../eval/verification/2026-11-17-go-marketing/order-quote-test-1.txt) |
| 网关第一次运行 | 失败：秒杀活动查询出错时空指针崩溃（见“阶段失败”） | [gateway-mkt-1-fail-nil-panic.txt](../../../eval/verification/2026-11-17-go-marketing/gateway-mkt-1-fail-nil-panic.txt) |
| 网关修复后（`2bd34cb` 的代码） | 45 个测试通过，其中新增 8 个：`TestCouponTemplatesForProductAndCenter`、`TestClaimCoupon`、`TestMyCouponsGroupsAndCursor`、`TestQuotePrice`、`TestRestockAlertAndProductExtras`、`TestFlashSalesBoard`、`TestFlashGrabFlow`、`TestFlashUserRateLimit` | [gateway-mkt-3-pass-verbose.txt](../../../eval/verification/2026-11-17-go-marketing/gateway-mkt-3-pass-verbose.txt) |
| 售后链路并入主线后复跑（`2bd34cb`） | order（540 秒）、aftersale、payment、marketing、inventory 全包通过 | [postmerge-race-1.txt](../../../eval/verification/2026-11-17-go-marketing/postmerge-race-1.txt) |

网关新增测试覆盖：可领券的千分比换算、剩余比例与店铺名；领券幂等键透传、超长 400、错误码换说法；我的券分组与游标；试算越界不调用 order；到货提醒有货拒绝、不存在 404；商品详情 / 店铺 / 首页在营销不可用时的降级标注；会场下架过滤、抢光、5 秒内只回源一次、我的预约；取资格无地址、默认地址、设备号回退；抢购与预约查询；用户限流。

未验证：marketing 进程里秒杀后端尚未接线（`service.Flash` 为空），真实部署下秒杀接口会返回 503 `DEGRADED`、首页秒杀条显示降级；网关到 marketing / order / inventory 的跨进程调用；与前端联调。

## 阶段失败与调整

- 网关第一次运行时进程崩溃：`loadFlashBoard` 里在判断错误前先取了 `resp.GetItems()`，营销返回错误时响应为空指针，kitex 生成的 `GetItems` 不做空值保护。改为先判错再取值（`2bd34cb` 已包含）。
- `TestRestockAlertAndProductExtras` 的降级段原本期望 `degraded == ["coupons","flash"]`，但该测试没有秒杀场次、会场又已缓存，秒杀错误不会被触发。补上 `flashFixture` 并清空会场缓存后再注入错误。断言未放宽。

## 启用与回滚

- 无新迁移。买家网关新增环境变量 `MARKETING_SERVICE_ADDR`；部署时还需要 order（`QuotePrice`）、inventory（`ListRestock`）、marketing 的新版本先上线，否则网关调用新 RPC 会报未知方法。
- 回滚：网关回退到 `18dd81f` 即可去掉这些路由；marketing / order / inventory 的新增 RPC 只增不改，旧网关不受影响。

## 未完成项

- marketing 秒杀后端接线：inventory 活动库存划拨 / 归还、资格风控、Redis 客户端、`RunFlashJobs` 定时任务；order 消费 `flashsale.reserved` 建单并回发 `flashsale.created` / `flashsale.failed`。
- 智能体 `quote_price` 工具需要按指定券模板试算（`template_ids`），`QuotePrice` 尚未提供。
- 设计中的领券 Lua 预扣方案未实现，当前以 MySQL 行锁防超发。
- 审阅已完成，见下节；领券模板的进程内缓存（审阅建议之一）未实现。

## 关联版本

`27e8e88`、`502e489`、`486a1ae`、`2bd34cb`，文档与本记录为其后一个提交。

## 审阅与修复（2026-11-17）

只读审阅范围 `27e8e88..2bd34cb`，结论无 P0，5 条 P1，全部修复，每条都有复现测试：

1. **错误码不对**：取资格 / 抢购遇到冻结、未开始、已结束的活动，营销返回通用 `CONFLICT`，网关原样透传成 409；场次结束、会场缓存刷新后网关又按“会场里找不到”返回 404。修复：marketing 新增 `flashUnavailable`，按活动状态与场次时间返回 `SESSION_NOT_STARTED`（附 `starts_at`）/ `SESSION_ENDED` / `FROZEN`，未审核或场次结束前已驳回的活动返回 404；Lua 的 `FROZEN`、`SESSION_CLOSED` 也走同一判定。网关映射为 `FLASH_NOT_STARTED` / `FLASH_ENDED` / `FLASH_PAUSED`。测试：`TestFlashUnavailableReasons`、网关 `TestFlashGrabFlow` 的“会场外的已结束活动”。
2. **会场是单点**：任一回源失败整个会场 503，取资格和抢购也依赖会场缓存；任一活动缺 Redis 可售数时整场报错。修复：取资格 / 抢购不再查会场，活动由 marketing 按编号判定；会场回源失败 1 秒内不重复回源，并沿用 1 分钟内的旧会场；可售数缺失时只这一项按落库预约估算（对账任务会冻结该活动）。测试：`TestFlashSalesBoard` 的旧会场 / 负缓存 / 会场不可用仍能取资格，`TestFlashListingSurvivesMissingStockKey`。
3. **“我的预约”缺索引**：marketing 迁移 `0005_list_indexes` 增加 `flash_reservation(user_id, act_sku_id, created_at)`。
4. **可领券全表扫描**：同一迁移把 `coupon_template` 的 `(issuer, status)` 换成 `(status, issuer, shop_id)`，查询把 `issuer='platform' OR shop_id=?` 拆成 UNION ALL 两个分支。测试：`TestListQueriesHaveIndexes`（EXPLAIN 每个分支的候选索引）。
5. **抢购的 `address_id` 不可用**：资格绑定的是签发时的地址，提交时换地址必然资格失效，而模拟服务和单测却返回 202。修复：地址改在取资格时选（B-FS-02 可选 `address_id`，须属于本人，否则 400）；`FlashReserveReq` 去掉 `address_id`，marketing 从资格值 `uid:address` 读出地址写入预约快照，资格已消费后的同一请求重试从已接受的预约快照读地址；模拟服务同步，前端本就不传地址。测试：`TestFlashReserveUsesTokenAddress`、网关“指定地址 / 别人的地址”。

验证（均为本机真实 MySQL / Redis 容器）：

- 网关：[flash-fix-gateway-1.txt](../../../eval/verification/2026-11-17-go-marketing/flash-fix-gateway-1.txt)，`go test -race ./gateways/buyer-gateway/` 通过。
- marketing：[flash-fix-marketing-1.txt](../../../eval/verification/2026-11-17-go-marketing/flash-fix-marketing-1.txt)，`go test -race -p 1 ./services/marketing/...` 通过。
- 迁移 0005 down / up 往返两次：[marketing-0005-down-up.txt](../../../eval/verification/2026-11-17-go-marketing/marketing-0005-down-up.txt)（临时测试文件，不提交）。
- 模拟服务 `tsc` 通过；模拟服务没有测试文件。

启用与回滚：

- 发布顺序：marketing（含迁移 0005）先于买家网关。`FlashReserveReq` 删除的是第 3 个可选语义字段，旧网关仍会发送它，新 marketing 忽略；新网关不发送，旧 marketing 会因 `address_id<=0` 拒绝，所以不能先发网关。
- 回滚：先回退网关，再回退 marketing 并执行 `0005_list_indexes.down.sql`。

