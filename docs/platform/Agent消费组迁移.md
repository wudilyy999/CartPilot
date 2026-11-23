# Agent 消费组切换（RocketMQ 5.3.3）

适用基线 `47ade91` 的 Compose 单主部署：`DefaultCluster/broker-a`，每主题 8 个物理读写队列。操作入口是 `rocketmq-topics`。新 Agent 镜像需独立交付，三个组均为顺序组，Broker 最大重试 16。过滤表达式由客户端订阅。

| 组 | 主题 | Tag 表达式 |
|---|---|---|
| cg_agent_trigger | vc_order | `completed \|\| closed` |
| cg_agent_logistics | vc_logistics | `updated \|\| delivered \|\| exception` |
| cg_agent_signals | vc_product | `price_changed` |
| cg_agent_signals | vc_coupon | `template_activated` |
| cg_agent_signals | vc_stock | `low \|\| restocked` |
| cg_agent_signals | vc_review | `created` |
| cg_agent_signals | vc_aftersale | `opened` |

## 已有环境

**必须停机切换。** 旧版与新版 Agent 对原组的订阅不同，禁止滚动混跑。指定一人执行，暂停自动部署、拉起及扩缩容。冻结拓扑、保留策略和位点运维。窗口内不要运行 `make platform-up`（其兼容分支可能先于停服务执行初始化）。Broker 和 NameServer 保持运行。

1. 在交付目录使用 Bash。设置 `COMPOSE_PROJECT_NAME` 为目标项目，`COMPOSE_FILE` 为包含本次基础 Compose、原平台文件及实际部署覆盖文件的完整列表，沿用该环境的 secrets 和镜像参数。核对 Docker context、项目、Broker 身份及初始化挂载。本项目网络内应各有唯一的 `rocketmq-namesrv`、`rocketmq-broker`。这些命令可在消费运行期间只读诊断。

   ```bash
   set -euo pipefail
   : "${COMPOSE_PROJECT_NAME:?请指定已核实的项目}" "${COMPOSE_FILE:?请指定该项目的完整 Compose 文件列表}"
   dc=(docker compose --profile infra --profile ai)
   docker context show
   "${dc[@]}" ps rocketmq-namesrv rocketmq-broker agent
   "${dc[@]}" config --format json | jq '.services["rocketmq-topics"] | {image,volumes}'
   mq=( "${dc[@]}" exec -T rocketmq-broker sh mqadmin )
   "${mq[@]}" clusterList -n rocketmq-namesrv:9876
   for t in vc_logistics vc_product vc_coupon vc_stock vc_review vc_aftersale; do
     "${mq[@]}" consumerProgress -n rocketmq-namesrv:9876 -g cg_agent_trigger -t "$t"
   done
   ```

   核对固定镜像 5.3.3、只读脚本、两个 Java 文件，以及初始化器的 `/broker-store:ro` 与 Broker 的 `/home/rocketmq/store` 为同一命名卷。脚本需要文件式顺序 POP（`popConsumerKVServiceEnable=false`）。本实例的历史对照为 `eval/verification/2026-11-21-assistant/before-vc_*.txt`。切换以停机后直连同一 Broker 的读数为准，脚本不接收快照文件、外部地址或导入位点。

2. 暂停相关事件生产和 outbox 发布，保持冻结直到目标消费者就绪。等待当前处理、ACK、不可见消息、延迟重投及原组重试队列收敛。普通主题队列可以留有未投递积压。结合 Agent 处理日志和重试记录确认，单次 Diff/Inflight 为零不能证明延迟重投已排清。无法确认则保留旧版，延后切换。优雅停止所有使用这三个组的实例，包括其他主机上的副本。Broker 报消费者在线时继续等待或查明来源。

   ```bash
   "${dc[@]}" stop agent
   "${dc[@]}" run --rm --no-deps rocketmq-topics --plan
   ```

