# Go 结算批次内核

- 日期：2026-11-18（Asia/Shanghai）
- 需求：落实 [交易一致性 §6.2](../../platform/08-核心链路与一致性.md) 的完成后满七天、跳过进行中售后、运营批准后转入可提现。优先保证无法认领的历史资金不会重复释放。
- 基线：`6cb1cd6`。代码版本：`b7a7572`。独立分支 `codex/settlement-cycle`。

## 计划与实现

- [批次](../../../services/settlement/internal/service/cycle.go)：按店铺和北京时间 03:00 窗口生成不可改写的快照，空批次也保留。以订单主库的完成时间判断满七个 24 小时，恰好到期可入选；运行迟到时仍按该窗口判断成熟，记账按运行时已提交的数据计算。因账务是店铺单粒度，任一订单行存在活跃售后即暂缓整张店铺单。缺订单账本或完成、售后证据的订单单列待核。旧批次在审期间可以生成后续批次；待审占用、已批准的订单不会重复入选，被驳回的订单可在下一窗口重新核算。
- [资金池](../../../services/settlement/internal/service/cycle_pool.go)：读取该店铺待结算和可提现两个账户的完整借贷流水，逐订单归属完成入账和商家来源退款冻结（含补贴冲回），核对两类余额。平台来源的退款已在完成入账扣除，退款出账不再二次扣减。尚未释放的正净额必须全部有待结算覆盖，含未成熟、售后中及待核订单；已释放订单后续退款若侵蚀其他订单资金，报告缺口，暂不自动分摊欠账或挪用可提现填补。旧版无订单归属的转款、无法识别的调整、账实不符，均阻断该店铺而不猜测归属。
- 审核锁定原批次，重新核验整池及原订单净额、完成时间和售后事实。已冻结或缺少可信版本的店铺不可新批准；审核号、审核人、状态及借贷分录同一事务提交，原 UUID 同内容重放返回已提交结果。变化后的批次不自动改金额，可驳回后重新审阅。
- [迁移 0008](../../../services/settlement/migrations/0008_settlement_cycle.up.sql) 只增加批次及明细表，无历史回填。[旧转款入口](../../../services/settlement/internal/service/service.go) 保留 RPC 协议兼容、直接返回拒绝；通用记账也不能动商家资金或写结算专用业务类型。

## 回归与证据

- 中间版本的标准容器全包测试两次在临时库迁移阶段分别达到 10 分钟、8 分钟超时，[首轮](../../../eval/verification/2026-11-18-settlement-cycle/01-mysql/go-test.log)、[竞态轮](../../../eval/verification/2026-11-18-settlement-cycle/02-race/go-test.jsonl) 均保留为失败证据。[最终版本的标准全包轮](../../../eval/verification/2026-11-18-settlement-cycle/03-final/go-test.jsonl) 同样在迁移时达到 8 分钟超时；[内存盘补充轮](../../../eval/verification/2026-11-18-settlement-cycle/05-tmpfs-final/run-status.txt) 未完成。全包没有通过结论。
- 最终源码的 `go test -race -run '^TestSettlementCycle'` 四项通过，MySQL 8.4 临时库独立建库并执行原迁移；连接到本次验证创建的容器，仅使用 [测试连接覆盖](../../../eval/verification/2026-11-18-settlement-cycle/06-focused/fixture-overlay.diff)，没有改仓库测试配置。见 [原始日志](../../../eval/verification/2026-11-18-settlement-cycle/06-focused/go-test.jsonl) 和 [源码指纹](../../../eval/verification/2026-11-18-settlement-cycle/06-focused/source-tree.txt)。
- 重复触发与并发审核：四次生成共用一个批次，四次同原号审批只写 7,400 分一笔，待结算 10,550 → 3,150、可提现 0 → 7,400；另一店铺仍为 500 / 0。覆盖满七天、晚 1ms、跨窗口、活跃售后、完成或账本待核、冻结店铺、原号跨店复用及旧接口封禁。
- 回滚与隔离：重新打开售后、缺权威检查、退款改变金额均不能批准；注入分录写失败后审核状态、原操作号、余额同时复原。退款欠账先使待结算降为 −1,000 分，混入成熟和未成熟资金后账面回到 500 分、仍无法覆盖 1,500 分保留额；旧转款无法归属时阻断该店铺并保留 1,800 / 100 分余额。
- 编译与短测：`go test -short -p 1 ./services/settlement/... ./api/gen/settlement/... ./gateways/admin-gateway ./gateways/merchant-gateway` 通过；[原始输出](../../../eval/verification/2026-11-18-settlement-cycle/04-build/go-test.log)。

