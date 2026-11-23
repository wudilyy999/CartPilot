# Go 买家文字评价（B-REV-01）

## 需求与验收口径

- 承接 [买家评价资格与暂停提交记录](Go买家个人中心评价资格与支付回调.md)。沿用前端的 `order_item_id`、`rating`、`content`、`anonymous` 及 `Idempotency-Key`。买家取自登录会话；只允许本人的真实订单行在完成后 15×24 小时内提交一次。
- 同买家、同键、同规范化内容返回相同受理回执，即使订单后来已同步、已经过期或评价已经审核。改行、星级、正文或匿名选项返回 409；换键重评同一行也返回 409。拒绝未验证的内容自动公开。
- 商品库提交前，订单侧无写入。商品库受理与同步事件同事务提交；订单侧用独立事务核对订单行、更新 `reviewed_at` 并登记消费。发布与消费的实际时延单独验收。

## 实现

- [买家提交](../../../gateways/buyer-gateway/review.go)返回 201、字符串评价 ID、`status: pending`。按 [资格查询](../../../gateways/buyer-gateway/overview.go) 重开订单评价入口；商品库已受理而订单标记尚未投影时，资格查询仍返回已评价。资格查询和写入均通过新增订单 RPC 一次按买家分片和订单行主键读取，跨买家、软删除及缺失行返回 404。
- [商品受理](../../../services/product/internal/service/review.go)从订单服务读取买家归属、订单完成状态、完成时间及真实商品/规格；统一首尾空白与换行，校验 1–5 星、5–500 个字符。MySQL 对订单行及买家请求键分别设唯一键，区分键的大小写。评价与 `vc_review/submitted`（`review.submitted`）同事务入库，事件不含正文。[订单消费](../../../services/order/internal/service/review_events.go)按买家选择分片，核对单号的分片尾号、买家、订单、行、店铺、规格、商品及受理时间；同一消息重复到达或已有标记时不覆盖第一次时间。
- [迁移 0009](../../../services/product/migrations/0009_buyer_review.up.sql)为历史行保留可空的订单行与请求键，不猜测匹配关系；保留已有状态和内容。新提交统一进入待审，人工通过后进入公开列表与星级汇总。
- [运营接口](../../../gateways/admin-gateway/review.go)提供 `GET /api/admin/v1/reviews/pending`（`review:view`）及 `POST /api/admin/v1/reviews/{id}/decision`（`review:decide`，需 UUID 请求键和 `approve` 或 `reject`，驳回需理由）。待审队列只显示本流程提交的纯文本；运营网关记录操作意图和结果，[商品裁决](../../../services/product/internal/service/review_ops.go)原子保存审核人、时间、理由与请求号，响应丢失时可用原请求号重放。

## 启用与回滚

- 先迁移商品库，确认 Broker 的既有 `vc_review` 普通主题和 `cg_order` 消费组可用；先部署订单消费者，再部署商品服务、买家网关。商品服务使用既有 `VC_ORDER_SERVICE_ADDR`。如果消息投影滞后，检查商品 outbox 和订单死信，通过原事件恢复，不手填买家订单状态。
- Compose 向商品和运营网关挂载评价域专用的 `VC_REVIEW_RPC_KEY_FILE`。手工部署也应为两个组件配对挂载，并给运营人员分配对应权限。凭证不符时拒绝审核 RPC。
- 应用回滚优先撤下买家写入口；保留迁移、评价、outbox 与订单已同步记录，处理待投事件后再撤下投影消费者。已受理后不执行 down：它会移除去重键和审核元数据。生产恢复应保留原有可见状态并单独核对审核证据。

## 证据与未完成项

