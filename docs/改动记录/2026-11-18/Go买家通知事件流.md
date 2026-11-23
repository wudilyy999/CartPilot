# Go 买家通知事件流

## 需求与计划

对照 [买家通知接口](../../platform/04-买家端接口.md) 与买家导航实际使用的 `GET /events`，接通正式站内信及提案通知。验收要求：只有本人可订阅；支持 `Last-Event-ID`、心跳和过期重置；通知提交后 Redis 暂时不可用可以重试，重试不重复追加事件。

## 实现

- notify 在创建站内信或实际更新已读状态的同一事务中写待投递事件；后台投递 Redis 后清理已投递记录。Agent 已有的事件发布器同样为买家提案变化追加通知，不改运行流本身的事件格式。
- 每个买家使用独立 Redis Stream，最多保留 1,000 条、最长 24 小时。事件只包含用于刷新站内信或提案的数据类型，不包含正文。游标失效时发 `reset`，浏览器按已有契约重新读本人数据；空闲每 15 秒发心跳。每轮输出前复查登录会话，注销后连接结束。阻塞读取使用独立 Redis 连接池。

源码：[SSE 网关](../../../gateways/buyer-gateway/buyer_events.go)、[Redis 投递](../../../pkg/buyerevents/stream.go)、[通知待投递表](../../../services/notify/migrations/0005_buyer_event_outbox.up.sql)、[通知投递器](../../../services/notify/internal/service/buyer_events.go)。

## 回归、外部链路与未完成项

- [首轮日志](../../../eval/verification/2026-11-18-buyer-go-remaining/01-http-and-outbox.txt) 中 notify 通过，网关测试因替身的指针接收器导致编译失败。修正后 [定向复测](../../../eval/verification/2026-11-18-buyer-go-remaining/02-http-and-outbox-retest.txt) 和 [全量竞态回归](../../../eval/verification/2026-11-18-buyer-go-remaining/03-race-regression.txt) 通过。
- 回环 HTTP 与隔离 Redis 验证了续传、账户隔离和异常游标重置；隔离 MySQL 与 Redis 验证了站内信真实落库、Redis 故障恢复重试和不重复投递。未使用现有业务容器或生产 MQ，未验证生产代理对 SSE 的处理或实际并发容量。原始证据和 [源码指纹](../../../eval/verification/2026-11-18-buyer-go-remaining/source.sha256) 只留在本工作区。

## 启用、回滚与版本

- 先对 notify 应用 `0005_buyer_event_outbox.up.sql`，再给 notify 配 `VC_REDIS_ADDRS` 和 `VC_REDIS_PREFIX`，与网关一致；有密码时使用 `VC_REDIS_PASSWORD_FILE`。Agent 通过现有 `VC_REDIS_ADDR` 和 `VC_KEY_PREFIX` 连同一 Redis 和前缀（默认 `vc:`）。网关可设 `VC_BUYER_EVENTS_MAX_CONNECTIONS`，默认 20000。
- 回滚可先停 notify 新事件写入，保留待投递记录供恢复。若要回退迁移，须先停写并排空投递，再决定是否清理事件表；既有站内信仍保留。回退网关后不提供通知 SSE，站内信 HTTP 读取不依赖事件流。
- 基线 `d7ac996`，本地实现 `2fbb74f`，未推送。

## Astra High 复审修复

- 基线 `e9b99cb`。初次响应、每帧通知和空闲心跳都检查该连接原登录会话。前端断流按 5 秒至 30 秒退避，同时前台页面在连续 30 秒没有刷新时回查已有的 HTTP 视图，覆盖断流和连接正常但投递暂时静默。回查范围包括个人中心、站内信、待确认提案和提醒，未打开的查询仅标记待更新。旧连接收到 401 后走买家会话退出流程。
- 启用和回滚沿用原通知接线。Agent 改用 Redis Cluster 时，网关和 notify 一并使用同一集群与前缀。网关和 notify 用多个种子识别集群。回滚时旧前端仍可主动刷新本人数据。
- 提交 `61da9cf`。[Go 短测](../../../eval/verification/2026-11-18-buyer-high-review/12-go-final-short.txt) 与 [买家前端回归](../../../eval/verification/2026-11-18-buyer-high-review/13-web-payment.txt) 通过。Docker 当前不可用，未完成带 Redis 的 SSE 复测和真实集群验收，生产回查负载未知。