## 真实外部链路与效果验收

尚未生产联调，也未开放批次 RPC、调度或运营路由。受测边界是临时 MySQL 内的真实分录、锁、回滚和余额；订单／售后事实由测试夹具提供。生产吞吐、时延、受阻店铺数均未知。

生产接线条件：

1. 按店铺和完整订单号，从订单主库取得明确的 `completed_at`；不得以支付时间、分录写入时间、最近一页或消息消费时间代替。
2. 权威售后检查须覆盖订单所有行，以及关闭后可再发起、拒绝后可介入的路径；还需确认上游已受理的退款已经反映到结算冻结流水。店铺冻结、售后新建／重新激活、未入账退款需与资金写入排序，并保持保护直到结算事务提交；查一次 RPC、读异步投影或仅检查现有退款冻结均不满足。当前没有这个生产适配。
3. 对历史转可提现、无法解释的分录和退款欠账，先按原流水审计确定订单归属及已转金额，核完余额后再设计受审回填。不能按余额或先后顺序推断、删除历史分录或强开店铺。缺失证据的订单继续待核；有旧转款风险的店铺继续整体禁用。
4. 权威适配和回填经过跨服务并发验收后，再接北京时间 03:00 的逐店调度、运营审阅权限与原请求号对账，按主控归并路由。现实现按店铺索引完整扫描两类流水，接线前要用最大店铺的流水规模验证锁占用、超时和分录金额上限。

启用与回滚：本次新逻辑没有启动入口，也无需改环境变量。可先部署表结构和旁路封禁。出现问题按批次、原审核号、分录对账并保持禁写；已审核场景保留表和分录，不能执行下迁移或恢复旧直接转款入口。首版允许空库下迁移的说明已被下述审阅修复取代。

## Astra High 审阅修复

本轮基线为 `5e9c4b5`，生产源码提交为 `0231314`。目标是修复已释放订单的退款顺序、记账的账户锁顺序，以及降迁时的资金凭据保留。

- 售后先锁住待结算和可提现，再按店铺、订单、批准状态和无待核原因的明细核对已释放事实。审批与退款争用同一组账户锁，退款读取审批提交后的实际明细。已释放订单先用可提现，不足再用待结算，最后形成待结算欠款。未释放订单和佣金补扣仍沿用原分配，资金池缺口继续阻断批次。见 [退款资金路径](../../../services/settlement/internal/service/aftersale.go)。
- 记账先按账户身份取得参与分录的锁。同店待结算、可提现、冻结在共享的平台账户之前，各平台账户也有固定顺序。已有的余额预锁按同一顺序。随后按原业务顺序写分录、生成指纹。修复范围是结算服务记账中的账户锁反序，业务行、索引和跨服务事务仍需各自验收。见 [记账路径](../../../services/settlement/internal/service/service.go)。
- 0008 下迁移始终返回 SQLSTATE `45000`，保留批次、订单归属和审核记录。回滚程序版本时保留 0008 表结构；生产启用条件沿用上文。见 [下迁移](../../../services/settlement/migrations/0008_settlement_cycle.down.sql)。

### 本轮验证

- 复用上轮创建的隔离 MySQL 8.4 容器和共享 Go 缓存。每个用例独立建库、执行迁移。订单与售后事实仍由测试夹具提供。专项竞态测试 12 项通过。见 [原始日志](../../../eval/verification/2026-11-18-settlement-cycle/07-astra-p1-mysql/go-test.jsonl) 和 [短测日志](../../../eval/verification/2026-11-18-settlement-cycle/08-astra-p1-short/go-test.log)。
- 从真实审核分录开始，A 释放 1,000 分后并发冻结 300 分退款。退款借方为可提现，余额为待结算 1,000 分、可提现 700 分。B 下一窗口批准后为 0 / 1,700 分。既有欠账和资金池缺口用例也通过。
- 在 InnoDB 中观察同店普通入账、同店部分退款佣金补扣、跨店补贴入账的实际锁等待，确认共享收款账户没有被等待商家余额的普通入账提前占用。三路完成后，佣金补扣的分录顺序及指纹与原版本一致。
- 对空批次表和已有两笔批准分录的库分别执行 0008 下迁移，两次均返回 `45000`。已批准批次仍可按原审核号查询，分录和余额核对通过。

