# Go 九模块补齐与三端联调

在 `codex/go-platform` 继续补支付、物流、结算、购物助手、模型网关、买家网关、商家网关、运营网关和独立搜索。最终联调源码为 `145304b`。每个模块均安排 GPT‑6.2 Astra High 审阅，支付／物流与三端相关改动可在同一审阅任务内逐模块追溯。

| 模块 | 本轮补齐 |
|---|---|
| 支付 | 独立模拟扣款账本、漏回调查补、跨日冲正队列、对账、独立冲正凭据和限权退款 |
| 物流 | 独立模拟承运商、签名轨迹、重放去重、订单自动确认排期和对售后的实时核对 |
| 结算 | 同写主库锁定的批次生成与审核，15 天售后门槛，冻结和提现审核的权威状态核对，收款账单差异 |
| 购物助手 | 买家明确确认后的下单和购物车整行移除，领域回执、独立写入凭据及待核对队列 |
| 模型网关 | Redis 跨实例半开探测、熔断轮次隔离、代理失败时保留未知用量、不盲目重试 |
| 买家网关 | 接入独立搜索、最新签名物流和购买流程，保护助手执行，锁内复核售后期限 |
| 商家网关 | 店铺券的发布、统计、停发和旧领取回执，8.5 折和 850‰ 一致 |
| 运营网关 | 订单范围和手机精确查单、脱敏日志、交易看板、助手与模型统计、结算审核和原审核回执 |
| 独立搜索 | Elasticsearch CJK 关键词、联想、筛选、多选属性及 Redis 热搜 |

- [三端 Compose 启动记录](../../../eval/verification/2026-11-18-go-module-close/compose-latest-up.txt)记录隔离项目的最新镜像。平台镜像从固定源码构建。最后一次改动只影响运营网关，按 [镜像重建与替换记录](../../../eval/verification/2026-11-18-go-module-close/compose-metrics-up.txt)更新运营网关和代理，其他服务与 Web 源码在两次验证之间一致。MySQL 迁移及应用连接均使用隔离卷。
- [最新版三端主流程](../../../eval/verification/2026-11-18-go-module-close/three-sides-metrics-latest.txt)通过。Chrome 打开三个首页，流程脚本通过三端 Web 地址验证登录、搜货、店铺券、建单幂等、模拟付款、商家发货、签名轨迹、确认收货、评价审核、运营脱敏查单与经营指标、助手下单预览与确认回执。核对了[九个运行程序的内容指纹](../../../eval/verification/2026-11-18-go-module-close/compose-final-binary-match.txt)，均与 `145304b` 构建一致。
- [最新版 Go 竞态短测](../../../eval/verification/2026-11-18-go-module-close/go-compose-latest-race.jsonl)中 37 个含测试的包、150 项用例通过，短测跳过 476 项。构建和静态检查通过。[隔离真实 Redis](../../../eval/verification/2026-11-18-go-module-close/llm-breaker-epoch-redis.txt)验证首次熔断及迟到回执。真实 MySQL 专项分别记录于各模块文件。
- 启动失败有两类。初次耗尽空间后 Docker 元数据只读，重启后恢复。多组临时 MySQL 与隔离编排并行时，消息进程和验收数据库曾被 OOM 终止。收紧消息进程堆与线程池，停止本任务已结束的临时测试容器，隔离数据库采用 1.5 GiB 上限、256 MiB 缓冲池和 256 个连接，服务分批启动后恢复。保留[旧数据库失败](../../../eval/verification/2026-11-18-go-module-close/compose-final-migrate.txt)、[迁移重试](../../../eval/verification/2026-11-18-go-module-close/compose-final-migrate-retry.txt)和[消息节点故障](../../../eval/verification/2026-11-18-go-module-close/compose-integrated-up.txt)。
- 第一次签名物流用例的夹具运单长 22 字符，触发 8–20 字符校验。改用受支持长度。评价和物流消息在低流量多主题轮询时两次超过短等待窗口，独立核对评价最终落库且无该主题死信。再次联调保留业务断言，将消息确认等待上限设为 300 秒。早期结果不作为延迟达标证据。[长运单失败](../../../eval/verification/2026-11-18-go-module-close/three-sides-final.txt) · [评价短等待失败](../../../eval/verification/2026-11-18-go-module-close/three-sides-final-retry.txt)。 最新一轮付款到订单状态轮询 91.7 秒，评价投影的末段轮询 48.6 秒，超过短窗口的付款失败也有[单独留档](../../../eval/verification/2026-11-18-go-module-close/three-sides-latest.txt)。
- [运营助手指标失败记录](../../../eval/verification/2026-11-18-go-module-close/three-sides-latest-retry.txt)记录运营统计接口返回 500。模型计量接口使用带 `items` 的对象，之前误按数组解码。新增测试同时抓到空日期读取未初始化结构的问题。修复 `145304b` 经 GPT‑6.2 Astra High 复审，[运营网关短测](../../../eval/verification/2026-11-18-go-module-close/admin-metrics-latest-test.txt)验证空账本和已计量账本。
- 模型路由的真实 HTTP、SSE 与记账链路使用隔离协议夹具。真实模型评测凭据缺失，[Harness 运行](../../../eval/verification/2026-11-18-go-module-close/harness-latest/report.html)未通过完整门禁。实际模型质量、成本、真实付款／退款／打款、承运商外部渠道和生产性能均未知。

- 验收中途与最终分别清理本任务的 [Go 编译缓存](../../../eval/verification/2026-11-18-go-module-close/cache-clean-final-go.txt)。最终 6.1 GiB 降至 8 KiB，[Docker 构建缓存](../../../eval/verification/2026-11-18-go-module-close/cache-clean-final-docker.txt)回收 2.075 GB。保留镜像、数据库卷和原始记录。

启用时先核对平台迁移和各服务密钥，批次释放默认关闭，仅在共享同一 MySQL 写主库且核对存量后启用。回滚需保留支付、冲正和结算账本，停掉新写入并以原请求号核对。新售后服务需要带截止字段的对应网关，部署时成对切换。助手扩展写入、指定商品券、搜索 CDC／向量召回和生产监控数据仍为未完成项。指定商品券与原 UI 兼容范围见 [店铺券记录](Go商家店铺券.md)，模型网关详见 [熔断与未知用量记录](Go模型网关熔断与未知用量.md)。

独立搜索、商家和运营网关以及两条资金边界的细节见当日各功能记录。原始证据保存在本地验收目录。
