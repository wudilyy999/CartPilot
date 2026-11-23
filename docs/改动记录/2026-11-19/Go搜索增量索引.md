# Go 搜索增量索引

## 需求与实现

基于 `dc27ca0`，把独立 search 服务的周期全量重建替换为按商品库提交水位增量同步。公开投影条件保持 SPU `on_sale`、店铺 `active`，价格为启用 SKU 最低价；属性、评分、销量、商品库冗余库存沿用原投影。待审内容在审核通过后生效，价格及规格状态按线上记录立即生效。

- `services/product/migrations/0011_search_changes.up.sql` 建立事务变更日志，跟踪 SPU、SKU、详情属性、店铺状态、类目投影字段的插入、变化、删除；店铺和类目变化展开受影响 SPU。与事务 outbox 采用相同提交边界，不依赖消息投递顺序及 outbox 清理周期。先持有单行 `search_change_lock` 排他锁，再分配自增日志编号，直到事务提交或回滚才释放。慢事务未提交时，已提交水位不会越过它，回滚空洞允许存在。
- `api/idl/product.thrift` 的独立 `ProductIndexService` 新增 `GetSearchWatermark`、`ListSearchChanges`，Kitex v0.16.3 生成 `api/gen/product/`。`services/product/internal/service/search_index.go` 每页最多读取 200 条日志，在同一只读 REPEATABLE READ 快照内去重并查询当前公开投影，缺失投影即删除。复用全量查询条件与扫描器。搜索对外 Thrift 合同保持原接口。
- `services/search/internal/service/elastic.go` 复用 ES 映射和 `vc-products` 查询别名，混合 NDJSON `index` / `delete` bulk，以字符串处理精确商品 ID；在线批次显式刷新并验证逐项回执。删除已不存在文档为幂等成功，部分失败不推进该页水位，下次重读最新投影。正常增量无全量扫描，查询分面随真实 ES 文档变化，查询结果仍由商品 RPC 核对可见性。
- `services/search/cmd/main.go` 保留 `search.catalog` etcd 选主。领导期内保留成功写入水位，每轮只处理本轮已提交上界。领导期变更、索引缺失或 bulk 结果未知时全量恢复一次：扫描前取得基线水位，扫描后回放至已提交上界，刷新并切换查询别名，剩余变更由后续增量处理。每代使用唯一物理索引及写入别名，bulk 要求目标为 alias，旧领导者迟到请求无法写入新索引。发布时以 `must_exist: true` 条件移除旧查询别名后原子挂载候选，已过期候选无法覆盖新别名。发布确认后删除旧索引；结果未知保留候选，防止误删在线索引。

## 启用、回滚与取舍

- 先执行 product 迁移 `0011_search_changes` 并发布兼容 product RPC，再发布 search。Compose 配置改为 `VC_SEARCH_SYNC_INTERVAL`（默认 2s，最小 1s），原 `VC_SEARCH_REBUILD_INTERVAL` 不再使用；单轮上限 5 分钟。需要重建时重启 search 产生新领导期，或使用服务内部原 `Rebuild` 全量入口。
- 回滚部署可恢复旧 search 的周期重建。数据库迁移和账本须按下文“审阅补修”的前滚流程处理，原下行脚本仅供隔离测试或审计使用。
- 单行提交锁可能增加并发商品写入等待或数据库死锁重试；日志只追加，留待实际容量评估后制定保留期。领导切换或结果未知时重建而非跨领导期复用水位，隔离迟到写入，代价是一次全量及期间回放。未知发布可能留下非在线候选索引，需要按别名确认后清理。正常同步延迟、吞吐和资源成本未知。

## 验证与证据

**回归。** Go 1.27.3，使用共享 `GOCACHE=/tmp/voyacart-gocache`，执行 `go test -short -count=1 -v ./services/product/... ./services/search/... ./api/gen/product/... ./api/gen/search/... ./cmd/platform-migrate` 以及相同包范围的 `go vet`。首次短测因旧测试替身未实现新增水位 RPC panic，追加测试时因测试函数名误替换编译失败，修复后通过。最终 [短测](../../../eval/verification/2026-11-19-search/verified-short.log)、[vet](../../../eval/verification/2026-11-19-search/verified-vet.log)、[Go 版本](../../../eval/verification/2026-11-19-search/go-version.log)、[Kitex 生成](../../../eval/verification/2026-11-19-search/kitex.log)，保留 [首次失败](../../../eval/verification/2026-11-19-search/first-short.log) 与 [后续编译失败](../../../eval/verification/2026-11-19-search/final-short.log)。[源码指纹](../../../eval/verification/2026-11-19-search/source.sha256)。

