# Go 审阅修复：买家网关重审

前次记录：[Go 审阅修复：购物车、买家网关与物流签收](../2026-11-16/Go审阅修复-购物车与网关.md)、[Go 商品与目录网关](../2026-11-16/Go商品与目录网关.md)、[Go 账号服务](../2026-11-16/Go账号服务.md)。

本记录处理买家网关重审提出的 7 个 P1 问题，审阅行号以 `4fc8ff0` 为准。代码基于主线 `43aa076`，分支为 `codex/fix-gw-rr`，尚未推送。开发从 11-17 晚开始，问题 7 和收尾工作在 11-18 凌晨完成。按审阅日期，本记录放在 11-17 目录。

## 需求

1. **收藏跨槽。** 收藏使用一个 `TxPipeline`，同时写入 `vc:fav:<uid>` 和 `vc:favprice:<uid>`。这两个键没有共同的 hash tag。在 Redis 集群下（`REDIS_ADDRS` 配多个地址时使用 ClusterClient），每次收藏都会因 CROSSSLOT 返回 500。还要检查网关里其他多键事务、Lua 和 pipeline。
2. **评价分页。** 网关把自己的 base64 偏移游标原样传给 `product.ListReviews`，但 product 只接受“毫秒:id”，所以第二页一定返回 400。网关还只在 product 返回的不超过 20 条中切片，`star_counts` 也只统计这 20 条。
3. **购物车超过 100 行。** 购物车上限为 120 行，但 `product.GetSkus` 只接受 1–100 个编号。超过 100 行后，`GET /cart`、`DELETE /cart/invalid`，以及所有返回整车视图的写接口都会返回 400。此时写入其实已经提交，这个 400 却会被幂等层缓存 24 小时。
4. **收藏和足迹逐条调用 `GetProduct`。** 只要有一件商品下架或店铺被冻结，就会返回 404，整页失败，用户也无法移除该商品。同时，这里存在 N+1 调用。
5. **停机顺序。** lifecycle 按注册的逆序停止服务，原注册顺序为 http → probe → redis，所以停机时先关闭 Redis。在途请求做会话检查和保存幂等结果时会失败并返回 500，幂等键会在“处理中”状态停留约 2 分钟。
6. **人机验证旁路。** `captcha_token=="mock-captcha-ok"` 会被无条件视为通过。
7. **短信重置密码。** 重置时只更新 `password_hash`，没有吊销已有会话。

## 具体变更（实现）

| 问题 | 修复 | 提交 |
|---|---|---|
| 1 | 收藏的两个键改为 `{prefix}{u:<uid>}:fav`（ZSET）和 `{prefix}{u:<uid>}:favprice`（Hash），共用 hash tag，确保落在同一槽位。其他用法已逐项核对，同类问题只有收藏：<ul><li>足迹 `TxPipeline` 只写 `hist:<uid>` 一个键。</li><li>关注店铺只写单键。</li><li>会话 Lua 的键已带 `{b<uid>}`。</li><li>幂等（`pkg/idempotency`）和限流（`pkg/ratelimit`）的 Lua 都只用单键。</li></ul> | `fb4e515` |
| 2 | 在 product IDL 的 `ListReviewsResp` 中新增 `5: next_cursor` 和 `6: has_more`，并重新生成 kitex。product 每页返回 20 条：查询 `LIMIT 21` 来判断是否还有下一页；游标取最后一条记录的“创建毫秒:id”。原有的“按 `(created_at,id)` 继续查询”条件保持不变。网关不再自行切片：对外游标是 product 游标的 base64url，解码失败返回 400；`star_counts` 直接使用 product 对全部可见评价的统计结果。 | `a713f3e` |
| 3 | `loadCart` 按 `skuBatchMax=100` 分批并发调用 `GetSkus`。inventory 的 `GetStock` 单次上限为 200，因此仍然只调用一次。`respondCart` 在写入成功后如果读取视图失败，会设置 `retryableKey`，使幂等层不缓存这次失败；同一个键重试时会重新执行写入，再读取视图。 | `e0e4db4` |
| 4 | product 新增 RPC `GetProductCards(spu_ids)`，返回 `ProductCardsResp{items: [ProductCardState{card, available}]}`。<ul><li>每次接受 1–100 个编号。</li><li>不按上下架或店铺状态过滤，`available = p.status='on_sale' AND sh.status='active'`。</li><li>价格取启用规格的最低价。</li><li>不存在的编号不返回。</li></ul>网关的收藏和足迹列表每页只调用一次 `GetProductCards`；收藏价通过一次 `HMGET` 读取。输出的 `available` 与 mock 一致，降价金额按卡片当前最低价计算。删除 `cardFromDetail`。 | `5b8ff41` |
| 5 | 抽出 `registerStops(lc, stopHTTP, stopProbe, closeRedis)`，注册顺序改为 redis → probe → http。实际停止顺序为 http → probe → redis，与 `a1238eb` 在服务端的做法一致。 | `f0cd1f8` |
| 6 | 新增 `captchaVerifier` 接口，有两种实现：<ul><li>`httpCaptcha`：以表单 POST `secret`、`response`、`remoteip` 到 `VC_CAPTCHA_VERIFY_URL`，读取 JSON 中的 `success`。服务出错或返回非 200 时直接报错，网关返回 500，不按“未通过”处理。</li><li>`devCaptcha`：只接受 `mock-captcha-ok`。</li></ul>`VC_CAPTCHA_DEV_BYPASS=true` 只能和 `VC_APP_ENV=dev` 一起使用，否则启动失败。不开旁路时，`VC_CAPTCHA_VERIFY_URL` 和 `VC_CAPTCHA_SECRET_FILE` 都必须配置，缺少任一项也会启动失败。token 为空时直接视为未通过，不调用校验服务。新增 `deploy/compose/env/buyer-gateway.env` 作为开发默认配置。 | `2208293` |
| 7 | `ResetPassword` 在 UPDATE 成功后依次执行：<ol><li>`RevokeAll(uid, "")`，下线全部会话，刷新令牌随之失效。</li><li>分两次删除 `login:fail:<uid>` 和 `login:lock:<uid>`。不放在同一条 DEL 中，避免集群下跨槽。</li></ol>每一步出错都会返回。 | `55c74ce` |

