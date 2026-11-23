# Go 商家秒杀报名与运营审核

2026-11-20，Asia/Shanghai。任务分支 `codex/close-merchant`，基线 `be05c50`，本功能代码 `b6048c4`。

## 实现

商家端按当前登录店铺查询场次和报名历史。场次分页显示服务器时间、报名截止和本店报名数。运营场次详情新增独立的报名分页，已有活动游标继续用于库存预热。运营审核的驳回理由随报名返回。

提交时从商品域读取本店在售 SKU、现价、商品和规格快照，校验活动价与数量。营销库的请求号和同场有效规格分别受唯一键约束。相同请求可续跑原活动的库存划拨，竞争报名只能占用一次活动池。驳回后等待库存归还完成，新请求才可用新活动号再次报名。每次报名和裁决独立留存。历史结束场次缺少审核凭据时页面显示「历史场次已结束」，旧报名缺少原价时运营页显示「—」。

关键实现见 [营销领域](../../../services/marketing/internal/service/shop_flash.go)、[库存划拨与审核](../../../services/marketing/internal/service/flash.go)、[商家路由](../../../gateways/merchant-gateway/flash.go)、[运营路由](../../../gateways/admin-gateway/marketing.go) 及 [营销 IDL](../../../api/idl/marketing.thrift)。

## 验收

- 桌面更新中断了第一轮秒杀实库测试。保留[中断日志](../../../eval/verification/2026-11-20-merchant-flash-review/flash-db.log)。
- 恢复后，营销、商品、商家网关和运营网关通过测试夹具连接同一对临时 MySQL 8.4 和 Redis 8.2，按包串行。第一次跨包测试发现运营 Kitex 测试替身漏填必填的场次字段。补全替身后重新执行。[初次跨包日志](../../../eval/verification/2026-11-20-merchant-flash-review/targeted.log)
- 最终 11 个定向用例通过。报名用例覆盖 8 并发同键重试、异键重复报名、跨店、价格、重复驳回、退还后重新报名、历史原因及分页归属。商家 HTTP 用例验证签名身份、权限、重放及大整数 ID。运营 HTTP → Kitex 用例验证场次详情。商品快照和库存边界使用测试替身。[最终定向日志](../../../eval/verification/2026-11-20-merchant-flash-review/targeted-final.log)
- 商品、营销及三端 Go 网关短测通过。商家端和运营端 TypeScript 检查通过，运营活动组件 5 个测试通过。[Go 短测](../../../eval/verification/2026-11-20-merchant-flash-review/short-final.log) · [类型检查](../../../eval/verification/2026-11-20-merchant-flash-review/web-types.log) · [组件测试](../../../eval/verification/2026-11-20-merchant-flash-review/web-admin.log)
- 复核时原 Compose 项目 30 个容器运行，数据卷总数 53，BuildKit 缓存 705.6 MB。本轮复用已有镜像；按临时容器名称、首轮容器 ID 和测试标签复核，均已回收。共享 Go 编译缓存由主代理统一管理。[Docker 复核](../../../eval/verification/2026-11-20-merchant-flash-review/docker-final.log) · [源码 SHA-256](../../../eval/verification/2026-11-20-merchant-flash-review/source.sha256)

## 启用、回滚与待验

发布时先执行营销迁移 `0013_shop_flash`，再更新营销服务、两个网关及对应页面。商家路由沿用店铺营销 RPC 密钥配置。回滚时先停新报名写入、等待在途划拨和归还结束，备份历史记录。若同场同 SKU 已有多次报名，旧唯一键无法容纳全部记录；保留新表结构或先单独归档再评估 down 迁移。

本轮未在运行中的多服务环境部署，也未实测真实商品、库存服务贯通及生产吞吐。独立审阅由主代理安排。

## 独立审阅修正（基线 f162e26）

运营报名分页与裁决改用独立的 `flash_operations_rpc_key`；对应 secret 仅挂载给营销和运营网关。划拨中返回 `allocating`，两端展示库存划拨中，运营只能审核 pending。场次和报名页在同一可重复读快照中统计和取行。商家选规格按当前店铺检索在售商品的有效 SKU、分页返回，并以本页 SKU 集合向库存域精确取数。发布前用 platform-secrets 生成新文件，再更新服务和对应页面。

商家与运营凭据的正反向授权测试、同店检索与第二页、精确库存、划拨中拒绝审核及原报名流程已通过。[定向复测](../../../eval/verification/2026-11-20-merchant-followup/review-targeted-final.log) · [页面类型检查](../../../eval/verification/2026-11-20-merchant-followup/review-types-final.log)
