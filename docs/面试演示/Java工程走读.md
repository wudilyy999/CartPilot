# CartPilot Java 工程走读

从一次商家改价开始讲，可以把模型工具、权限、并发和审计串成一条可运行的链路。再用同键下单与库存回补展示数据库如何处理重试。下列命令可在项目根目录的 PowerShell 中执行，依赖 JDK 21。测试通过本机协议夹具向 AgentScope 返回工具调用，无需模型服务账号。

## 让商家助手提出改价，再制造一次版本冲突

```powershell
.\mvnw.cmd '-Dtest=PlatformTest#merchantAgentPriceApprovalUsesSameVersionAndLedgerAsManualEdits' test
```

测试从商家 HTTP 会话发起对话。Java ReActAgent 收到 `propose_price` 工具调用，查询商家自己的 SKU，把当前价格和商品版本记入预览。此时售价保持原值。测试再从人工批量改价入口改价，并把价格调回来。运营中的商品已经历了两次修改，批准旧提案会得到 HTTP 409。重新生成并批准提案后，人工与助手路径共用的改价方法更新售价、推进版本并写入带提案编号的价格流水。

[商家工具及批准入口](../../src/main/java/cartpilot/Assistants.java) · [价格写入](../../src/main/java/cartpilot/ProductManagement.java) · [实际 SDK 与数据库验收](../../src/test/java/cartpilot/PlatformTest.java)

## 看数据库怎样处理 48 个同时发出的下单请求

```powershell
.\mvnw.cmd '-Dtest=PlatformTest#competingBuyersWithDuplicateSubmitsConserveHotStock' test
```

24 位买家各自准备结算会话，竞争同一 SKU 的 7 件库存。每位买家并发发送两次相同请求键。成功买家的两次响应必须指向同一交易。测试按请求键查回原交易，核对失败买家订单数为零，再重复取消每笔成功订单。命令输出各请求延迟的分位数，逐请求 CSV 位于 `target/acceptance/`。两个数据库后端的实测结果均为 7 位买家成功，取消后恢复 7 件。

当前单库部署用一行数据库写锁串行化多记录事务。库存条件更新与幂等回执随订单一起提交。这个设计让故障恢复容易验证，也使无关商品的写入相互等待。谈容量时可结合 CSV 给出本机突发负载的延迟与成功数。

[交易与库存](../../src/main/java/cartpilot/Trade.java) · [短事务和幂等回执](../../src/main/java/cartpilot/Store.java) · [测量口径](../改动记录/2026-12-02/热点下单与库存守恒.md)

## 从故障中恢复读取和后台任务

```powershell
.\mvnw.cmd '-Dtest=PlatformTest#outboxReplaysOnceAfterFailureAndSearchFallsBackWhileBehind,DeadlineRestartTest' test
```

订单变更在同一数据库事务写入事件。消费者读取当前订单并更新检索表，未追平时运营查单回到源记录。测试让一次投递连续失败，修复其源记录后通过运营接口重放，核对搜索结果及重复处理的效果。另一个文件库测试打开数据库三次，让两个工作线程竞争到期任务，检查关单和收货只发生一次。

[索引消费和死信](../../src/main/java/cartpilot/OrderProjection.java) · [到期任务](../../src/main/java/cartpilot/CommerceDeadlines.java) · [恢复测试](../../src/test/java/cartpilot/DeadlineRestartTest.java)

## 在三个真实页面上串起同一笔订单

完成前后端生产构建后，执行 `node web/e2e/java-platform.mjs --pages`。浏览器通过买家短信登录添加地址并模拟支付，商家通过实时通知找到订单并发货，买家确认收货，运营检索订单、核对结算明细并批准结算。`--pages` 另行检查不需要业务参数的已登录页面。需要展示 Nginx 部署时使用 Compose 入口。

[浏览器业务旅程](../../web/e2e/order-journey.mjs) · [本地启动说明](../../README.md) · [容器部署记录](../改动记录/2026-12-02/容器部署与浏览器验收.md)

## 总价对了，为什么退款还会少 71 分？

一次同店购买含三个规格。两种旅行套装规格可用 101 分专享券，第三件商品原价购买。旧版本按全店金额分摊，让第三件商品承担了 71 分折扣。订单总价仍然正确，单独退第三件时暴露了误差。

复现用例 `PlatformTest#productScopedCouponOnlyReducesEligibleRefundableLines` 同时检查结算页明细、订单明细以及活动外商品的全价退款。讲解时可顺着 `Marketing.pricedLines` 看店铺券的适用范围、平台补贴的分摊基数，以及余数如何落到最后一条适用明细。[分摊实现](../../src/main/java/cartpilot/Marketing.java) · [失败与修复记录](../改动记录/2026-12-02/跨店优惠与支付对账.md)

## 从小规模正确性验收到 500／1000 买家压力

```powershell
./scripts/verify/capacity.ps1 -Concurrency @(500,1000) -DurationSeconds 60
./scripts/verify/mysql.ps1 -MySqlHome '本机 MySQL 目录' -Capacity -Concurrency @(500,1000) -DurationSeconds 60
```

Java 虚拟线程驱动独立业务 JAR 经真实 HTTP 执行七种负载。重点观察首次回执和原键恢复的差别、热点与分散库存受到同一全局写锁的影响、取消后的预占／释放流水，以及千条物流通知的会话与重投去重。每次独立创建数据库，保存 CSV 并复算；[完整实测结果](Java高并发实测.md)包含未满足首次预算的 MySQL 1000 档。

物流通知可先用 `PlatformTest#agentScopeLogisticsProposalNeedsApprovalAndRechecksOwnershipAndTerminalState` 展示 AgentScope 提案、用户批准和归属／终态复核，再用 `LogisticsEventsTest` 展示签名、暂停、重投、死信回滚与重开恢复。浏览器旅程也覆盖订单页开启及提醒页暂停／恢复。