接口与数据变化：

- product IDL 新增 `GetProductCards`，`ListReviewsResp` 新增两个 optional 字段。
- 买家端评价接口的 `next_cursor` 改为不透明游标，每页从 10 条改为 20 条。前端契约 `CursorPage` 不变。
- 收藏和足迹列表的 `available` 改为反映商品真实状态。
- Redis 收藏键改名。

## 关键源码

- `gateways/buyer-gateway/catalog.go`：`favKey`、`favPriceKey`、`listReviews`、`savedCards`、`listFavorites`、`listHistory`
- `gateways/buyer-gateway/cart.go`：`skuBatchMax`、`loadCart`、`respondCart`
- `gateways/buyer-gateway/main.go`：`registerStops`、`captchaFromEnv` 接线
- `gateways/buyer-gateway/captcha.go`、`gateways/buyer-gateway/handlers.go`：`captchaPassed`
- `api/idl/product.thrift`、`api/gen/product/`
- `services/product/internal/service/service.go`：`ListReviews`、`GetProductCards`、`scanCard`
- `services/user/internal/service/service.go`：`ResetPassword`
- `deploy/compose/env/buyer-gateway.env`

新增测试：

- `gateways/buyer-gateway/cluster_test.go`：`TestFavoritesOnRedisCluster`，使用 testcontainers 启动开启集群模式的 Redis 8.2，执行 `ADDSLOTSRANGE 0 16383`，客户端为 ClusterClient。
- `gateways/buyer-gateway/catalog_test.go`：`TestReviewsPassProductCursor`、`TestSavedListsKeepUnavailableProducts`。
- `gateways/buyer-gateway/cart_test.go`：`TestCartOver100Lines`、`TestCartReadFailureAfterWriteNotCached`。
- `gateways/buyer-gateway/main_test.go`：`TestShutdownStopsHTTPBeforeRedis`，lifecycle 固定摘流 3 秒，因此该用例约耗时 3 秒。
- `gateways/buyer-gateway/captcha_test.go`：`TestCaptchaMockTokenNotTrusted`、`TestCaptchaFromEnv`。
- `services/product/internal/service/service_test.go`：`TestListReviewsCursorPages`、`TestGetProductCards`。
- `services/user/internal/service/service_test.go`：`TestResetPasswordRevokesSessionsAndClearsLock`。

## 验证方式与证据

### 回归验证

每个问题都先写复现测试，在修复前的代码上运行并确认失败，修复后再运行同一组测试。测试使用 testcontainers 启动的 MySQL 8.4 和 Redis 8.2，命令为 `go test -race -p 1 -count=1`，每次只测一个包。

