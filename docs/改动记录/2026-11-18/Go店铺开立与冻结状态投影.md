# Go 店铺开立与冻结状态投影

接续 [商家服务复核](Go商家服务复核与邀请权限.md)。解决商家审核通过后没有买家商品店铺、本地结算遗漏历史店铺冻结，以及晚到解冻事件改写新状态。

## 实现

- [商家服务](../../../services/merchant/internal/service/service.go)在审核提交或冻结、解冻时发布同事务快照，包含店主、店名、标志和递增状态版本。已清退店铺不能通过冻结状态接口重新进入。
- [商品投影](../../../services/product/internal/service/events.go)消费开店和状态事件，创建店铺行或按较新版本更新；[商品写入](../../../services/product/internal/service/merchant.go)在开店投影未到时暂缓。老事件只允许更新还没有版本的旧状态，避免覆盖新快照。
- [结算投影](../../../services/settlement/internal/service/events.go)按版本应用店铺状态。[本地迁移](../../../cmd/platform-migrate/main.go)在同一 MySQL 实例按商家权威状态补录商品与结算端已有店铺。重复补录不会覆盖较新版本。

## 验证

- merchant、product 的真实 MySQL 竞态回归通过。第一轮 settlement 用例查询引用了过窄的测试夹具，未通过编译，修正调用后独立复跑通过。[第一轮](../../../eval/verification/2026-11-18-go-platform-compose/shop-projection-race.txt) · [复跑](../../../eval/verification/2026-11-18-go-platform-compose/shop-projection-settlement-retest.txt)
- 在隔离 MySQL 建立合成冻结店铺，迁移补录得到 `frozen:3:frozen:3`。[补录输出](../../../eval/verification/2026-11-18-go-platform-compose/shop-state-backfill.txt)

## 启用与回滚

先停商家状态与审核写入，再执行 merchant 0005、product 0007、settlement 0006，补录快照后同时启用新版生产者及消费者。历史店主关系不唯一时本地迁移失败，需人工核对。分库分实例部署要通过受控导出导入复用同一版本判定，不能直接运行同实例 SQL。商品库名称列回滚前须检查旧长度上限。消息传播仍有延迟，交易入口应保持对权威店铺状态的校验。
