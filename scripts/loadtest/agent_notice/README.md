# 买家提醒延迟与千笔关单验收

两条命令串行执行，分别产出独立证据目录。订单实验使用 1000 个已存在的合成买家、1000 笔新交易和一次屏障释放的 1000 个取消请求。物流实验使用一笔新交易、一条已开启的跟进规则和一个真实买家会话。后者是单样本延迟，不能据此外推千条通知的吞吐或分位数。

## 准备

从本工具所在工作树的根目录执行。需要 Python 3.9+、仓库要求的 Go、已有 `vc-module-close` 栈和 round4 的合成商店 920010。复用 go_burst 的买家 9700000 起、地址 9800000 起及 SKU 9601500 起的种子数据。物流样本另用 SKU 920004。买家入口默认 18481，商家 18482，Jaeger 19686，均为本机。数据库通过全局参数 `--mysql` 指定同栈包装脚本（从容器密钥文件读取口令）。不要开启 shell 调试回显。

```sh
MAIN=$(git rev-parse --show-toplevel)
TOOL=scripts/loadtest/agent_notice
: "${MYSQL_WRAPPER:?请指定当前隔离数据库的访问包装脚本}"
ART=$(mktemp -d "${TMPDIR:-/tmp}/vc-agent-notice.XXXXXXXX")
OUT="$MAIN/eval/verification/$(date +%F)-agent-notice-$(basename "$ART")"
FIXTURE=$(cat "$MAIN/eval/verification/2026-11-19-payment-sync/fixture.txt")
IMAGE=voyacart-platform:round4-local
ARCH=$(docker image inspect "$IMAGE" --format '{{.Architecture}}')
GOCACHE=/tmp/voyacart-gocache CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" \
  go build -o "$ART/burst" "./$TOOL"
```

每次 `--out` 传入尚不存在的目录。保留运行镜像版本、初始积压、轮询间隔、判定阈值、是否关联 Chrome，供同条件复测。若本地当前验收镜像标签不同，指定已有兼容镜像即可。仅在已获准写入的隔离验收栈运行。订单驱动、必要的收尾及可选重投均复用指定镜像，以 `--rm --pull never` 运行临时客户端。浏览器档需要本次买家页面及同版本观察器。

## 千笔确实应送达的物流异常

在同一隔离栈运行 `GOCACHE=/tmp/voyacart-gocache bash scripts/loadtest/agent_notice/wave.sh 1000`。传入 2 可先核对整个链路。独立负载进程只挂载当前项目的测试密钥，以只读根文件系统运行，退出后回收。

签收指定源码时先设置 `VC_NOTICE_AGENT_REV` 为预期助手提交的完整哈希，保留命令退出码与日志中的镜像 ID。

每次建立独立合成账号与本轮商品，使用账号服务签发的会话。每位买家最多有 16 个已发货订单，低于一天 20 条的正常提醒上限。准备阶段走真实下单、模拟支付、商家发货；预设暂停的订单跟进规则使用买家助手会话里已有的授权主体，再经买家接口启用。本轮订单及交易记录留于隔离库。不会调用真实支付渠道或承运商。

准备齐全后同时释放全部承运商请求，检查所有请求的在途区间有交集。承运商签名、物流事务、消息消费、规则核对和站内信均执行正式代码。最后一个回调返回时开始计算追平时间。按物流事件、规则、买家身份、消息 ID 和对话链接逐条核验，分别报告送达记录已齐和所有买家列表读回的上界。此档测列表可读性；真实屏幕首现用下文 Chrome 档另测。

## 千并发订单

```sh
python3 "$TOOL/accept.py" --mysql "$MYSQL_WRAPPER" --out "$OUT/orders" --timeout 300 orders \
  --binary "$ART/burst" --image "$IMAGE" -n 1000
```