| 问题 | 修复前（失败） | 修复后（通过） |
|---|---|---|
| 1 | 收藏返回 500，日志中的原始错误为 `CROSSSLOT Keys in request don't hash to the same slot`（[p1-fav-cluster-before](../../../eval/verification/2026-11-17-go-gw-rr/p1-fav-cluster-before.txt)） | [p1-fav-cluster-after](../../../eval/verification/2026-11-17-go-gw-rr/p1-fav-cluster-after.txt) |
| 2 | 网关只返回第一页 10 条，游标为 `MTA`；第二页返回 400 “游标不合法”；星级汇总只统计 20 条，为 `5:20`（[网关](../../../eval/verification/2026-11-17-go-gw-rr/p2-reviews-gateway-before.txt)）。product 有 25 条评价时，第一页返回 20 条，`has_more=false`，游标为空（[product](../../../eval/verification/2026-11-17-go-gw-rr/p2-reviews-product-before.txt)） | [网关](../../../eval/verification/2026-11-17-go-gw-rr/p2-reviews-gateway-after.txt)、[product](../../../eval/verification/2026-11-17-go-gw-rr/p2-reviews-product-after.txt) |
| 3 | 购物车有 101 行时返回 400，提示“规格数须在 1–100”。读取视图失败后，同一个键重试仍拿到缓存的 400，勾选只执行了 1 次（[p3-cart-before](../../../eval/verification/2026-11-17-go-gw-rr/p3-cart-before.txt)） | TestCart 系列全部通过（[p3-cart-after](../../../eval/verification/2026-11-17-go-gw-rr/p3-cart-after.txt)） |
| 4 | 收藏一件已下架商品后，`/me/favorites` 返回 404（[p4-saved-lists-before](../../../eval/verification/2026-11-17-go-gw-rr/p4-saved-lists-before.txt)）。修复前没有 product 新 RPC，因此修复前证据只有网关 | [网关](../../../eval/verification/2026-11-17-go-gw-rr/p4-saved-lists-gateway-after.txt)、[product](../../../eval/verification/2026-11-17-go-gw-rr/p4-product-cards-after.txt) |
| 5 | 停机顺序为 `redis,probe,http`（[p5-shutdown-before](../../../eval/verification/2026-11-17-go-gw-rr/p5-shutdown-before.txt)） | [p5-shutdown-after](../../../eval/verification/2026-11-17-go-gw-rr/p5-shutdown-after.txt) |
| 6 | `mock-captcha-ok` 在发码和登录中都被判为通过（[p6-captcha-before](../../../eval/verification/2026-11-17-go-gw-rr/p6-captcha-before.txt)） | [p6-captcha-after](../../../eval/verification/2026-11-17-go-gw-rr/p6-captcha-after.txt) |
| 7 | 两种情形下旧会话仍有效，旧刷新令牌仍能刷新。失败 3 次后，用新密码登录要求人机验证；锁定后，用新密码登录返回 `ACCOUNT_LOCKED`（[p7-reset-before](../../../eval/verification/2026-11-17-go-gw-rr/p7-reset-before.txt)） | [p7-reset-after](../../../eval/verification/2026-11-17-go-gw-rr/p7-reset-after.txt) |

最终版本 `55c74ce`（工作区干净）：

- `go build ./...` 通过。
- `go vet ./gateways/buyer-gateway/... ./services/user/... ./services/product/... ./services/cart/...` 通过（[final-build-vet](../../../eval/verification/2026-11-17-go-gw-rr/final-build-vet.txt)）。
- buyer-gateway 53 个顶层用例通过（[final-buyer-gateway](../../../eval/verification/2026-11-17-go-gw-rr/final-buyer-gateway.txt)）。
- user 7 个通过（[final-user](../../../eval/verification/2026-11-17-go-gw-rr/final-user.txt)）。
- product 16 个通过（[final-product](../../../eval/verification/2026-11-17-go-gw-rr/final-product.txt)）。
- cart 15 个通过（[final-cart](../../../eval/verification/2026-11-17-go-gw-rr/final-cart.txt)）。

所有包都没有失败或跳过的用例。

证据文件的内容指纹见 [内容指纹-SHA256.txt](../../../eval/verification/2026-11-17-go-gw-rr/内容指纹-SHA256.txt)。

### 迁移演练

收藏键迁移脚本在临时单节点 Redis 8.2 容器中做了演练（[p1-key-migration-rehearsal-rerun](../../../eval/verification/2026-11-17-go-gw-rr/p1-key-migration-rehearsal-rerun.txt)）：

- 旧键能并入新键。
- 新键中已有的条目会保留。
- 脚本可以重复执行。
- 回滚后能恢复原状。
- 足迹键不受影响。

### Harness 评测

本次改动不涉及 Harness。用 `scripts.eval.harness.contracts.affected_paths` 检查本分支所有改动文件，结果为空。因此没有运行 `make eval-harness`。

### 未验证

- 真实 3 主 3 从 Redis 集群：测试只用了单节点集群，只能证明同一事务的键位于同一槽位。
- 真实人机验证服务。
- compose 中的网关进程：目前 compose 还没有 core profile。
- 前端联调。

## 阶段失败与调整

