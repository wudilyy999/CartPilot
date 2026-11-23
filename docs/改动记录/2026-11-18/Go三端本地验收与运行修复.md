# Go 三端本地验收与运行修复

## 运行结果

隔离 Compose 项目 `vc-platform-verify-20261118b` 启动三端 Web、各领域服务、MySQL、单节点 Redis、RocketMQ 和 etcd。验收使用合成商品、合成买家和临时运营账号。

- [容器构建日志](../../../eval/verification/2026-11-18-go-platform-compose/docker-platform-rebuild.txt)记载 Go 平台和三端 Web 镜像构建通过。
- 首次启动发现 MySQL 临时初始化套接字先就绪，改为 TCP 执行已认证的查询。后续发现消息节点在默认 1280 MB 上限内被 OOM 终止，调整默认上限为 2 GB。默认可通过 `VC_ROCKETMQ_MEMORY_LIMIT` 配置。[首次故障](../../../eval/verification/2026-11-18-go-platform-compose/compose-retest-migrate-error.txt) · [消息节点故障](../../../eval/verification/2026-11-18-go-platform-compose/compose-dependencies-error.txt) · [重试启动](../../../eval/verification/2026-11-18-go-platform-compose/compose-after-broker-budget.txt)
- [买家真实链路](../../../eval/verification/2026-11-18-go-platform-compose/buyer-compose-e2e-first.txt)覆盖本地验证码登录、地址、商品、运费、同键唯一建单、无凭证拒绝付款、GET 确认页无副作用、模拟支付回调推进订单。隔离数据库确认该规格库存结果为 [99 件可售、0 件预占、1 件已售](../../../eval/verification/2026-11-18-go-platform-compose/buyer-compose-inventory-settled.txt)。
- [运营真实查询](../../../eval/verification/2026-11-18-go-platform-compose/admin-e2e-retest.txt)覆盖管理员首次登记、TOTP 登录、会话、跨店入驻和商品审核列表。首次探针误用店铺列表状态，改为页面实际传参后通过。

## 启用与边界

`make platform-up` 先构建新镜像、停止同项目入口与旧写入，再执行迁移和启动。手工部署也要成组停旧 Merchant、Product、Marketing 和买家网关／模拟支付，核对店铺状态版本后再恢复写入。迁移检测到未知旧库、部分应用或投影领先会显式失败。回滚须停写并核对备份及历史迁移。

验收使用本地验证码和模拟支付。真实短信、真实支付或打款、外部承运商、模型效果、生产规模和 Kubernetes 上线仍需相应环境。首轮整仓竞态验证中曾遇到测试库断开、夹具编号问题和增量编译读取变化中的源码，原始日志保留，不能把该轮结果算作全通过。

关联 `5203b64`、`6109538`、`c1dcc94`、`16325a9`、`8d1d867`。

## 付款续接与全量检查

在 `f0e4226` 的隔离 Compose 项目中，续付探针首次把原单复用的 HTTP 200 错当作新建的 201。[失败原件](../../../eval/verification/2026-11-18-go-platform-compose/buyer-compose-e2e-retest.txt)保留，按现有合同修正后，[同一支付单续签、确认与消息收敛通过](../../../eval/verification/2026-11-18-go-platform-compose/buyer-compose-e2e-resume-retest.txt)。即时规格库存快照为 97 件可售、1 件预占、2 件已售，预占来自较早未完成的隔离探针订单。[库存快照](../../../eval/verification/2026-11-18-go-platform-compose/buyer-compose-inventory-resume-retest.txt)。

`566cde2` 的 [整仓 Go 短竞态检查](../../../eval/verification/2026-11-18-go-platform-compose/go-short-active-source.txt)、[静态检查](../../../eval/verification/2026-11-18-go-platform-compose/go-vet-active-source.txt)、[编译](../../../eval/verification/2026-11-18-go-platform-compose/go-build-active-source.txt)通过。真实全量订单竞态测试在临时数据库执行分片迁移期间到达十分钟上限，保留[原始输出](../../../eval/verification/2026-11-18-go-platform-compose/core-domains-race-final.txt)。三端与 API 包已有测试共 73 项通过，模拟服务和 UI 包没有测试文件，重跑时允许空包退出。[前端原始结果](../../../eval/verification/2026-11-18-go-platform-compose/serial-workspace-tests-retest.txt)。

商家首个入驻账号可用 `platform-merchant-account` 建立，密码读取独立文件。CLI 只用于可信主机，不对外开放。实现版本 `9bdeb02`。

## 当前三端隔离复验

`566cde2` 的隔离 Compose 更新通过[镜像构建](../../../eval/verification/2026-11-18-go-platform-compose/compose-active-source-build.txt)、[数据库迁移](../../../eval/verification/2026-11-18-go-platform-compose/compose-active-source-migrate.txt)和[全部入口就绪](../../../eval/verification/2026-11-18-go-platform-compose/compose-active-source-up.txt)。[买家](../../../eval/verification/2026-11-18-go-platform-compose/buyer-compose-active-source.txt)通过续付、通知和订单状态，[商家](../../../eval/verification/2026-11-18-go-platform-compose/merchant-compose-active-source.txt)通过登录、订单查询与两张库存卡，[运营](../../../eval/verification/2026-11-18-go-platform-compose/admin-compose-active-source.txt)通过 TOTP 与真实读接口。数据来自隔离夹具。

`4107606` 的[整仓 Go 短竞态、静态检查及编译](../../../eval/verification/2026-11-18-go-platform-compose/final-go-checks.txt)和[前端 73 项测试](../../../eval/verification/2026-11-18-go-platform-compose/final-web-tests.txt)通过；其后结算待审数的[定向测试](../../../eval/verification/2026-11-18-go-platform-compose/merchant-todos-finance-race.txt)通过。