- 准备并发为 8，调用正式订单 RPC `CreateCheckout → PlaceOrder`。每人购买一件独立 SKU，主测前等待本批建单消息全数发布并采集旧水位。小规模诊断可指定 `-n 1` 等值，报告保留实际数量。
- 所有 goroutine 就绪后释放屏障，逐买家调用 `CancelByBuyer`，每笔 RPC 等待预算 10 秒。记录每笔首次请求的单调起止、代码、买家、订单、交易、幂等键，与准备清单逐笔核对。按半开区间统计客户端同时在途峰值；`-n 1000` 要求 1000 个独立身份、1000 次首轮成功和实测峰值 1000。输入结束取最后一个 RPC 完成时刻，不含建单时间。只核对这批新交易；不复用历史积压充数。
- 等全部独立关单 outbox 发布，再冻结 `cg_agent_trigger / vc_order` 的 8 个 broker 高水位。使用 RocketMQ 5.3.3 的 `consumerProgress` 逐队列比较；后到消息不抬高本轮门槛。初始积压写入 `before_burst`，不同初始积压应分别解读。未追平或缺一个队列均不能通过。[RocketMQ 输出字段](https://github.com/apache/rocketmq/blob/rocketmq-all-5.3.3/tools/src/main/java/org/apache/rocketmq/tools/command/consumer/ConsumerProgressSubCommand.java)
- 逐交易核对本轮买家取消原因、交易和店铺单关闭、库存释放、支付关闭标记、营销关单结果和对应事件消费回执。助手追踪、队列水位、关单业务和营销回执并行观测。按每笔 outbox 的 trace ID 和父 span ID 匹配 `agent / vc_order` 的直接成功消费者跨度；重试取最早一次匹配的成功，保留失败、缺失和部分成功记录。需要该栈的正常全量追踪与足够留存，跨度丢失会留下缺失清单并退出失败。
- `close_result.agent_drain_s` 取最后一笔成功助手消费结束减输入结束，最小为 0；使用同一 Docker VM 的时钟。队列追平另报最后未齐与首次齐全的观察窗口，业务结果另报观测上界。可事先设 `--max-drain-s`；默认观察窗 300 秒，`--queue-poll` 默认 2 秒，Jaeger 导出查证另给 `--trace-timeout` 默认 90 秒。`notice_check` 用每笔关单事件号核查助手待处理项、触发记录、死信和站内信幂等键；实际通知数必须为 0。
- 营销默认 `--marketing-mode wait`，要求逐笔消费回执及营销关单结果齐全。选择 `--marketing-mode observe` 时，在其他阶段结束后记录一次 `marketing_projection` 的已匹配数与缺失交易。该档通过时只对已要求的门禁给出通过结论，营销缺口见该行。
- 建单前持久化本轮买家与请求键。无论首轮成败，收尾均按主库重新核对归属，仅对本轮仍待付款的单店订单调用取消，再逐交易核对关单、指定 SKU 的预占释放状态及释放流水。收尾保留独立原因和证据，首轮失败依然判失败。驱动中断、收尾失败时见下方恢复命令。

## 新订单物流异常与 Chrome 对接

选一个过去 24 小时未触发过提醒的合成买家索引（0–999）。例如 `--buyer-index 17` 对应买家 9700017、地址 9800017；真实新订单号在发货后导出。商家凭据可用私有文件 `--merchant-token-file` 传入已选 920010 店的有效令牌，或用 `--fixture` 读取原验收设施的新验证码及密码。

```sh
PRIVATE=$(mktemp -d "${TMPDIR:-/tmp}/vc-notice-chrome.XXXXXXXX")
# 使用 fixture 登录时，沿用原验收脚本生成新商家验证码
"$FIXTURE/bootstrap.sh" "$MAIN" "$FIXTURE" captcha >/dev/null
python3 "$TOOL/accept.py" --mysql "$MYSQL_WRAPPER" --out "$OUT/notice" --timeout 180 notice \
  --fixture "$FIXTURE" --buyer-index 17 --private-dir "$PRIVATE" --ready-timeout 120
```

同机另一终端在工具输出“等待 Chrome”后，从本工作树用相同的 `PRIVATE` 路径运行观察器。

```sh
node scripts/loadtest/observe_buyer_notice.cjs "$PRIVATE" http://127.0.0.1:18481
```

1. 工具以合成买家短信登录，走买家立即购买、模拟钱包付款和商家发货入口。核对买家及物流主库的已发货订单与新运单。
2. round4 隔离模型的可调用工具白名单缺少 `propose_automation`。准备阶段在事务内只新增本轮暂停的 `logistics_follow` 和订单 watch，复制新对话实际运行携带的买家主体与会话，先持久化本轮规则、买家、会话、订单和请求键，再经买家正式 PATCH 接口启用。测量范围从异常事务提交开始，不覆盖提案生成。该准备方式不会预写核对结果、站内信或消费回执。样本结束后暂停本轮规则，保留业务事实。
3. 工具原子发布私有 `browser-input.json`，权限 0600，内容为 `{order_no, timeout_s, session:{access_token, refresh_token, user}}`。仅使用本人拥有的 0700 目录，与仓库和证据分开。Chrome 使用同源 localStorage 键 `vc.buyer.session.v2`，预先打开 `/messages?type=assistant`，保持前台；确认助手筛选列表已成功渲染，且没有本订单的旧提醒（含屏外记录），安装观察器后独占创建 `browser-ready`。每轮使用新目录。
4. 工具收到 ready 后移除私有输入文件，记录列表阴性基线，经模拟承运商正式签名入口上报一次异常。观察器依赖页面原有的 Shell `/events` 刷新与 30 秒兜底，检查前台、焦点、正文订单号、助手类型和实际视口可见性。Chrome 以可见性交叉观察器首次采样时间（100 毫秒最小采样间隔）原子发布 `browser-seen.json`，内容为 `{order_no, message_id, seen_unix_ms}`。消息 ID 保留原始字符串并与列表及业务回执对账。DOM 按可见性采样时刻判定是否超时；落盘、读文件和事后数据库核验分别计时。这里测的是无头 Chrome 前台页面的视口可见性。
5. 去掉 `--private-dir` 可单独验收买家正式列表。`--poll-ms` 默认 200。列表响应必须有该订单号、助手类型和新对话链接，且消息 ID 必须与该事件的 fired、notified 回执及买家通知幂等键一致。可独立预设 `--max-latency-ms` 和 `--max-dom-ms`，均按上界判定。

### 读取证据

`events.jsonl` 每行一个阶段。退出码 0 且最后阶段为 `passed` 表示所选档位通过。失败保留已观测的行。凭据只用于请求及私有浏览器交接，证据不包含 session、令牌、验证码、浏览器存储或消息原文。

| 阶段 | 跨工具关联与时间 |
| --- | --- |
| `eligible` / `await_browser` | 本轮买家、订单、运单、任务、对话 |
| `source_commit` | `buyer_id, order_no, event_id, commit_epoch_us`；另列物流主库状态更新时间、轨迹与 outbox 写入时间（UTC） |
| `list_poll` / `notice_result` | 每次列表请求的单调起止、匹配消息 ID；最后阴性请求开始到首次阳性响应结束围住可见时间。延迟区间还含数据库时钟校准往返误差 |
| `browser_result` | `order_no, buyer_id, message_id, seen_unix_ms, commit_epoch_us` 及考虑时钟偏差和 1 毫秒时间精度的 DOM 延迟区间 |
| `published` / `frozen_cutoff` / `queues_caught` / `agent_success_us` | 每笔关单事件、固定队列目标、消费进度及实际成功处理时间 |

显式精确档 `--commit-clock binlog` 在 MySQL 8.4 容器内按本轮唯一轨迹标记匹配已提交事务，读取主库 binlog 的 `original_commit_timestamp`（Unix 微秒）。只输出目标时钟。要求容器有 mysqlbinlog、bash、awk 且触发窗口内未轮转。默认 `bracket` 档使用回调发起和成功返回夹住真实提交时刻，并用本轮不可变的轨迹创建时间收紧下界。输出 `commit_epoch_us=null`、MySQL 时间区间 `commit_db_epoch_bounds_us` 和同机 Chrome 可直接对齐的 `commit_host_epoch_bounds_us`（均为 Unix 微秒）。旧版现场前测已成功触发业务，未取到唯一的 binlog 提交时间，原因尚未现场定因；保留该轮失败证据。精确档不会静默降级。两种精度应分开比较。列表、DOM 和数据库时钟各自标注；承运商事件时间、通知入库时间均不作为 DOM 首现。[MySQL 提交时钟定义](https://dev.mysql.com/doc/refman/8.4/en/replication-delayed.html)

### 同一事件重投

在隔离栈另开一轮 `notice`，选一个符合配额的买家和全新的输出目录，显式附加以下客户端。一次正常提醒只能验证首次触发，重投档通过还要求出现 `replay_result`。

```sh
GOCACHE=/tmp/voyacart-gocache CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" \
  go build -o "$ART/replay" "./$TOOL/replay"
python3 "$TOOL/accept.py" --mysql "$MYSQL_WRAPPER" --out "$OUT/replay" --timeout 180 notice \
  --fixture "$FIXTURE" --buyer-index 18 --replay-binary "$ART/replay" --image "$IMAGE"
```

核对本轮已发布 outbox、订单、买家、运单和已通知的活动规则后，工具把同一业务信封投到原 topic、tag、key 和 FIFO 分组。投递副本仅替换顶层追踪父跨度。独立的成功消费者跨度证明第二次确实处理，此后比较两份一致读快照中的触发数、业务回执、消息 ID、待处理项和死信。保留发布源指纹及两次快照。示例使用 `--fixture` 时须先为这次登录取得新的商家验证码，也可传私有令牌文件。

### 中断恢复

恢复使用同一验收栈、原始证据目录和新的恢复输出目录。订单恢复与原进程互斥，核查本轮建单、补偿两个命名容器均已退出后，从主库按 `orders-intent.json` 查找可能已提交但丢失回执的订单。收尾只取消归属匹配的单店待付款订单。规则恢复只对 `rule-cleanup.json` 中完整匹配的本轮活动规则置为暂停，并读回终态。两个恢复命令都可用新的输出目录重复执行。恢复成功只证明收尾成功；原轮次证据保留。

`--timeout` 分别限制等待完整建单回执、完整首轮关单回执和本地驱动退出的时间；补偿调用使用收尾窗口的剩余时间。确认客户端未启动的键与收到明确业务拒绝的键分别记录在 `submission_outcomes`。无确定回执的键会在窗口内反复查主库。首次查空后出现的本轮待付款单同样收尾并复核库存。窗口结束仍有未知键、或无法确认容器退出时，进程失败退出并写入 `orders-recovery-pending.json`，其中有待查键、可能活动的容器名和原轮目录 `from_out`。后续恢复沿用该原轮目录。

```sh
python3 "$TOOL/accept.py" --mysql "$MYSQL_WRAPPER" --out "$OUT/orders-recovery-1" recover-orders \
  --from-out "$OUT/orders" --binary "$ART/burst" --image "$IMAGE"
python3 "$TOOL/accept.py" --mysql "$MYSQL_WRAPPER" --out "$OUT/notice-recovery-1" recover-notice \
  --from-out "$OUT/notice"
```

进程被强制终止时，私有目录可能仍留有含会话的 `browser-input.json`。恢复后由该轮操作者移除私有交接文件。正常样本暂停本轮规则。若启用回执未知或执行手工恢复，先核对规则归属，再将本轮规则置为 completed 并读回；迟到的启用请求会遇到终态冲突。订单、已发出的通知、触发记录和流水保留供复核。

### 离线回归

```sh
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s scripts/loadtest/agent_notice -v
node --test scripts/loadtest/observe_buyer_notice.test.cjs
GOCACHE=/tmp/voyacart-gocache go test -tags interview ./scripts/loadtest/go_burst -run '^TestInterviewReceiptLoss$'
```