`TestSearchIncrementalReplayAndLeadership`（HTTP 模拟）覆盖全量扫描期间低 ID 新增、删除，重复变更的最新投影，混合批次部分失败后重试、失败页水位保留，正常改价不创建索引，未知结果恢复，实例接任时停机变化补偿，旧写别名隔离，过期候选发布失败。既有重建与查询过滤短测通过。

**真实外部链路待验收。** 本轮没有启动 Docker，以下回归已编译、短测跳过，待主代理执行。

```sh
GOCACHE=/tmp/voyacart-gocache go test -v -count=1 -p 1 ./services/product/internal/service -run '^TestSearchChanges(ProductLifecycle|CommitOrderAndReplay)$'
VC_TEST_SEARCH_ES_URL=http://127.0.0.1:9200 GOCACHE=/tmp/voyacart-gocache go test -v -count=1 ./services/search/internal/service -run '^TestSearchIncrementalRealES$'
```

前者为仓库 testkit MySQL/Redis，覆盖真实商品新增、审核、上下架、编辑审核、改价、冻结/解冻乱序消息、物理删除、跨事务日志顺序及回滚。后者要求专用空 ES，拒绝存在 `vc-products` 目录别名的服务；检查真实文档新增、改价、删除、重复删除、刷新后的搜索数量、重新可见及全量恢复，商品侧使用可控 RPC 夹具。真实进程间 Kitex + MySQL + Elasticsearch 链路、生产性能及效果验收待主代理执行，尚无实库结论。

证据保存在当前独立 worktree 的 `eval/verification/2026-11-19-search/`，原始日志未提交。源码基线 `dc27ca0`，关联代码版本见本功能 Git 提交。


## 审阅补修（基于 `868ef4b`，主线集成 `45a3f62`）

主代理确认首版 `TestSearchChangesProductLifecycle`、`TestSearchChangesCommitOrderAndReplay` 真实 MySQL 专项通过。独立 review 后补修如下，首版证据继续保留。

- **锁顺序和明确回滚重试。** 商品批量审核、改价、上下架逐商品/规格独立提交，保存与审核优先锁 SPU，再锁 SKU。`BatchPrice` 原先通过锁定 JOIN 同时取得 SKU/SPU，可能与保存反序；现在先锁 SPU，再读锁定 SKU。`writeTx` 在保存、提交、上下架、改价、审核、运营状态及评价裁决、模板退役等本地事务中只重试 MySQL 1213 / SQLSTATE 40001，最多三次尝试，业务错误和提交结果未知原样返回。店铺事件由现有 MQ 重投。单行提交锁保留，避免在已通过实库的水位协议基础上扩大到 per-SPU dirty 队列、跨领导期认领/确认协议。全局锁、跨商品事务及多规格日志仍有写入等待和写放大，实际并发吞吐与死锁率未知。
- **日志恢复及保留。** 前滚迁移 `0012_search_change_retention` 增加 `epoch`、`floor_seq`，水位 RPC 与每页 RPC 同快照返回世代/保留边界。当水位下降、世代变化、保留下界超过已应用水位，或分页期间回退时，search 废弃当代、下一轮自动重建。重建发布前再次核对水位。product 每 10s 由 etcd 单领导任务回收至多 1000 条早于最近 10 万个自增编号的日志，删除与下界推进同事务；落后消费者重建补偿，不会越过已被删除的日志。长期写速率超过回收速率时日志仍可能增长，真实规模待测。
- **发布与候选回收。** `pkg/leader` 将 etcd 选举修订号传入领导上下文，新物理索引为 `vc-products-<revision>-<uuid>`，兼容旧 UUID 索引。读到更高任期已发布索引时拒绝同步和重建，旧快照上的迟到发布仍受 ES 原子 `must_exist` 条件约束。已观察到租约取消则不发送发布请求。跨 etcd/ES 没有同一事务，因此已发送的旧发布仍可能先于新任期的首次发布到达 ES；新任期以旧别名为条件的首次发布失败后重新读取并恢复。新任期发布后，旧请求不能以先前别名交换，也不能基于更高任期再发起重建。只有成功确认本次 alias 交换后才清理交换之前已观察到的本服务旧代/候选，排除本代及更高任期候选，按具体索引名删除。未知结果保留，下一次确认发布时回收；刚好晚于清单的遗留候选由后续确认发布清理。若长期无新发布，可停所有 search 实例并等待在途任务结束，核对 `GET /_alias/vc-products` 和 `GET /vc-products-*/_alias`，保留在线索引并逐个清理确认未挂载在线别名的本服务旧候选，记录清单和结果。
- **超时与探针。** `VC_SEARCH_SYNC_TIMEOUT` 默认 5m、最小 1s，可按目录规模配置。领导者同步异常包含 cursor、target、timeout 和原始错误，`/readyz` 在该领导期内报告失败，成功恢复或结束领导期后清除；待机实例仍检查在线 alias 与 Redis，探针不构成全局滞后 SLO。继续保留商品可见性权威核对。