## 订单评价和最新前端检查

三端和 API 包的[测试共 76 项](../../../eval/verification/2026-11-18-go-platform-compose/ops-reviews-web-test.txt)通过。三端[生产构建](../../../eval/verification/2026-11-18-go-platform-compose/ops-reviews-web-build.txt)和[类型检查](../../../eval/verification/2026-11-18-go-platform-compose/ops-reviews-web-typecheck.txt)通过，构建器提示仍有超过 500 kB 的资源分包。

订单全包复测改用临时 MySQL 内存盘，发货截止、跨分片工作台统计、运营主库查询运行通过，末段发生临时数据库连接中断。[全包原始失败](../../../eval/verification/2026-11-18-go-platform-compose/order-tmpfs-race.txt)。[定向复测](../../../eval/verification/2026-11-18-go-platform-compose/order-shipment-close-review-targeted.txt)通过评价事件和店铺发货，随后关单夹具迁移达到用例所在进程的十分钟上限。两轮均不能视为整仓集成通过。

新版本 20133f3 的[买家网关复测](../../../eval/verification/2026-11-18-go-platform-compose/buyer-order-line-gateway-retest.txt)覆盖例外输入、归属、售后期限、订单行直查、评价重放及助手会话。

## 评价和交易的三端真实链路

常规镜像构建途中因本机资源压力和源码继续更新被中止。改用已验证的 `566cde2` 基础镜像，替换 `20133f3` 修改的九个 Go 程序及迁移，限定在现有隔离项目。三端页面镜像各自构建通过。该轮真实验证只通过三端反向代理调用 HTTP，前端界面由单独前端测试覆盖。[程序版本](../../../eval/verification/2026-11-18-go-platform-compose/compose-review-overlay-source.txt) · [编译](../../../eval/verification/2026-11-18-go-platform-compose/compose-review-overlay-binaries.txt) · [镜像](../../../eval/verification/2026-11-18-go-platform-compose/compose-review-overlay-build.txt) · [迁移](../../../eval/verification/2026-11-18-go-platform-compose/compose-review-overlay-migrate.txt)。

- Broker 初期路由请求超时，原 2 GiB 容器发生 OOM。隔离容器临时调到 2.5 GiB 并按依赖顺序重试。若干旧进程发号租约已失效且仍报告健康，分别重启后恢复。仓库新增租约失效摘流和退出处理。旧版本容器恢复过程无需改项目默认内存配置。[启动超时](../../../eval/verification/2026-11-18-go-platform-compose/compose-review-overlay-retry-up.txt) · [中断证据与恢复](../../../eval/verification/2026-11-18-go-platform-compose/compose-review-overlay-broker-memory-probe.txt) · [剩余租约恢复](../../../eval/verification/2026-11-18-go-platform-compose/compose-review-overlay-remaining-lease-recovery.txt)。
- [买家和商家验收原件](../../../eval/verification/2026-11-18-go-platform-compose/review-compose-after-all-leases.txt)覆盖商家验证码和选店、同键下单、模拟续付、实际发货和买家确认、评价资格、重复评价拒绝、待审隐藏及真实 RocketMQ 投影。探针曾把运营登录期望为 201，实际合同为 200，首个文件保留该失败。[运营后续复测](../../../eval/verification/2026-11-18-go-platform-compose/review-compose-admin-finish.txt)通过 TOTP、按完整订单号脱敏核对、提现与售后入口、评价审核重放及公开显示。
- 最新源码另外以临时 MySQL 验证[评价原投递与消费内容凭据](../../../eval/verification/2026-11-18-go-platform-compose/review-dead-letter-receipt-race.txt)，以相同真实数据库类型验证[新旧迁移和目录评分](../../../eval/verification/2026-11-18-buyer-review-rating-baseline/02-mysql.log)、[账务并发接管](../../../eval/verification/2026-11-18-settlement-cycle/13-astra-round3-journal-metrics/go-test.jsonl)。这些属于各领域定向回归。隔离 Compose 真实交易证据对应该轮程序版本，近期新增的死信运营入口及断租自启未在该镜像执行。

整仓验证曾遇到 JWT 篡改夹具将随机签名尾部固定替换为 `AA`，偶尔碰巧留下原字符串。改为确定性改变签名首字节的编码，仍需验证被篡改签名拒绝。[首轮](../../../eval/verification/2026-11-18-go-platform-compose/go-release-main-checks.txt) · [最终复测](../../../eval/verification/2026-11-18-go-platform-compose/go-release-verified-source.txt)。

后续全仓复测时主机空间耗尽，链接器拒绝写入。本次专用 Go 缓存清理后释放约 12 GiB。Docker 仍报告元数据目录只读，暂未用最新分支重跑整套 Compose。已暂停本次交易验证的应用容器并保留其数据。[磁盘失败](../../../eval/verification/2026-11-18-go-platform-compose/go-release-main-retest.txt) · [清理证据](../../../eval/verification/2026-11-18-go-platform-compose/final-review-cache-cleanup.txt) · [Docker 原始错误](../../../eval/verification/2026-11-18-go-platform-compose/lease-loss-real-container-retest.txt)。

源码 `085c704` 的整仓竞态短测、静态检查和编译退出码均为 0，36 个含测试的 Go 包通过短测。运营前端最后一次改动的类型检查与 26 项测试通过。真实数据库专项另见评价和结算记录。[Go 最终原件](../../../eval/verification/2026-11-18-go-platform-compose/go-release-verified-source.txt) · [运营前端复测](../../../eval/verification/2026-11-18-go-platform-compose/admin-accounting-retry-web.txt) · [本轮证据内容指纹](../../../eval/verification/2026-11-18-go-platform-compose/内容指纹-本轮.txt)。