- 前三项修复的全包补跑在 `TestOrderCompletedEvent` 建立临时库连接时达到 5 分钟超时，已完成 17 个顶层用例。保留 [全包原始日志](../../../eval/verification/2026-11-18-settlement-cycle/09-astra-p1-full/go-test.jsonl)，全包没有通过结论。

## Astra High 复审补修业务号并发

源码提交 `8fa8b97`。复审确认前三项处理后，发现原记账路径在账户锁前查业务号，两个请求可能同时查空。晚到事务可能在写分录时撞唯一键。其账户集合与前一请求不重叠时，账户锁也无法仲裁。

在原事务内先插入 `journal_batch` 业务号，再取得需要的账户锁并按原顺序写分录。撞唯一键后以 READ COMMITTED 重读同一业务号，比较已提交的指纹。同内容返回 `Applied=false`，异内容返回 `PAYLOAD_MISMATCH`。无法按业务号找到原单时保留原数据库错误。余额、分录和占位同事务，失败一起回滚。0008 up 的内容指纹与基线一致，生产批次仍未接权威写入。见 [源码](../../../services/settlement/internal/service/service.go)。

复用同一隔离 MySQL 8.4 与共享 Go 缓存，六项专项竞态测试通过。真实 InnoDB 并发用例中，同一业务号只落一笔 200 分的分录，两次同内容重放都未重记，无共同账户的异载荷被拒。另验证原事务第二条分录失败时，第一条分录和占位均回滚，等待者可以接管。经注入的跨业务主键冲突仍返回 MySQL 1062。见 [原始日志](../../../eval/verification/2026-11-18-settlement-cycle/10-journal-key-mysql/go-test.jsonl) 和 [受测源码指纹](../../../eval/verification/2026-11-18-settlement-cycle/10-journal-key-mysql/tested-tree.txt)。

## Astra High 第三轮审阅修复

本轮基线为 `75a33e9`，源码提交为 `c34b838`。

- 同业务号首个事务回滚时，多名等待者可能因 InnoDB 唯一键锁升级而遇到死锁。结算记账及审核事务现在只对事务内 MySQL 语句返回的 `1213 / 40001` 重开整笔事务，最多执行四次。每次从数据库重新读取、重新计算，并重置待返回结果。锁等待超时、开始和提交错误均按原结果返回。范围限于结算服务的记账事务，批次生成仍用原事务路径。
- 已有完成入账分录而没有载荷的历史订单，在重放指纹匹配后只回填原账可核对的实付、补贴和佣金。即使重放事件带了运费，退款仍以原实付为分母。新入账继续按原规则保存事件运费。
- 无迁移与配置变更。生产批次写入仍封闭，既有启用与回滚条件继续适用。

短测和两个定向 MySQL 8.4 回归通过。复用原隔离容器与共享 Go 缓存。组合回归已通过历史退款用例，随后在其他用例执行临时库迁移时达到四分钟超时。并发单测首轮使用的状态项在该实例不存在，改读 InnoDB 的 `lock_deadlocks` 计数后复测通过。见 [短测](../../../eval/verification/2026-11-18-settlement-cycle/11-astra-round3/go-short.log)、[历史退款与组合轮日志](../../../eval/verification/2026-11-18-settlement-cycle/11-astra-round3/go-test.jsonl)、[计数首轮失败](../../../eval/verification/2026-11-18-settlement-cycle/12-astra-round3-journal/go-test.jsonl) 和 [并发复测与源码指纹](../../../eval/verification/2026-11-18-settlement-cycle/13-astra-round3-journal-metrics/tested-tree.txt)。

- 首个事务的第二条分录失败后回滚，三个等待者继续争用同一业务号。InnoDB 记录两次真实死锁，最终一次入账、两次幂等，仅一笔 200 分。跨业务主键冲突仍返回 MySQL 1062。见 [并发复测日志](../../../eval/verification/2026-11-18-settlement-cycle/13-astra-round3-journal-metrics/go-test.jsonl)。
- 历史订单实付 4,800 分、补贴 1,000 分，重放带入运费 800 分后，账本仍为 `4800/1000/500`。退款 4,000 分写出补贴冲回 833 分，实付及商家余额对账通过。

