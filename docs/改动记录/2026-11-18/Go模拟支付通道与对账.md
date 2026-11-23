# Go 模拟支付通道与对账

## 需求与实现

依据平台 04 §7、08 §3、10 §4、13，以本地模拟通道核对支付结果。前次 [订单关单与支付同步裁决](Go订单关单与支付同步裁决.md) 已有交易锁，本轮补验证目标是查单能恢复漏回调、迟到账能冲正、金额和流水有差异时不推进支付、重放只落一笔。

- paymock POST 确认付款后先在独立 `paymock_db.charge` 以支付单号存原始整数分和到账时间，再发 Ed25519 签名的 Kitex 回调。重启或回调丢失后可通过独立流水查询。回调含原始到账时间，签名覆盖该字段并校验 5 分钟时效。兼容旧版纯四字段签名。
- 查单、回调和对账共用原支付状态机与交易锁。支付状态查询等待 10 秒后可主动查单，关单前查询支付中的单，每 30 秒选主扫支付超过 1 分钟的单并按年龄退避，最多 5 分钟间隔，关闭后退出扫描。通道不可核实时，关单返回错误，由原关单流程重试。
- 每天北京时间 02:30 后在 payment 选主核对前一日的 Go 模拟通道 CSV。账单直接从通道库生成，按请求随机数和路由验签，核对平台侧已有金额及流水，再补发付款成功或登记短款、金额／流水差异和落不到平台单的通道流水。关单后精确匹配的独立流水全额冲正，同时保留支付异常，始终避免发出 `payment.succeeded`。已成功支付后来收到关单的历史个案继续人工核对。
- 创建支付核对重复请求的买家与金额。回调优先核对金额，再看终态和流水。异常以指纹去重。售后仍走原模拟同步退款，补足累计金额的整数溢出和跨交易复用退款号边界。
- 同交易跨支付方式沿用现有返回原支付中单的规则。日对账覆盖模拟扣款与关单后冲正，账单不含普通售后退款。默认调度只处理前一日，可通过内网入口补跑更早日期。

关键源码见 [paymock 收银入口](../../../cmd/paymock/main.go)、[独立流水与账单](../../../cmd/paymock/channel.go)、[支付状态机](../../../services/payment/internal/service/service.go)、[日对账与补查](../../../services/payment/internal/service/reconcile.go)和 [payment 迁移 0006](../../../services/payment/migrations/0006_mock_reconciliation.up.sql)。

## 主代理接入与回滚

1. 平台迁移进程登记 `paymock_db`，从 `cmd/paymock/migrations` 读取迁移。镜像将该目录复制到 `/opt/voyacart/cmd/paymock/migrations`。为 `paymock_db` 业务账号授予该库的 DML 权限，先执行 paymock 0001 和 payment 0006，保留数据库迁移账本。
2. Compose 的 paymock 增加 `VC_MYSQL_SCHEMA=paymock_db` 与 `mysql_app_password` 挂载，入口脚本会生成 `VC_MYSQL_DSN`。独立运行可直接传 `VC_MYSQL_DSN`。沿用 `VC_PAYMENT_SERVICE_ADDR=payment:8894`、`VC_PAYMOCK_PRIVATE_FILE`、`VC_PAYMOCK_CONFIRM_KEY_FILE`。payment 沿用对应的 `VC_PAYMOCK_PUBLIC_FILE`，添加 `VC_PAYMOCK_API_URL=http://paymock:8099`。payment 和 paymock 均挂载同一独立的 `VC_PAYMOCK_API_KEY_FILE`，建议用至少 32 个可打印随机字符并避免空白字符。
3. 对外代理继续同源转发 `GET/POST /paymock/pay/{payment_no}`，保留确认参数。paymock 的 `GET /internal/paymock/charges/{no}`、`GET /internal/paymock/bills/{YYYY-MM-DD}`、`POST /internal/paymock/reversals/{no}` 与 payment 探针端口的 `POST /internal/payments/reconcile/{YYYY-MM-DD}` 只供内网，使用 `Authorization: Bearer <通道密钥>`。原内网 HTTP 回调 `POST /internal/payments/notify/{channel}` 已存在。组合部署如采用该回调，网关需原样传递 `paid_at_ms`。本实现 paymock 直接调用 payment Kitex。
4. 部署时一起切换 paymock 和 payment。先排空旧模拟收银写入，保留旧流水。未写入独立通道账本的历史平台支付可能被标为短款，需按启用日解释。回滚前先暂停模拟收银并核对已扣款但平台仍支付中的单，保留 `paymock_db.charge` 和异常，不删除流水。可通过移除 payment 的 `VC_PAYMOCK_API_URL` 暂停自动核对，再成对回退。测试未执行部署回滚。

## 验证与待接

