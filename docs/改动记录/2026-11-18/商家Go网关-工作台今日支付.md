# 商家 Go 网关：工作台今日支付

**计划。** 基于 `4107606` 接通 [M-DASH-01](../../platform/05-商家端接口.md#2-工作台与数据)。验收标准：工作台只读会话所属店铺已确认的支付；北京时间零点、近 14 天和昨日同时段使用同一截止时刻；有数据的零显示为零，缺数据或零基数的变化显示不可用。延续[订单关单与支付同步裁决](Go订单关单与支付同步裁决.md)的支付时间事实；[工作台待办](商家Go网关-工作台待办.md)是独立接口。

**实现。**

- [订单 RPC](../../../api/idl/order.thrift)按店铺子单计数和汇总 `pay_cents`（分）：只采纳具有已确认 `paid_at` 且状态为 `paid/shipped/completed` 的记录。创建时间、商家结算额和退款额不参与；已退款仍计入原始支付额，买家隐藏订单也不改变统计。支付确认异步到达时，在下一次查询回补原支付日期；查询时点与事件最新进度不同。
- [分片查询](../../../services/order/internal/service/shop_paid_today.go)以北京时间（UTC+8）切日，UTC 毫秒入参对齐订单的 UTC `DATETIME(3)`。趋势是最早日零点至本次截止时刻的左闭右开区间，固定 14 点，历史各天为整天，今日为截至当前，无单日补零。昨日同时段另取昨日零点至本次截止时刻回推一天的同类区间，正好零点时两个同时段都为空。
- [索引迁移](../../../services/order/migrations/0014_shop_paid_today.up.sql)覆盖 64 个分片，按 `(shop_id, paid_at)` 限定索引范围，索引额外包含状态和金额。每个物理库一条 `UNION ALL`，每分片最多返回 15 个汇总行（昨日最多两组），全次查询限 2 秒，出错不返回部分统计。范围有界，耗时仍随该店窗口内索引记录数增长；分库时各库分别读取，不提供跨库全局快照。
- [网关](../../../gateways/merchant-gateway/dashboard_today.go)检查 `dashboard.view`，只取验签会话中的店铺；变化率为 `(今日 - 昨日同时段) / 昨日同时段`，各指标的基数为零时独立返回 JSON `null`。访客、转化及两者的变化均返回 `null`，没有接入真实访问计数；`updated_at` 为统计截止时刻。
- [商家首页](../../../web/apps/merchant/src/routes/_app/index.tsx)按北京时间展示更新时点。平台公告单独复用需要 `messages.view` 的 `GET /messages?type=platform`：有送达本店的平台消息才展示最近三条，无消息省略区块；公告查询失败仅在公告区展示错误。没有新增公告发布、分析接口或模型调用。

**回归。** Go 使用 `GOCACHE=/tmp/voyacart-gocache GOPROXY=off`。Kitex 首次生成因临时目录绝对路径解析失败（[原始输出](../../../eval/verification/2026-11-18-merchant-dashboard-today/kitex-first.log)），在临时目录用相对 IDL 路径重试通过（[生成日志](../../../eval/verification/2026-11-18-merchant-dashboard-today/kitex.log)）。[相关 Go 短测](../../../eval/verification/2026-11-18-merchant-dashboard-today/go-short.log)和[静态检查](../../../eval/verification/2026-11-18-merchant-dashboard-today/go-vet.log)通过；[商家前端测试](../../../eval/verification/2026-11-18-merchant-dashboard-today/web-test.log) 22/22 通过，商家与共享契约类型检查以及[商家前端构建](../../../eval/verification/2026-11-18-merchant-dashboard-today/web-build.log)通过。前端测试有 jsdom 滚动提示，构建有分块体积提示，均未导致失败。

**真实依赖与效果。** 用 testcontainers 临时 MySQL 8.4 应用迁移，跨分片、错店、已发货/完成、买家隐藏、零值订单、无支付时间、确认前状态、14 日边界和北京时间零点均通过；原支付确认事件回归也通过。[MySQL 日志](../../../eval/verification/2026-11-18-merchant-dashboard-today/mysql.log) · [命令与退出状态](../../../eval/verification/2026-11-18-merchant-dashboard-today/checks.txt) · [源码指纹](../../../eval/verification/2026-11-18-merchant-dashboard-today/source.txt)。网关验收用真实 HTTP 路由和 RPC/会话替身，前端用 jsdom；未做浏览器、真实网关、Kitex、支付消息链路完整串联，也未测多物理库或大店并发。生产性能、支付事件实际延迟和公告存量未知。模型未接入，未触发 Harness 评测。

**启用、回滚及待办。** 本次仅本地提交。后续部署时先在目标订单库的全部分片执行 0014，再启用新订单 RPC；商家前端需先支持空值，再接通网关路由，仍加载旧首页的会话需刷新。仅回退业务服务时保留索引、迁移账本和当前迁移器。若整套镜像回退，须从升级前备份恢复订单库结构及迁移账本。迁移中断时先逐分片核对索引，不单独执行 down 后用旧迁移器启动。迁移不改订单事实。高流量验收前，用代表性店铺验证索引计划、查询 P95 和加索引期间的写入开销。若实时聚合触及预算，再按现有支付事实建设北京时间日聚合和日内累计，验收幂等、迟到事件回补和与订单库对账；当前未建 Redis 计数、日汇总或访客埋点。

**代码版本。** `64ecf45`（订单、迁移与 RPC）、`bef38b6`（商家网关）、`42dfa1c`（首页与契约）。原始证据留在本工作树的 `eval/verification/`，按仓库规则不入 Git。

6.2 Astra High 复审发现固定索引提示会使任一分片缺索引时整个指标不可用。已取消 SQL 强制索引，保留覆盖索引与查询预算。发布要先应用迁移、同组更新依赖，再恢复入口。已打开的旧商家页面需要刷新后才支持空值指标。