## 重试耗尽的回执

账务事务确认发生死锁且四次尝试均回滚时返回 503 `ACCOUNTING_BUSY`。运营网关保存原请求号，界面允许同键重试。确实无法确认提交的旧尝试继续保留未知结果。验证强制死锁原因与四次回滚，以及网关原请求号、重新认领和未知状态保护。[回归](../../../eval/verification/2026-11-18-go-platform-compose/accounting-busy-race.txt)。

## 同实例权威写入、运营查询和账单核对

本轮从独立 checkout 的 `3f3ba19` 接线，源码提交为 `f1c1008`。验收目标是按北京时间 03:00 的窗口为同店生成一次快照，审核原单只转账一次。冻结、新售后、重新激活及未入账退款必须在审批提交前与释放资金排序。提现审核通过后保持冻结，通道账单差异只供核查。

### 实现

- [权威适配](../../../services/settlement/internal/service/cycle_mysql.go)在同一个 InnoDB 事务中锁定商家主库店铺行，用完整店铺单号从订单主表获取完成时间并匹配入账金额。结算事务单独使用 REPEATABLE READ，先取齐本地资金账户写锁再建立账本快照。店铺状态投影仍须有有效版本。
- [售后迁移 0006](../../../services/aftersale/migrations/0006_settlement_order_lock.up.sql)增加 `(order_no, status)` 索引。按整张店铺单锁索引范围，覆盖首张售后的插入和旧售后状态变更。支付主库同交易的支付和退款记录也持锁到结算事务结束。已退款售后必须对应支付退款、结算冻结及出账记录。无法归属到售后和分录的支付退款会暂缓同交易的可结算订单。审批重新执行这些检查。锁行为依据 [MySQL InnoDB 语句加锁规则](https://dev.mysql.com/doc/refman/8.4/en/innodb-locks-set.html)。
- [批次入口](../../../services/settlement/internal/service/cycle_rpc.go)提供运营列表、明细分页、手工补跑当前窗口、通过／驳回和按原审核号核对。进程通过既有 etcd 选主每分钟检查一次最新已开启窗口，逐店提交。当前窗口内失败的店铺留待下一轮，跨日后处理最新窗口。审核通过状态、原 UUIDv4 和借贷分录同一事务提交。已提交结果支持同请求重放，驳回无分录。手工生成和调度共用店铺／窗口唯一键。
- [支付账单核对](../../../services/settlement/internal/service/payment_bill.go)比较运营提供的整日通道成功账单、支付主库当日成功单和 `payment_received` 分录。返回通道缺单、平台缺单、金额／流水号差异及账本不符。按北京时间日界切分，单通道双方各最多 3,000 单，超限报错。缺少账单由调用方先解决，空明细仅代表已经确认的空账单。结果不触发补单、退款或资金调整。
- [提现及入账边界](../../../services/settlement/cmd/main.go)保留提现审核与历史 `paid` 查询，移除仅凭提现 ID 即可记打款的内部方法。批准后的新提现保持 `approved` 与冻结余额。旧支付到账、订单完成记账 RPC 返回拒绝，消息消费者仍走原领域记账；`payment_received` 也纳入通用记账的保留业务类型。

### 接线、启用和回滚

- 运营网关用现有 settlement 运营密钥转发 [六个 IDL 方法](../../../api/idl/settlement.thrift)。网关校验财务读写权限，向审核接口传已认证运营人及原审计 UUIDv4。收到提交结果未知时按原号查询，这时应保留原号。切换批次写入开关后，已提交结果仍可查询。网关路由、菜单和 Compose 配置由主代理接线。
- 部署先应用 settlement 0008 与 aftersale 0006。结算数据库用户保留本库写权限，另外需要同一 MySQL 写主库上的列级 SELECT。商家 `merchant_db.shop` 读取 `id,status,state_version`，订单 `order_db_0.shop_order_00…63` 读取 `order_no,shop_id,trade_no,status,completed_at,pay_cents,platform_subsidy_cents,commission_cents,shipping_cents`，售后 `aftersale_db.aftersale` 读取 `as_no,order_no,shop_id,trade_no,status,amount_cents`，支付 `payment_db.payment` 读取 `payment_no,trade_no,status,channel,channel_txn_no,amount_cents,paid_at`，以及退款 `payment_db.refund` 的 `refund_no,payment_no,trade_no,aftersale_no,amount_cents,status`。账单核对只需要相应支付表和本库账本读权限。
- `VC_SETTLEMENT_CYCLES_ENABLED` 默认关闭。验明这些表是实际写入的主表、生产账号列权限可用、存量账本已核对且大店验证通过，再设为 `true`。启动检查核实同实例表、InnoDB、主库及售后索引。回滚先关闭开关，保留 0008 和资金凭据。停止批次写入后可以撤销跨库 SELECT 并降掉售后附加索引。账单核对继续需要支付表权限。
- 订单拆分到独立实例或权威库独立部署时保持关闭。届时需要可延续到记账提交的跨服务保护并做并发验收。旧转可提现、无法归属的分录和欠账仍须人工核验，批次不会自动回填或分摊。

### 本地验证

- Docker 恢复后仅新建本任务独占的 MySQL 8.4 容器。用 [测试连接覆盖](../../../eval/verification/2026-11-18-settlement-close/fixture-overlay.diff)接入，复用仓库真实迁移，保留[镜像指纹](../../../eval/verification/2026-11-18-settlement-close/10-mysql-image.txt)及[受测源码指纹](../../../eval/verification/2026-11-18-settlement-close/tested-source.txt)。跨库专项用迁移后的主表和测试数据，未使用线上数据库。阶段失败保留为[原生下载超时](../../../eval/verification/2026-11-18-settlement-close/01-native-mysql-download.log)、[首次编译](../../../eval/verification/2026-11-18-settlement-close/02-first-build.log)、[首次容器库缺失](../../../eval/verification/2026-11-18-settlement-close/04-mysql-first.jsonl)及[夹具缺接收字段](../../../eval/verification/2026-11-18-settlement-close/06-mysql-focused.jsonl)。
- [专项竞态复测](../../../eval/verification/2026-11-18-settlement-close/07-mysql-focused.jsonl)三项通过。模拟本地投影滞后时，主库已冻结即阻断；审批持锁时，另一连接的冻结店铺、插入首张售后、重新激活售后、新增退款分别等待超时。已有进行中售后与无归属退款不入批，达到七天的合格订单只入一批。重复调度和手工生成共用快照。审批一次转出 2,800 分，之后 200 分退款从可提现扣减，待结算保持 2,000 分。账单差异与提现保持冻结的回归也通过。
- [相关 Go 包短测与竞态检查](../../../eval/verification/2026-11-18-settlement-close/14-go-short-race-final.log)与 [go vet](../../../eval/verification/2026-11-18-settlement-close/15-go-vet-final.log)通过。

- [首次全包回归](../../../eval/verification/2026-11-18-settlement-close/11-mysql-settlement-full.jsonl)发现原审核号重放漏返回明细，已恢复原行为。另一个失败 `TestOrderCompletedWithoutSubsidyBalance` 在 [3f3ba19 基线](../../../eval/verification/2026-11-18-settlement-close/13-baseline-subsidy.jsonl)复现。测试向商家待结算走通用记账，原有权限护栏返回 `PERMISSION_DENIED`，该用例仍预期 `INSUFFICIENT_BALANCE`。 最终按原包运行 `go test -race -count=1 -timeout=4m -skip '^TestOrderCompletedWithoutSubsidyBalance$'`，其余 36 个顶层测试全部通过，含审核重放与降迁保护。见[最终实库日志](../../../eval/verification/2026-11-18-settlement-close/16-mysql-final-except-known-baseline.jsonl)。

### 真实外部链路与效果验收

本轮未使用收单或出款通道凭证。账单下载、来源认证、留档、自动对账调度及补单或退款工作流尚未接线。出款仍需已审核收款账户、发起幂等单号、可信通道回执与查单、失败和未知结果恢复、出款前冻结／退款授权排序，以及实际通道清算的合并验收。既有提现申请继续使用店铺投影，正式出款前必须解决其与冻结、售后之间的权威排序。跨库网关和 Compose 联调、生产规模下间隙锁开销、最大店铺锁持有时间、账单扫描成本及吞吐均未知。邻接售后索引范围可能发生锁等待，同交易未对账的支付退款也会暂缓其他店铺单。

## 售后期限、批次暂停和提现冻结

本轮基线为 `f1ce621`。源码随本记录同提交，验证对应[源码指纹](../../../eval/verification/2026-11-18-settlement-safety/tested-source.txt)。

- 买家资格和批次共用现有 15 天申请期。买家在截止时刻仍有资格，批次北京时间 03:00 窗口须严格晚于该时刻。审批用原批次窗口重核，旧七天批次若不满足条件，保持原待审金额，运营可驳回后由后续窗口重算。已批准历史批次按原单查询和对账，后续退款沿用既有记账规则。本轮沿用待业务确认的佣金口径，退款时佣金由商家承担。[共用期限](../../../pkg/aftersalepolicy/window.go) · [生成与复核](../../../services/settlement/internal/service/cycle.go)。
- 商家拒绝的售后单仍可申请平台介入，现有流程没有介入截止时间。批次将相应店铺单标为 `appealable_aftersale`，直到售后终结或退款凭据满足要求为止。同单有进行中售后时优先显示进行中。无后续操作的拒绝单会持续暂缓，解除条件需要业务确认。[售后权威读取](../../../services/settlement/internal/service/cycle_mysql.go)。
- 同一写主库模式下，新提现申请和新通过审核在本地资金事务内持有商家主库店铺共享锁，与冻结写入排序。冻结期间可查原单、同号重放和驳回，已经通过的提现继续冻结。旧行为允许对已受理冻结单新增通过，现改为营业时才可新增通过。本地店铺投影缺失或版本无效时，拒绝新提现和新审批。[提现申请](../../../services/settlement/internal/service/service.go) · [提现审核](../../../services/settlement/internal/service/withdrawal_review.go)。
- 调度持续处理同轮其他店铺，单店失败保留原警告，并在轮末返回含生成和失败家数的错误。失败店铺在同窗续跑，跨日仍处理最新窗口。[调度](../../../services/settlement/internal/service/cycle_rpc.go)。

### 启用与回滚

- 在 `VC_SETTLEMENT_CYCLES_ENABLED=true` 时，设 `VC_SETTLEMENT_CYCLES_PAUSED=true` 并重启全部结算实例，可暂停调度、手工生成和新批次通过。列表、明细、原审核号、已提交审核重放和驳回仍可用，提现继续查同主库权威状态。恢复时清除暂停值并重启。初次启用仍需核验实际跨库写主库、索引与列权限。
- 如需撤销跨库权限，按此前停用流程关掉启用开关，并保留迁移和分录。停用后提现只按本地店铺投影判断，缺少与商家主库冻结的事务排序。暂停批次适用于保留同主库提现保护的场景。

### 验证

- `f1ce621` 的补贴专项复现 `PERMISSION_DENIED`。原用例用通用记账向商家待结算转账，先触发已有权限护栏。将贷方改为允许使用的平台佣金后，验证到 `INSUFFICIENT_BALANCE` 并核对失败前后余额，领域订单正常入账与负补贴余额的断言均保留。[基线原始日志](../../../eval/verification/2026-11-18-settlement-safety/01-baseline-subsidy.jsonl) · [修复后首轮](../../../eval/verification/2026-11-18-settlement-safety/02-focused-mysql.jsonl)。
- 首轮修复后，串行 MySQL 专项 10 项通过。补充旧七天待审批次回归后，结算与买家、商家、运营网关 Go 竞态短测通过。实库竞态首轮在订单临时库迁移时达到 150 秒上限，尚未进入批次断言。[短测日志](../../../eval/verification/2026-11-18-settlement-safety/04-go-short-race.log) · [实库超时日志](../../../eval/verification/2026-11-18-settlement-safety/03-focused-mysql-race.jsonl)。
- 串行 MySQL 8.4 竞态复测 10 项全部通过。覆盖完成 8 天和 15 天截止边界、旧待审批次拦截、可介入拒绝单、批次暂停与原审核号重放、单店失败调度回执、主库冻结且投影滞后、不同审核决定的余额检查，以及补贴余额断言。[最终实库日志](../../../eval/verification/2026-11-18-settlement-safety/05-focused-mysql-race-retry.jsonl)。
- 本轮验证使用隔离的 MySQL 测试库和 Go 短测。真实收款、退款账单、出款及主代理的部署接线另行验收，生产效果未知。