基线 `3f3ba19`，代码提交 `dde622f`。使用共享 `/tmp/voyacart-gocache`。首轮短测夹具缺字段，临时连接覆盖首次有未使用导入，修正后原临时端口因 Docker 重启不可达。进程补验首轮 payment 测试包装器按值传给 Kitex 导致注册失败，改用指针。短测补验首轮将临时 Go 文件置于 Go 扫描目录，已移入忽略的夹具目录。共享缓存文件曾在两次重跑中缺失，继续使用同一缓存目录重新编译。原始失败均保留。[首轮短测](../../../eval/verification/2026-11-18-go-payment-logistics-close/01-short.log) · [连接覆盖编译](../../../eval/verification/2026-11-18-go-payment-logistics-close/02-mysql-probe.log) · [连接失败](../../../eval/verification/2026-11-18-go-payment-logistics-close/03-mysql-retest.log) · [进程首轮](../../../eval/verification/2026-11-18-go-payment-logistics-close/08-process-mysql-race.log) · [短测扫描失败](../../../eval/verification/2026-11-18-go-payment-logistics-close/09-final-short-vet.log) · [共享缓存缺失](../../../eval/verification/2026-11-18-go-payment-logistics-close/10-final-mysql-race.log)及[短测缓存失败](../../../eval/verification/2026-11-18-go-payment-logistics-close/12-final-short-vet.log)

- 隔离 MySQL 8.4 和 Kitex 回归通过，覆盖金额、幂等、关单竞争、回调异常、对账分类、主动查询和原时间补单。测试使用合成数据。[最终 MySQL 竞态日志](../../../eval/verification/2026-11-18-go-payment-logistics-close/14-retest-module-mysql-race.log) · [全仓短测与静态检查](../../../eval/verification/2026-11-18-go-payment-logistics-close/13-retest-short-vet.log) · [源码 SHA-256](../../../eval/verification/2026-11-18-go-payment-logistics-close/source.sha256) · [IDL 生成复现](../../../eval/verification/2026-11-18-go-payment-logistics-close/15-idl-source-check.log)
- 进程验收启动实际 paymock，Kitex 端注入回调中断，分别检查独立通道库和平台库，通过原签名查单恢复，复测通过。[进程验收](../../../eval/verification/2026-11-18-go-payment-logistics-close/11-final-process-mysql-race.log)
- 主代理待接 Compose、平台迁移、同源代理和 RocketMQ 组合验证。对象存储账单归档、settlement 和运营对账工作台、真实供应商配置与外部交易仍待接。真实扣款、真实退款、生产时延、失败率与业务效果未知。

## 审阅修复 · 跨日冲正与权限

从 `0e8f7bd` 增量，代码提交 `43df3fb`。已关单且金额相符的新版签名回调、查单或账单，在写入迟到账异常的同一事务里登记冲正任务。收到可信的已冲正流水时直接登记完成。等待任务的支付单仍是 `closed`，一直沿用相同的通道原单、金额和到账时间重试。旧版四字段回调仍可登记迟到账异常。普通售后退款沿用原事务和幂等键。

选主任务每 30 秒领取到期冲正任务，通道确认并验签后记完成。响应丢失或进程重启时，使用原笔扣款重试。日账游标从 payment 0007 迁移当天的前一个北京时间交易日开始，每分钟处理一个已出账日期，成功后才前移。账单补跑早于游标的日期仍走原手工入口。手工对账的 `late_credit_pending` 表示任务已提交，`late_credit_reversed` 表示冲正已确认。

- **接线**　先执行 payment 0007，再成对升级 payment 和 paymock。既有 `VC_PAYMOCK_API_KEY_FILE` 继续用于查单、账单和手工对账入口。两服务新增同一个独立的 `VC_PAYMOCK_REVERSAL_KEY_FILE`，至少 32 字节，供冲正接口专用。Compose secrets 由主代理接入。
- **回滚**　停用模拟收银，核对并处理待冲正任务后再成对回退。保留通道流水、冲正任务和对账游标，避免在有未处理任务时执行 0007 down。
- **本地实现与回归**　串行执行 paymock 与 payment 全部包内测试，启用 Go 竞态检测并使用隔离 MySQL 8.4。覆盖读取与冲正密钥互拒、跨日游标、通道已提交但响应丢失、跨进程续跑、异额回调、同号重复退款和并发退款。[原始日志](../../../eval/verification/2026-11-18-go-payment-logistics-recovery/01-payment.log)
- **关键源码**　[冲正任务](../../../services/payment/internal/service/reversal.go) · [回调和查单状态机](../../../services/payment/internal/service/service.go) · [对账游标](../../../services/payment/internal/service/reconcile.go) · [通道鉴权](../../../cmd/paymock/channel.go) · [payment 0007](../../../services/payment/migrations/0007_mock_recovery.up.sql)
- **全仓回归**　使用 `/tmp/voyacart-gocache` 串行执行 Go 短测，通过。[短测日志](../../../eval/verification/2026-11-18-go-payment-logistics-recovery/04-short.log) · [源码指纹](../../../eval/verification/2026-11-18-go-payment-logistics-recovery/source.sha256)
- **外部链路与效果**　本轮使用合成数据和测试密钥。未验收真实通道、生产密钥、组合部署或生产效果。启动游标之前的历史缺账由指定日期手工补跑。
