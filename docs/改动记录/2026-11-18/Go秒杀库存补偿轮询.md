# Go 秒杀库存补偿轮询

2026-11-18（Asia/Shanghai）。开发起点 `ab624ab`，修复与本记录同提交。[前次秒杀定时任务分页记录](Go运营营销回归.md#62-astra-high-复审修复)。

需求：划拨和归还补偿每轮最多处理 100 条。低 ID 持续失败时，后面的活动仍须得到处理；扫描到尾后须回头重试低 ID。

实现：[定时补偿](../../../services/marketing/internal/service/flash.go) 按活动 ID 读取最多 101 条，用第 101 条判断是否还有下一页，只处理前 100 条。即使整批失败也推进游标，读到尾后清零。游标仅在当前进程内保存，另一进程接任可从头扫描，按原活动 ID 重放数据库中未完成的意图，继续复用库存服务的幂等约定。

回归：[新增用例](../../../services/marketing/internal/service/flash_test.go) 使用 testcontainers 临时 MySQL、Redis，在库存接口模拟持续失败、响应丢失和接任。旧实现第二轮仍重试前 100 条，[按预期失败](../../../eval/verification/go-flash-transfer-progress-20261118/baseline.log)；新实现处理后续划拨和归还，绕回后完成恢复的低 ID，模拟接任后确认已归还的活动且普通库存不重复增加。`GOCACHE=/tmp/voyacart-gocache go test -race -p 1 -count=1 -v ./services/marketing/...` [通过](../../../eval/verification/go-flash-transfer-progress-20261118/marketing-race.log)，留存[源码和测试指纹](../../../eval/verification/go-flash-transfer-progress-20261118/source.txt)。

真实外部链路与效果验收：未联调实际库存 RPC 或 etcd 切主，生产轮询延迟和效果未知。启用和回滚只涉及 marketing 服务版本，无配置、迁移或数据回滚步骤。

## 后续复审

6.2 Astra High 复核了跨页与原活动号重放，发现串行库存超时会拖慢预热、预约转运等正常任务。`566cde2` 将重试划拨与归还交给独立选主的定时任务，每批仍最多 100 条，最多 8 个活动并行。正常活动的队列扫描与库存补偿分别汇总错误。库存调用失败依旧保留持久化意图。

回归覆盖正常活动扫描不会执行补偿、超过 100 条能绕回、归还成功后响应丢失与换进程续跑。第一次分离任务后原回归仍期待主任务报告库存错误，[按原断言失败](../../../eval/verification/go-flash-transfer-progress-20261118/separate-job-race.log)。改为验证各任务的错误隔离，`0005453` 再取消结束主任务中的同步归还。[营销全量竞态复测](../../../eval/verification/go-flash-transfer-progress-20261118/final-race.log)通过。真实跨实例切主与高负载恢复时长待测。