- 基线 `5c3c0d6`，本文件所在提交为实现版本；[代码与测试 SHA-256 清单](../../../eval/verification/2026-11-18-buyer-review/source.sha256)记录该工作树的核验内容。
- 首轮 [Go 短测](../../../eval/verification/2026-11-18-buyer-review/01-short-initial.log)因旧替身缺新增 RPC 未编译；补齐后 [短测复跑](../../../eval/verification/2026-11-18-buyer-review/02-short.log)通过。
- [临时 MySQL/Redis 集成](../../../eval/verification/2026-11-18-buyer-review/04-review-integration.log)通过：历史库迁移和结构回退、同键并发与不同键争抢、投递记录失败时整笔回滚、待审/驳回不可见、审批后公开、买家会话与资格、错分片及同分片错买家拒绝、订单标记的时间与重复投递。使用订单服务的真实表和流转，测试直接调用订单消费处理器；没有接真实 Broker。
- [运营集成](../../../eval/verification/2026-11-18-buyer-review/10-admin-integration.log)通过：临时 MySQL 审计库与本地 Kitex，验证只读角色不能裁决、缺密钥不能查看待审内容、模拟远端已裁决但响应丢失后用原请求号重放，以及成功审计关联原操作人和评价。商品裁决落库由商品侧临时 MySQL 用例单独验证。
- [全仓 Go 竞态短测](../../../eval/verification/2026-11-18-buyer-review/06-go-race-short.log)通过；改动包的 `go vet` 与 `git diff --check` [退出码为 0](../../../eval/verification/2026-11-18-buyer-review/08-static.log)。[前端首轮试验](../../../eval/verification/2026-11-18-buyer-review/05-web.log)有一项购物车渲染超时；[基线快照](../../../eval/verification/2026-11-18-buyer-review/07-web-baseline.log)未复现。最终未改前端，[类型检查及单 worker 26 项测试](../../../eval/verification/2026-11-18-buyer-review/09-web-unchanged.log)通过。
- 真实模型审核未接入：本工作树未提供可用模型凭据，未调用真实模型，也没有关键词或自动放行替代。运营入口是否已在目标环境启用、真实 RocketMQ 投递延迟和生产效果均未验收。
- 前端继续使用原有四字段合同，收到待审回执时显示“等待审核”。运营可用已有鉴权和审计的 HTTP 入口处理，运营 Web 界面仍待接入。

## 评价订单行主键查询修正

- 基线 `b3ed336`。旧查询最多翻 20 页，繁忙买家在 15 天内完成的订单可能已排到第 1001 笔，从资格查询和提交中丢失。
- 评价资格和商品受理均通过 `GetOrderByItem` 读取。订单服务用买家 ID 路由分片，按订单行主键关联店铺单，同时核对行和订单的买家归属并排除软删。返回原有订单摘要字段及唯一指定行。每处发起一次订单 RPC，服务内执行一条 SQL。[订单查询](../../../services/order/internal/service/review_query.go) · [买家网关](../../../gateways/buyer-gateway/overview.go) · [商品受理](../../../services/product/internal/service/review.go)
- 合并时按主线的 order IDL 重新生成。部署时先上线带新 RPC 的订单服务，再更新两处调用方。回退调用方会恢复旧的分页上限。
- 全仓 Go 短测通过，覆盖新增 Thrift 接口涉及的调用方编译及短测。源码与测试文件以 SHA-256 核对。[全仓短测日志](../../../eval/verification/2026-11-18-buyer-review-item-lookup/03-repository-short.log) · [源码指纹](../../../eval/verification/2026-11-18-buyer-review-item-lookup/source.sha256)
- 首轮集成的临时 MySQL 超过 testcontainers 的三分钟就绪期限，订单用例未执行。终止同轮剩余任务，使用 Go overlay 为复测容器的 MySQL 数据目录挂载临时内存盘。[首轮超时](../../../eval/verification/2026-11-18-buyer-review-item-lookup/02-integration.log) · [临时启动选项](../../../eval/verification/2026-11-18-buyer-review-item-lookup/05-testkit-tmpfs.diff)
- 订单 MySQL 竞态集成通过。目标订单前有 1000 笔更新订单，仍能读取摘要及指定行。按同分片和异分片买家检查归属，并覆盖订单与行归属不一致、软删及已评价标记。[订单集成](../../../eval/verification/2026-11-18-buyer-review-item-lookup/06-order-integration.log)
- 买家网关四项定向竞态集成通过，覆盖评价资格使用当前会话和指定行、提交重放、售后资格及归属。生产请求延迟未测量。[网关集成](../../../eval/verification/2026-11-18-buyer-review-item-lookup/07-gateway-integration.log)
- 商品 MySQL 竞态集成通过，通过订单行查询替身验证受理、所有权、完成窗口、已评价标记及重放。[商品集成](../../../eval/verification/2026-11-18-buyer-review-item-lookup/08-product-integration.log)

