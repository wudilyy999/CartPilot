# Go 机器号租约丢失恢复

本地隔离验收中，etcd 通信抖动后用户服务丢失发号租约。生成器正确停止发号，进程仍被标记为就绪，登录随后返回 500。[原始诊断](../../../eval/verification/2026-11-18-go-platform-compose/review-compose-buyer-gateway-diagnostic.log)。

持有机器号租约的十二个 Go 服务监听租约失效。失效后立即撤下就绪，以原停机顺序排空并退出，错误退出让运行环境重新拉起新进程。重新启动必须先取得可用租约，已失效的发号器不再使用。Compose 领域服务采用最多三次失败重启，迁移和一次性任务沿用原启动方式。[生命周期](../../../pkg/lifecycle/lifecycle.go) · [用户服务接线](../../../services/user/cmd/main.go) · [编排](../../../deploy/compose/docker-compose.platform.yml)。

测试先验证有效租约就绪，再模拟租约通道关闭，检查立即返回 503、原停机动作执行且保留退出原因。[首轮](../../../eval/verification/2026-11-18-go-platform-compose/lease-lifecycle-race.txt)暴露助手服务的绑定早于租约取得，已经移到取得之后。[复测](../../../eval/verification/2026-11-18-go-platform-compose/lease-lifecycle-retest.txt)。部署无需数据库迁移。旧版隔离实例的人工重启只用于诊断与继续验收。

续约收到 etcd 明确报告租约不存在时，立即关闭失效信号。临时通信错误仍按原本地到期界限处理。发号器在等待时钟后、返回编号前再次确认有效租约。手工撤销只在独立测试实例使用，生产停机先摘流，再释放机器号。[租约回归](../../../eval/verification/2026-11-18-go-platform-compose/lease-fencing-race.txt)。

最终复审补足进程暂停恢复的边界。发号器与就绪探针读取续约写入的保守截止时间，即使续约协程还没运行，截止时也不再就绪或发号。单测保留打开的失效通道并模拟截止时间经过，验证拒绝发号。

`bff65d7` 的 Linux 用户服务交叉编译成功。独立容器探针在容器创建时遇到 Docker 元数据目录只读，尚未运行新版真实断租到自动重启的验证。[原始输出](../../../eval/verification/2026-11-18-go-platform-compose/lease-loss-real-container-retest.txt)。

序列号和毫秒数仅在末次租约检查通过后一起提交。本地短暂失效又续租时，即使时钟回到刚发过号的毫秒也不会重复编号。

最终源码 `085c704` 的发号器、生命周期竞态短测随整仓检查通过。6.2 Astra High 对末次判断、序列状态和十二服务接线完成静态复审，未发现 P0/P1。[Go 最终原件](../../../eval/verification/2026-11-18-go-platform-compose/go-release-verified-source.txt)。
