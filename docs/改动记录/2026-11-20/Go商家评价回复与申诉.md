# Go 商家评价回复与申诉

2026-11-20，Asia/Shanghai。任务分支 `codex/close-merchant`，基线 `be05c50`。领域及网关实现 `da55426`，申诉评分回归 `03358b9`，商家网关联合用例 `b6048c4`。

## 实现

商家 `GET /reviews` 按签名会话的店铺、评分档和回复状态筛选，使用稳定排序与一致性快照返回分页、筛选总数及全店计数。`POST /reviews/:id/reply` 和 `POST /reviews/:id/appeal` 分别检查员工权限，在事务内验证评价归属、既有写入和请求号。每条公开评价可以回复一次，三星及以下可以申诉一次。买家沿用公开评价接口读取回复。

运营 `GET /reviews/appeals` 按游标读取待处理申诉，`POST /reviews/appeals/:id/decision` 校验运营权限并记录裁决身份、请求号与理由。受理申诉后商家保留记录，公开列表隐藏该评价，商品汇总在同一事务按原目录评分基线和剩余可见评价重算。重复裁决不累计扣减。原有买家评价审核请求在后续申诉隐藏后仍可重放。

关键实现见 [商品领域](../../../services/product/internal/service/shop_review.go)、[商家路由](../../../gateways/merchant-gateway/reviews.go)、[运营路由](../../../gateways/admin-gateway/review.go)、[商品 IDL](../../../api/idl/product.thrift) 和 [迁移 0016](../../../services/product/migrations/0016_shop_review.up.sql)。

## 验收

- 原始评价实库用例通过。8 个不同请求并发回复，得到一个成功写入；相同请求重放成功，改内容重用请求号被拒。跨店访问、筛选与空页、申诉评级门槛、待审队列、买家可见性和商家历史记录都在用例中核对。[首次实库日志](../../../eval/verification/2026-11-20-merchant-flash-review/review-db.log)
- 补充测试用有目录基线的商品验证申诉成功后计数、均分、点数恢复。运营网关实测查看权限、裁决权限、审核身份和原请求重放，商家网关验证权限、页面入参、幂等和字符串 ID。最终两个功能共 11 个定向用例通过。[最终定向日志](../../../eval/verification/2026-11-20-merchant-flash-review/targeted-final.log) · [Go 短测](../../../eval/verification/2026-11-20-merchant-flash-review/short-final.log) · [源码 SHA-256](../../../eval/verification/2026-11-20-merchant-flash-review/source.sha256)

## 启用、回滚与待验

评价迁移占用 product `0016`，预留 `0015` 给商品缓存。发布时先迁移，再更新商品域和网关。运营裁决复用现有评价审核 RPC 密钥。应用回退时先停止回复、申诉和裁决写入，优先保留结构与历史记录；执行 down 前须备份申诉、裁决和请求凭据。已生效的隐藏状态及评分需按业务决定是否恢复。

本轮交付的是商家页面已有接口和运营处理 API。实际运行环境未部署，真实浏览器至全链路、商品缓存联调和生产效果待验。

## 独立审阅修正（基线 f162e26）

商家评价读写限定商家服务身份，网关使用商家独立元数据及 `merchant_product_rpc_key`，与买家和运营密钥分开。申诉隐藏仍保留在商家历史中，待回复筛选、计数和按钮只允许尚可回复的评价。打包时用 platform-secrets 生成新文件，成组更新商品服务、商家网关与页面。无需数据库迁移。首轮发现断言错误类型和前端重复条件导致编译失败，已修正并分别复测。[初次后端结果](../../../eval/verification/2026-11-20-merchant-followup/review-targeted.log) · [初次前端结果](../../../eval/verification/2026-11-20-merchant-followup/review-types.log) · [最终实库与 RPC 定向结果](../../../eval/verification/2026-11-20-merchant-followup/review-targeted-final.log) · [类型检查](../../../eval/verification/2026-11-20-merchant-followup/review-types-final.log)