## 内部调用身份

6.2 Astra High 确认订单行及买家评价 RPC 需要独立服务身份。网关先验证会话，再传入买家 ID 和对应方法的内部密钥，商品核对订单时改用订单行的密钥。订单和商品只对指定方法验证。运营凭证与买家凭证使用不同元数据，并由预检拒绝重复值。正常商品读和旧订单读保持原合同。[RPC 与配置测试](../../../eval/verification/2026-11-18-go-platform-compose/buyer-rpc-keys-retest.txt)。Compose 预检生成凭证，再成组启动订单、商品和买家网关，手工回退也成组切换。

## 两种 0009 的恢复与首轮评分实现

- 基线 `20133f3`。迁移器只在 `product_db` 的已完整应用记录中接受 `7ad715b` 的旧 `0009` 指纹与当前文件指纹这一对，保留账本记载的实际执行指纹。当前 `0009` 的内容和指纹不变。[迁移预检](../../../cmd/platform-migrate/main.go)
- `0010` 只恢复旧版写入 `legacy_hidden` 且没有订单行、提交键或审核数据的历史记录，同时补齐有权威可见评价的商品评分汇总。没有可见评价来源的商品保留目录评分。[恢复迁移](../../../services/product/migrations/0010_review_recovery.up.sql)
- 通过审核时，先锁商品行，再在裁决事务内按公开列表口径重算商品的评分与评价数。商品页头与搜索继续读取同一组商品字段。目录字段按既有精度保留一位小数。[审核与汇总](../../../services/product/internal/service/review_ops.go)
- 发布时暂停评价裁决，应用 `0010` 后再启动新商品服务。回滚应用时保留修正后的历史可见与评分数据，`0010` 的 down 不会重新隐藏历史评价。
- 源码提交 `1d4d80c`。通过受影响包的 Go 短测与串行临时 MySQL 竞态集成。真实应用两版 `0009` 后跑 `0010`，验证历史公开状态恢复、新审核和去重字段保留、未知指纹及部分 DDL 被拒绝，并验证同一商品并发通过、重放与驳回不重复计数以及汇总失败时回滚裁决。商品页头与带评分筛选的搜索结果均读到 3.3 分和 4 条评价，公开列表仍返回未舍入的 3.25 分。复测用临时内存盘与五分钟就绪期限承载 MySQL。[Go 短测](../../../eval/verification/2026-11-18-buyer-review-recovery/01-short.log) · [MySQL 竞态集成](../../../eval/verification/2026-11-18-buyer-review-recovery/02-mysql.log) · [临时启动选项](../../../eval/verification/2026-11-18-buyer-review-recovery/testkit-tmpfs.diff) · [源码指纹](../../../eval/verification/2026-11-18-buyer-review-recovery/source.sha256)

## 评价投影恢复

运营使用 `POST /api/admin/v1/ops/mq/order-review/{event_id}/failures/{message_id}/replay`，需 `review:replay`、UUID 请求键和重放原因，原投递号 `message_id` 放在路径中。网关先记录审计意图，再用订单域凭证调用受控 RPC。订单只读取本服务已保存的 `cg_order / vc_review / submitted` 原事件，核对编号、版本、生产方和真实订单行。正常投递与人工重放共用原事件编号，重复执行不会重写受理时间。若同事件号存在不同原始载荷，则拒绝执行。回执保存绑定的原投递号和内容指纹，原死信保留，接口不接受或返回原消息内容。

