# Go 平台仲裁与退款

运营支持跨店铺查询待裁决及已裁决售后。审核原因与目标先登记在运营审计，售后服务按申请行加锁，一份售后单只能裁决一次。支持商家时关闭售后；支持买家时同步登记裁决金额、进入退款状态并建立退款 Saga，到账状态从原账务链路收敛。相同操作号只能复用相同裁决，其他申请须走独立裁决。

- [仲裁与退款](../../../services/aftersale/internal/service/arbitration.go) · [运营入口](../../../gateways/admin-gateway/domain.go)。
- [短测](../../../eval/verification/2026-11-18-go-platform-compose/arbitration-first-short.txt)已通过。MySQL 测试覆盖部分退款、同操作重放和列表，外部通道联调尚未验收。
- 启用需执行 aftersale 0005。回退先停运营裁决，保留裁决及退款流水，已完成退款不能通过回退取消。
- 代码版本 `82196f7`。
