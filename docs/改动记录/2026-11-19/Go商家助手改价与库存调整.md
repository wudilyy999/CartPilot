# Go 商家助手改价与库存调整

## 需求

商家经营助手完成本店规格批量改价与可售库存调整，结合商品、库存工具读取事实。确认前不写入，确认时重新核验权限、会话及商品库存快照。执行批次保持原子、幂等、可追溯。

## 实现

- 商品领域 `services/product/internal/service/agent_price.go`、库存领域 `services/inventory/internal/service/agent_stock.go` 新增保护后的预览、执行与回执 RPC。最多 100 个唯一 SKU，领域事务内复核版本和原值，更新流水、状态事件及价格增量索引。库存只修改可售，锁定与已售数量保持原有口径。
- `gateways/merchant-gateway/agent_changes.go` 与 `agent_catalog.go` 接正式商品、库存、店铺员工权限；`services/agent/proposals.go` 将确认绑定原会话和原快照。短期助手委托只能生成预览，确认与领域交易密钥独立于买家。同一提案重放读取原回执。
- 库存跨域事实由 `services/product/internal/service/agent_stock_fence.go` 持久化约束，商品事实变更遇待核对约束时返回冲突，库存终态后释放。进程中断或响应未知时后台只仲裁原库存回执，原执行期限与回执唯一键阻止迟到重复写入。旧式库存快照无商品版本时以 stale 回执收敛。
- 商家助手两种入口均按 `approvable_proposal_kinds` 展示确认按钮。共享 `ProposalCard.tsx` 保留不确定执行的同一幂等键，并在执行中只读轮询，直至终态。

## 审阅与验收

GPT-6.2 Astra High 分别审阅商品、库存、网关/会话、前端与性能优化，多轮补审。已处理必需密钥接线、商品规格版本变化和回执核对、跨域锁在进程中断后释放等问题。商品领域持久约束与故障恢复实库测试通过；过程中的连接池、过期快照及未知回执失败原始证据保留。

- [首次商品实库](../../../eval/verification/2026-11-19-merchant-perf/product-real.txt) · [首次库存实库](../../../eval/verification/2026-11-19-merchant-perf/inventory-real.txt) · [会话边界](../../../eval/verification/2026-11-19-merchant-perf/agent-domain-real.txt) · [网关权限](../../../eval/verification/2026-11-19-merchant-perf/merchant-gateway-real.txt)
- [商品事实约束与恢复实库](../../../eval/verification/2026-11-19-merchant-perf/persistent-fence-real.txt) · [买家共享确认卡测试](../../../eval/verification/2026-11-19-merchant-perf/web-buyer.txt) · [商家测试](../../../eval/verification/2026-11-19-merchant-perf/web-merchant.txt)
- [模型评测报告](../../../eval/verification/2026-11-19-merchant-perf/harness-path-redis/report.html)。首次 1499 项通过、99 项跳过，定位到离线环境未继承 Redis 二进制变量，最终通过 PATH 提供本机 Redis 8.2.11 后 1598 项全部通过，无跳过。真实模型阶段缺少 LLM_API_KEY，完整评测与跨版本收益对照未通过。隔离协议模型只用于真实 Go 链路验证。

## 启用与回滚

通过平台密钥准备命令生成新密钥，应用 product 0013、0014 和 inventory 0009。回滚前停止新助手确认，完成所有库存原键仲裁并确认 `product_agent_stock_fence` 无待核对记录，保留回执与审计流水备份。未经对账不得移除存在未决交易的约束。

## 关联版本与未完成项

实现关联 1f98b8f、4719446、e3e9080、1e895ba、1046cb0、25ef25a、c35cf9c。真实第三方模型质量与大规模跨实例故障注入仍待环境验收。批量属性补全不是本轮范围。

## 冻结次序取舍

最后一次审阅提出在商品镜像库阻塞冻结状态同步，直到已有库存回执终态。采用原确认受理时刻作为操作权限边界，库存事务可以收敛已经获准的确认。冻结不因等待库存回执而阻塞，冻结后的新确认由商家网关和商品事务拒绝。这样可保留既有店铺下架与权限裁剪的及时性。已补实际数据库中的冻结顺序回归，见 [冻结测试](../../../eval/verification/2026-11-19-merchant-perf/freeze-ordering-real.txt)。

[最终商家助手联调](../../../eval/verification/2026-11-19-merchant-perf/merchant-final.txt) 通过两规格改价、两规格库存增减、原键重放、库存变化失效及商品版本变化失效。最终 Go 运行镜像版本 c35cf9c。