运营按事件号用 `GET /api/admin/v1/ops/mq/order-review/{event_id}/failures` 取得失败投递号、时间及内容指纹。此入口和重放使用相同权限，最多返回最近 50 次，没有正文或买家资料。订单迁移 `0015` 引入内容凭据，与投影和去重同事务提交。新事件即使同去重号已执行，也会核对标准信封的内容。有旧去重记录但没有内容证明时，普通投递保持幂等，人工恢复不签发成功回执。事件号在全平台唯一，出现同号异内容一律拒绝。最终路径绑定投递号，试作入口的成功缓存不能用于新版路径。

真实临时库回归读取原始死信，核对其他主题拒绝、重复投影、同事件号不同载荷拒绝和订单退出待评价列表。[回归](../../../eval/verification/2026-11-18-go-platform-compose/review-dead-letter-receipt-race.txt)。先应用 `0015`，部署订单后再部署运营网关。回退先撤运营入口，保留已处理订单状态、内容凭据和原死信。通用跨领域死信操作和运营 Web 页面另有范围。

## 目录评分基线和应用回滚

- 复审基线 `6a32b65`。上节记载的是开发库验证。尚未发布的 `0010` 采用本节口径，旧版 `0009` 的精确指纹兼容继续适用。[迁移](../../../services/product/migrations/0010_review_recovery.up.sql)
- 商品页头和搜索以目录已有均分及数量为基线。目录有计数时，以均分乘计数作为基线权重，只增加有订单行且审核通过的公开评价。旧的无订单行内容可能已经计入目录聚合，保留显示但不会再次加到目录。目录计数为零时，商品汇总从全部实际可见的评价起算。公开评价区始终以实际可见行统计数量、均分和星级分布，目录没有逐星原始数据时不推算分布。零基线时两处使用相同样本，目录评分字段按原精度存一位小数。
- 上线时暂停评价写入，完成 `0010` 后恢复。裁决更新评价时，数据库触发器在同一事务内锁定商品行并累计真实星级点数。应用可回退到 `20133f3`，保留本版迁移器、`0010` 及触发器，旧版本裁决仍维护汇总。先前只用于开发测试的 `0010` 应使用全新临时库复跑。
- 源码提交 `ad8add0`。定向编译及串行 MySQL 竞态集成通过。两种 `0009` 升级均验证目录 `4.8/120` 与已有订单评价的合并、零基线历史行纳入汇总、未知指纹拒绝及审计保留。当前裁决与 `20133f3` 的裁决 SQL 同时通过三条订单评价后，页头和搜索为 `4.7/123`，公开区为实际五条评价和 `2.8` 分。重放、驳回与强制汇总失败分别验证计数和事务边界。商品临时库启动偏慢，最终在同轮完成，使用已有内存盘和共享 Go 缓存。[定向短测](../../../eval/verification/2026-11-18-buyer-review-rating-baseline/01-short.log) · [MySQL 竞态集成](../../../eval/verification/2026-11-18-buyer-review-rating-baseline/02-mysql.log) · [运行参数](../../../eval/verification/2026-11-18-buyer-review-rating-baseline/testkit-tmpfs.diff) · [源码指纹](../../../eval/verification/2026-11-18-buyer-review-rating-baseline/source.sha256)

## 真实 RocketMQ 与运营链路

隔离 Compose 的 `20133f3` 版本执行了商家发货、买家收货、提交待审评价、同键重放、拒绝重复订单行及真实 RocketMQ 更新订单。运营登录探针的状态码期望由 201 修正为 200，随后验证可查看审核队列、同键裁决和公开读取。最新评分和死信恢复另有定向回归。[交易与事件投影](../../../eval/verification/2026-11-18-go-platform-compose/review-compose-after-all-leases.txt) · [运营复测](../../../eval/verification/2026-11-18-go-platform-compose/review-compose-admin-finish.txt)。