3. 核对计划中的 Broker、主题、队列、`old`、目标组和 `range=[min,max]`。旧位点在区间内就照抄，保留积压。首次迁移对七个主题都要求原位点有效。仅对范围为 `[0,0]` 的队列接受原位点缺失，对六个迁出主题的空队列显式写零。首次停机（含全新引导）也给原组缺失且范围仍为 `[0,0]` 的订单队列写零并逐队列读回。这样首单进入后消费从零开始。原组已有订单位点始终只读。已有目标必须逐队列等于该起点，包括部分写入后的重跑。超前可能跳过尚未处理的消息，落后可能重放。原组存在但主题缺失、订单原位点无法证明、探测失败均须查清原因。禁止用队尾、时间戳、汇总 Diff 或其他环境快照补位。

   ```bash
   "${dc[@]}" run --rm --no-deps rocketmq-topics --migrate-stopped
   "${dc[@]}" run --rm --no-deps rocketmq-topics --plan
   ```

   保存输出。首次写入后应有 48 行 `verified`；再次预检应显示「待初始化 0 个队列，保留 48 个已有目标位点」。核对原组订单的 8 行，既有原组配置和既有原组提交点均保留。中断时保持消费停止，在同一项目按上述步骤重跑；已建目标位点只读回，缺项才补写。出现无法解释的已有位点时停止放行。即使待写为零，也检查旧组迁出主题及目标组对应主题的拉取/提交位点、传统重试和 POP V1/V2 重试队列。引导器等待 Broker 在确认消费者离线后新持久化的 `config/consumerOrderInfo.json`，逐项核对投递批次的 ACK 位图。最多等待 30 秒。超时、无法读取、仍有未确认投递都应保持冻结。

   运维需封锁消费者重连和管理写入。停机窗内的零积压或顺序快照无法证明历史延迟任务、过期清理的投递或外部业务副作用已经对账。历史消费者模式不同、停机很久、Broker 非正常恢复或延迟重投状态不明时，先核对原业务处理与重试记录。

4. 显式重跑正式初始化任务，确保 Compose 的成功依赖来自本次部署。核实切组镜像已就绪，再按原发布流程启动新版 Agent 并恢复事件生产。对三个组分别用 `consumerConnection` 核对在线客户端和订阅，用 `consumerProgress` 核对积压消化。

   ```bash
   "${dc[@]}" up --no-deps --force-recreate --exit-code-from rocketmq-topics rocketmq-topics
   # 上一步退出码为 0，且已选择切组后的 Agent 镜像
   "${dc[@]}" up -d --wait agent
   ```

## 全新引导和正常上线后的重复初始化

全新空栈使用相同的普通入口。六个迁出主题共 48 个目标位点全部读回、原组既有提交保持原值、首次空订单队列零起点读回、离线和重试核验通过后，初始化器在本 Broker 创建禁用消费的凭据组 `vc_agent_cutover_v2_<摘要>`。摘要按固定顺序绑定 Broker 名、迁出主题、物理队列、目标组及旧提交值，缺失与零分别编码。订单仍由原组消费，正常推进不改变该摘要。保留 Broker 数据卷、凭据组及原组位点，限定管理 API 写权限。

普通 `rocketmq-topics` 重跑会重新生成摘要，核对唯一禁用凭据、三个组的配置、在线组实际主题及其 TAG 类型、完整 Tag 集合（忽略顺序及分隔空白）、八条订单队列、旧组迁出投递与重试及 48 个真实目标位点。在新组已推进时，目标须处于保留区间且达到原起点。新组可继续处理。目标缺项、未知凭据、旧组迁出位点变化或订阅混跑都会阻止放行。其他平台主题和组继续执行常规引导。此前已签发凭据但仍缺订单起点的栈需冻结生产、停止消费并执行 `--migrate-stopped`；仅范围仍为 `[0,0]` 时允许补零。非空但缺原位点时保留现场并对账。Broker 返回组级订阅，运维仍需确保副本统一版本。

除下述已核对的历史切换外，通过旧版脚本切过组但没有上述凭据的环境，保持停机并执行计划。只有所有目标均可与安全起点逐一对齐时才能显式迁移。已有无法解释的超前位点时，封存两个组和相关业务记录，逐事件对账后另行决定处置。手工创建凭据、重置已有位点或复制其他环境的凭据都会破坏验证前提。该凭据依赖本 Broker 的管理权限与卷历史，单独的组名不能证明来源。

## 接管 11 月 21 日 12:10 的 vc-module-close

发布这版引导后，**在下一次普通 Compose 初始化前**执行一次接管。保持已上线的三个组正常消费，封锁部署、旧消费者重连和位点管理操作。使用此前已核实的 `dc`、原项目数据卷以及包含本次脚本和挂载的 Compose。从独立审核记录取得 `CUTOVER_REVIEW_SHA256`（小写十六进制），再将环境变量 `CUTOVER_EVIDENCE` 设为本项目原始 `eval/verification/2026-11-21-assistant` 的绝对路径：