- **问题 1 第一次运行修复前测试：** 只能看到 500。原因是测试把网关日志接到了 `io.Discard`，看不到 Redis 返回的原始错误。改为把日志写到 `t.Output()` 后重跑，留下包含 CROSSSLOT 原文的输出，即 `p1-fav-cluster-before`。证据目录里只有重跑后的这份输出。
- **问题 4：** 修复前代码里没有 `GetProductCards`，product 侧的测试无法在修复前编译。因此修复前证据只有网关侧的 404。
- **修复前测试的写法：** 修复前运行的测试版本要能在旧代码上编译，因此只包含复现问题的断言，以及对应的测试替身扩展，例如 `mockProducts` 的 1–100 校验和下架标记、`mockUsers` 记录最近一次请求。修复时，再补上依赖新代码的部分，例如 `GetProductCards`、`captchaFromEnv`、校验服务故障返回 500。这些修复前的测试版本没有单独保存，`*-before.txt` 是唯一记录；其中的行号与最终测试文件不同，例如 `captcha_test.go:35` 对应最终文件的第 71 行。
- **收藏键回滚演练：** 第一次把整段记录放在 `set -e` 和 `trap` 中执行，第一次运行留下的文件只有最后一次 dump 和退出码 0。单独复查后确认，迁移和回滚本身都正确，输出缺失是记录脚本组织不当造成的。随后换到新容器，完整重跑并保存为 `p1-key-migration-rehearsal-rerun`。第一次运行的文件 `p1-key-migration-rehearsal.txt` 原样保留。

## 启用与回滚

### Redis 收藏键改名

11-18 重审发现旧迁移方案会在目标写失败后删除来源，旧步骤已停用。单机 Redis 的停写前滚、回滚与恢复见 [11-18 收藏键迁移与缺价](../2026-11-18/Go审阅修复-收藏键迁移与缺价.md)；集群不可运行该迁移脚本。购物车写入后同键续读见 [11-18 购物车幂等续读](../2026-11-18/Go审阅修复-购物车幂等续读.md)。

### product 新 RPC 与评价字段

发布顺序：先发布 product，再发布网关。

- 新网关调用旧 product 的 `GetProductCards` 时会返回“未知方法”，收藏和足迹列表会失败。
- 旧网关不读取 `ListReviewsResp` 的新字段，不受影响。

回滚顺序相反：先回退网关，再回退 product。

### 人机验证配置

| 配置 | 开发环境 | 非开发环境 |
|---|---|---|
| `VC_APP_ENV` | `dev` | 不能是 `dev` |
| `VC_CAPTCHA_DEV_BYPASS` | `true`，接受 `mock-captcha-ok` | 不设置；设置为 true 会启动失败 |
| `VC_CAPTCHA_VERIFY_URL` | 开旁路时不需要 | 必填，人机验证服务的校验地址 |
| `VC_CAPTCHA_SECRET_FILE` | 开旁路时不需要 | 必填，指向密钥文件 |

开发默认值写在 `deploy/compose/env/buyer-gateway.env`。compose 目前没有 core profile，本地直接运行网关时先加载这个文件。

升级后如果没有配置以上任一组配置，网关会在启动时报错退出。这是有意的快速失败，上线前需要补齐配置。

回滚方式：回退 `2208293`。

### 其他改动

- 停机顺序和购物车分批没有配置项，可以单独回退：分别回退 `f0cd1f8` 和 `e0e4db4`。
- 重置密码会下线该账号全部设备，可回退 `55c74ce`。

## 未完成项

- user 服务的短信 Lua 在 Redis 集群下会跨槽：发码脚本同时使用 `sms:last:<scene>:<phone>` 和 `sms:<scene>:<phone>`，校验脚本同时使用 `<key>` 和 `<key>:attempts`。目前 user 用单节点 `NewClient` 连接，问题还没有暴露；接入集群前需要给这两组键加共同的 hash tag。这不在本次审阅范围内。
- 没有在真实的 Redis 3 主 3 从集群上验证，只用了单节点集群。
- 还没有接入真实人机验证服务。HTTP 校验器按常见 siteverify 接口设计（表单 `secret`、`response`、`remoteip`，响应 `success`），具体服务商的字段需要接入时核对。
- compose 还没有 core profile，`buyer-gateway.env` 尚未被 compose 引用。
- 收藏和足迹里，已不存在的商品编号会被跳过，但 `total` 仍按 ZCARD 计算，可能比实际展示的条数多。

## 关联代码版本

分支为 `codex/fix-gw-rr`，基于 `43aa076`，未推送。相关提交为 `fb4e515`、`a713f3e`、`e0e4db4`、`5b8ff41`、`f0cd1f8`、`2208293`、`55c74ce`，以及本记录所在的文档提交。