### 发布、恢复和回滚修正

按顺序执行 0012 前滚迁移、发布 product，再发布全部 search 实例及领导上下文实现。历史 0011 内容和指纹保持原样。旧 search 未识别保留下界，滚动阶段若恰好越过保留范围会报增量失败，待新 search 接任恢复。业务代码回滚保留已执行的数据库迁移与账本，使用包含所有已执行 up 迁移且指纹匹配的镜像，必要时另建更高版本前滚纠正。通用 `platform-migrate` 只执行 up，`_vc_schema_migrations` 要求已应用文件齐全、指纹一致；不能直接运行 down、删除账本记录或用缺少已应用迁移的老镜像启动迁移器。若确需 DDL 撤销，先停止依赖服务、备份和核对真实 DDL/账本指纹，记录并审核新的前滚迁移，验证恢复后重启；本轮未执行任何撤销。

从 MySQL 备份恢复或手工重置日志时，先停商品写入和搜索同步，恢复完整商品库后在 `search_change_lock` 的 `id=1` 行执行 `UPDATE search_change_lock SET epoch=UUID() WHERE id=1`，若明确清空自增日志则同维护窗口重置 `floor_seq=0`。核对 epoch、floor、实际 MAX(seq) 后恢复商品写入和搜索，触发全量恢复；备份复用同一 epoch 且业务写入已追过旧水位时，仅凭序号无法识别恢复。etcd 快照恢复须保持选举修订号单调（修订号提升），否则新任期会因 ES 旧索引修订号偏高而拒绝发布，需要停所有旧领导任务后按维护流程恢复。

### 补修验证

使用 Go 1.27.3 与共享 `GOCACHE=/tmp/voyacart-gocache`。首次短测由于 HTTP 测试替身未返回新增分页水位字段而 panic，已更新替身并复测通过。最终 [短测](../../../eval/verification/2026-11-19-search/review/verified-short.log)、[vet](../../../eval/verification/2026-11-19-search/review/verified-vet.log)、[Kitex](../../../eval/verification/2026-11-19-search/review/kitex.log)、[首轮失败](../../../eval/verification/2026-11-19-search/review/first-short.log)、[源码指纹](../../../eval/verification/2026-11-19-search/review/source.sha256)。短测覆盖不同任期的迟到发布、新任期恢复、旧候选清理与高任期保留、水位回退、epoch 变化、分页回收缺口、单轮超时和就绪恢复；真实服务用例按约定未启动容器。

待主代理执行的实库入口：

```sh
GOCACHE=/tmp/voyacart-gocache go test -v -count=1 -p 1 ./services/product/internal/service -run '^TestSearchChanges'
VC_TEST_SEARCH_ES_URL=http://127.0.0.1:9200 GOCACHE=/tmp/voyacart-gocache go test -v -count=1 ./services/search/internal/service -run '^TestSearchIncrementalRealES$'
VC_TEST_ETCD_ENDPOINT=127.0.0.1:2379 GOCACHE=/tmp/voyacart-gocache go test -v -count=1 ./pkg/leader -run '^TestSingleLeaderAndFailover$'
```

新增 MySQL 专项核对真实死锁重试无重复写、改价按 SPU/SKU 锁顺序并发更新、回收范围与恢复世代；真实 ES 专项追加过期 alias CAS、旧任期拒绝及候选回收；etcd 专项追加接任后修订号递增。以上新增实库测试仅编译通过，尚未验收，真实规模、刷新延迟、保留速率、性能门禁未验收。补修证据位于同一 worktree 的 `eval/verification/2026-11-19-search/review/`，未提交原始日志。

## 主线实库验收

主线 `45a3f62`、`e331833` 依次合入。GPT‑6.2 Astra High 第二轮复审未发现同版本正常部署与记录的恢复约定下新增阻断。真实 [MySQL 生命周期、提交顺序、竞争、回收](../../../eval/verification/2026-11-19-search/product-real-final.txt)、[etcd 接任修订号](../../../eval/verification/2026-11-19-search/etcd-real.txt)通过。两次新起 ES 寒启动测试超时，保留 [首轮超时](../../../eval/verification/2026-11-19-search/real-es-main.txt) 和 [第二轮超时](../../../eval/verification/2026-11-19-search/real-es-final.txt)。独立 ES 增加至 512 MiB 堆、完成启动模板和创建索引预热后，[真实增量与 alias CAS](../../../eval/verification/2026-11-19-search/real-es-settled.txt)通过。生产容量、写放大及真实高峰刷新延迟未知。