```bash
: "${CUTOVER_EVIDENCE:?请提供原始证据目录的绝对路径}"
: "${CUTOVER_REVIEW_SHA256:?请指定独立审核过的四文件清单摘要}"
"${dc[@]}" run --rm --no-deps -T -e CUTOVER_REVIEW_SHA256="$CUTOVER_REVIEW_SHA256" \
  -v "$CUTOVER_EVIDENCE:/cutover-evidence:ro" rocketmq-topics --adopt-reviewed
```

入口校验项目名以及 `agent-stop.log`、`migration-plan.log`、`migration-apply.log`、`migration-after.log` 的原件。程序按上述文件顺序，以小写 SHA-256、两个空格、文件名、LF 组成清单，再计算整份清单的 SHA-256。对同一批已核对摘要的字节解析计划、写入及立即读回。审核者先验证停机范围、卷连续性和证据来源，再向执行者交付审核摘要；直接从待采用目录现算现填不能证明来源。[本次审核摘要](../改动记录/2026-11-21/Agent消费组停机迁移与上线接管.md)

已逐行核实当时六个主题全部 48 个目标原先缺失，每个源提交都等于该队列当时的队尾，apply 的每行读回和紧接着的计划均精确相等。八行订单读数在三阶段一致。当前 Broker 必须仍保留相同的 48 条源记录，目标须全部存在、在有效区间且达到各自的历史起点。接管复用在线订阅、组配置及旧组投递/重试核验，唯一的 Broker 写入是禁用消费的凭据组；成功后普通引导可重复运行。

原日志未记录旧版本逐批 POP 的历史 ACK 位图。此处依赖经核实的停机窗口、48 条已到队尾的原提交、即时读回和该 Broker 卷的连续性。运维若发现曾替换或恢复卷、重置组位点、混跑或业务漏处理，应暂缓接管并封存记录。任一文件缺失、摘要不匹配或当前读数矛盾时门禁退出；保留既有组位点，禁止倒写旧起点、补零或手工签发凭据。

## 回滚到七主题旧订阅

冻结生产和 outbox，停止所有新旧 Agent，等待在途处理与重试收敛，运行：

```bash
"${dc[@]}" run --rm --no-deps rocketmq-topics --rollback-stopped
```

只有凭据匹配、各组离线、重试和投递全部确认、旧位点仍可消费且所有目标都等于切换起点时才放行。旧组无提交且队列后来出现消息时也会拒绝，以免旧客户端从队尾起读。成功后仅撤销凭据，保留业务组、已建目标和所有提交位点。保持冻结，核实平台依赖健康并启用旧订阅：

```bash
VC_AGENT_SPLIT_TRIGGER_GROUPS=false "${dc[@]}" up -d --no-deps --wait agent
"${mq[@]}" consumerConnection -n rocketmq-namesrv:9876 -g cg_agent_trigger
```

核对原组七主题订阅和消费起点后恢复发布。此处仅在回滚门禁成功、已有依赖健康时跳过正向初始化依赖。若回滚被拒绝，保持冻结，保留两侧位点、ACK 和业务处理记录，制定前滚或逐事件补偿方案。再次正向切换必须重新通过停机迁移。

## 隔离验证

从仓库根目录运行 `GOCACHE=/tmp/voyacart-gocache bash deploy/compose/rocketmq/tests/verify-cutover.sh`。需要 Docker Compose、固定版本 RocketMQ 镜像、Go 工具链和 uuidgen。脚本使用新项目、新卷和内网地址，结束时清理该项目资源。

早期 `5d572ca` 验收记录中，目标已到 4、原组为 1 的队列被放行。此次修订将这种无凭据超前作为拒绝用例。Broker 对缺失提交返回 `QUERY_NOT_FOUND`，引导查询显式设置 `setZeroIfNotFound=false`。顺序投递和 ACK 取自 5.3.3 的持久化状态。[位点查询实现](https://github.com/apache/rocketmq/blob/rocketmq-all-5.3.3/broker/src/main/java/org/apache/rocketmq/broker/processor/ConsumerManageProcessor.java) · [顺序投递状态实现](https://github.com/apache/rocketmq/blob/rocketmq-all-5.3.3/broker/src/main/java/org/apache/rocketmq/broker/offset/ConsumerOrderInfoManager.java)
