# Go 四模块联调验收

本轮对应付款状态延迟、指定商品券、买家助手写入与独立搜索增量同步。应用最终源码 `2d2a580`，隔离 Docker Compose 的构建快照 `9e67cf8`（两者之间只有改动记录）。项目为上次隔离验收使用的 `vc-module-close`，重新构建公共 Go 镜像和全部三端 Web 镜像，前滚迁移完成，30 个服务容器运行。原始证据见 [构建版本](../../../eval/verification/2026-11-19-platform-close/compose-revision.txt)、[Go 构建](../../../eval/verification/2026-11-19-platform-close/compose-go-build.txt)、[Web 构建](../../../eval/verification/2026-11-19-platform-close/compose-web-build.txt)、[迁移](../../../eval/verification/2026-11-19-platform-close/compose-migrate.txt)、[运行状态](../../../eval/verification/2026-11-19-platform-close/compose-final-running.txt)。

## 结果

| 验收项目 | 结果 |
|---|---|
| 付款到订单主库状态 | 六次针对性实际模拟付款平均 0.192 秒，最大 0.300 秒；最终三端流程 0.225 秒，旧记录为单次 91.7 秒 |
| 指定商品券 | 指定范围创建与本店归属核对、商品页过滤、未适用商品排除门槛、1000 分优惠全部分配给适用行，实际下单分摊通过 |
| 买家助手 | 加购、混合改量及移除、领指定商品券、申请售后、结算提交，均经只读预览与用户确认，重放回执通过 |
| 独立搜索 | 中文搜索、联想及热搜通过；改价 1.399 秒，下架 2.036 秒，上架 2.091 秒，恢复价格 1.922 秒；ES 物理索引未切换 |

[完整三端业务流程](../../../eval/verification/2026-11-19-platform-close/three-sides-final.txt)通过。买家、商家、运营首页使用 Chrome 打开，业务操作通过同源 Web HTTP 接口执行，覆盖登录、支付、物流、评价、运营审核和各新增功能。实际使用 MySQL、Redis、etcd、RocketMQ 与 Elasticsearch；支付、承运商和模型采用隔离协议夹具。

异常与复测留档。初次中文搜索联想遇 ES 500ms 查询预算超时，暖起后正常；重复使用原合成买家触发真实短信频控，改用新合成身份执行常规登录；首轮新合成身份已经通过全部新增业务操作，最后查售后时测试脚本误把页面路由当成复数形式 API 路径，修正后整轮通过。合成目录早期使用缺省 MySQL 客户端字符集导致乱码，采用显式 utf8mb4 更新本轮固定测试数据。[首次](../../../eval/verification/2026-11-19-platform-close/three-sides-first.txt) · [频控](../../../eval/verification/2026-11-19-platform-close/three-sides-after-cooldown.txt) · [路径失败](../../../eval/verification/2026-11-19-platform-close/three-sides-fresh-buyer.txt)。

## 回归与审阅

- 源码 Go 包竞态短测 37 个包通过，168 项通过，501 项短测跳过；构建和 vet 通过。首次执行 `./...` 将前序保留在 eval/verification 的 Go 实验源码也纳入包列表，导致实验包失败；按源码包清单重新运行并保留原始证据。[源码包清单](../../../eval/verification/2026-11-19-platform-close/go-source-packages.txt) · [最终结果](../../../eval/verification/2026-11-19-platform-close/go-race-source.jsonl)。
- 买家 26、商家 22、运营 26、API 客户端 2 项 Web 测试通过，全部工作区类型检查及三端构建通过。递归测试首次包含无测试文件的 UI、mock 包，后一次并行测试出现渲染等待超时，保留日志，按具有测试的四个包单 worker 复测，通过全部原业务断言。
- GPT‑6.2 Astra High 完成四模块独立审阅、多轮修复及复审。购物车锁内事实、售后期限与权威订单、支付乱序、范围券分摊、失败回执、迁移前滚与搜索传输故障恢复已处理。详情见当日各模块记录。生产吞吐、高峰延迟、真实第三方支付与物流及完整真实模型 Harness 尚未验收，模型契约确定性部分 1499 项通过。商家助手的改价和库存写入属于后续独立功能。
- 实库回归及搜索故障恢复分别见 [付款](Go付款消息同步.md)、[指定商品券](Go指定商品券.md)、[助手写入](Go买家助手写入.md)、[增量搜索](Go搜索增量索引.md)。

## 缓存与环境

付款专项与最终验收后清理本任务的可重建编译缓存。共享 Go 缓存最终 5.0 GiB 降至 8 KiB，Docker 分三次记录回收 0.9004 GB、0.7649 GB、1.024 GB，尝试清理此前本项目的构建输出缓存并清理临时浏览器缓存。最终检查主机磁盘可用约 9.7 GiB，保留验收运行环境及数据库卷。[主机清理](../../../eval/verification/2026-11-19-platform-close/cache-clean-host.txt) · [Docker 清理](../../../eval/verification/2026-11-19-platform-close/cache-clean-finished.txt)。

本地隔离验收入口使用 18481（买家）、18482（商家）、18483（运营），各服务同版本。真实渠道及高并发生产负载需另行验收。
