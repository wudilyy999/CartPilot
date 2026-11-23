# Docker 构建缓存清理与优化

## 需求与范围

用户要求清掉历史镜像、停止的验收容器和构建缓存，保留当前运行环境及数据库，并避免后续重复构建持续积累大量缓存。当前运行项目为 `vc-module-close`，30 个运行容器、三端入口 18481/18482/18483。基线主线为 `b40af54`，构建方式改动提交为 `1663dee`。操作前保存所有 Docker 数据卷名称、当前容器 ID、镜像引用及磁盘快照。

## 清理执行

- 按明确历史项目标签 `vc-platform-verify-20261118b`、`vc-go-accept-20261118`、`voyacart` 清理已停止容器，另处理三个明确属于之前验收的独立停止容器，共 73 个。Docker 删除容器时不使用删除卷选项。
- 清理八个历史 Voyacart 镜像标签，先核对当前所有容器的镜像 ID；运行中的后端及三端镜像全部保留。
- 根据 Go 全服务构建、Voyacart Web 打包、镜像复制路径及缓存依赖关系计算项目缓存集合，用精确缓存 ID 筛选，核对实际匹配集合后清理。第一轮回收 12.36 GB 构建缓存记账空间，第二轮普通 prune 无回收；第三轮以相同项目专属 ID 及 `--all` 清除剩余构建层记录，回收 15.89 GB。累计 28.25 GB 构建缓存记账空间。其他项目缓存以及仍有引用的镜像层保留。
- 原有 53 个数据卷名称一致，目前的 30 个运行容器 ID 完全一致。三端 HTTP 200，主库在售商品 3602 件、合成买家 1000 位。初次清理未重启当前应用，也未删除历史数据库卷。后续验证期间的服务恢复情况见下文。

| Docker 全局指标 | 清理前 | 清理后（新构建验证前） |
|---|---:|---:|
| 镜像 | 13.11 GB | 8.678 GB |
| 构建缓存 | 64.12 GB | 51.76 GB |
| 容器数 | 127 | 54 |
| 数据卷数 | 53 | 53 |
| 宿主可用空间 | 约 1.5 GiB | 约 16 GiB |

第三轮后全局默认 builder 缓存降至 35.87 GB，宿主可用空间一度约 29 GiB。构建缓存与镜像的共享层不能重复相加。本机其余 Docker 缓存包括其他项目及仍共享的层。RocketMQ 大块文件还存在稀疏分配，数据卷名义容量不等于宿主实际磁盘占用。

[清理前](../../../eval/verification/2026-11-19-docker-cleanup/before-docker-df.txt) · [历史容器与镜像操作](../../../eval/verification/2026-11-19-docker-cleanup/cleanup-containers-images.txt) · [缓存清理](../../../eval/verification/2026-11-19-docker-cleanup/cache-prune-result.txt) · [清理后](../../../eval/verification/2026-11-19-docker-cleanup/after-secondary-df.txt) · [三端与主库核对](../../../eval/verification/2026-11-19-docker-cleanup/after-clean-db-count.txt)。

## 后续构建方式

- [后端 Dockerfile](../../../deploy/compose/platform.Dockerfile) 仍生成原统一运行镜像；23 个程序各自使用独立 `COPY --link` 层，迁移及入口脚本独立。对应服务更新时可以复用其他程序的镜像层。增加构建期校验，确保全部程序进入最终镜像。Go 模块和编译使用项目命名的缓存挂载，编译并行度限定为 4。
- [前端 Dockerfile](../../../deploy/compose/web.Dockerfile) 先复制 pnpm 工作区与各包依赖清单，安装依赖，再复制页面和业务源码。依赖安装层供三端构建复用，pnpm 使用项目独立下载缓存。最终静态文件层独立复制。
- [构建器配置](../../../deploy/compose/buildkitd.toml) 使用项目独立的 Docker BuildKit builder，目标缓存上限 6 GB、保留预算 1 GB、目标可用空间 8 GB、并行构建步骤 2。正常入口 `make platform-build` 和 `make platform-up` 自动执行构建后回收，既有其他项目全局 builder 不受影响。日常构建不自动停止 builder，以免同时从不同工作树构建时中断其他任务。构建及清理命令的失败均应返回非零状态。缓存上限为构建后回收目标，构建期间仍需额外临时空间。
- 新镜像具有明确的项目标签，成功构建或部分构建失败时清理该标签下的无引用悬空镜像；正常 Compose 启动后再次清理。历史仍被任意容器引用的镜像由 Docker 保护。
- 原启动入口的首次秒杀消费组切换检查维持原 SQL，移除同一个 shell recipe 中的递归 make，避免 dry-run 执行真实 Docker 命令。

构建器使用 Docker 官方的容器驱动及 GC 配置，相关语义见 [BuildKit 配置](https://docs.docker.com/build/buildkit/toml-configuration/)、[镜像复制层](https://docs.docker.com/reference/dockerfile/#copy---link)、[独立构建器](https://docs.docker.com/build/builders/drivers/docker-container/)。未来直接运行 `docker compose build` 会使用其指定或默认的 builder；本项目日常入口应使用 `make platform-build`。回滚代码可恢复此前 Dockerfile 和 Makefile，原数据卷及当前运行环境独立保持。


## 验收与阶段失败

- 6.2 Astra High 分三轮审阅构建改动，修复回收条件、失败状态和 dry-run 执行问题。最终 dry-run 确认构建入口及升级命令展开正确。
- 冷构建阶段出现 Docker Hub 拉取超时、pnpm 下载超时和三个 Go 模块下载 EOF。保留原始失败日志，分开重试后端及三端。三个 Go 模块通过仅供本次验证的临时代理从已有本机模块缓存取得，使用仓库 go.sum 校验；生产 Dockerfile 未更改依赖来源。临时代理目录已清理。外部依赖冷下载仍受网络可用性影响。
- 初次 dry-run 验证暴露递归 make 误触发实际构建并打断正在运行的独立 builder，未覆盖当前运行镜像；修复后复测 dry-run 及正常构建。
- 后端实际镜像包含 23 个独立二进制复制层、23 个程序及 16 个迁移目录，三端镜像均包含入口 HTML、Nginx 模板及打包资源。初始 4 GB 预算引起依赖安装层过早回收，调整为 6 GB 后重新加载 builder 配置，以独立标签执行完整 make platform-build，四个镜像均构建成功，pnpm 安装步骤与 Go 编译步骤命中缓存，构建后独立缓存为 4.11 GB。最后逐个检查三端镜像的静态内容。
- 构建验证期间，原运行环境的 merchant、marketing、inventory 三个服务因 RocketMQ 路由请求超时耗尽启动重试而退出，非 OOM；使用原容器 ID 恢复。最终 30 个运行容器 ID 与原基线完全一致，全部带健康检查的容器 healthy，三端 HTTP 200。数据库复查使用压测脚本的合成买家 ID 区间，3602 件在售商品、1000 位合成买家与清理后的基线一致。原 53 个数据卷逐项核对一致。
- 仅删除本次四个验证镜像标签、其悬空镜像和新 builder 验证缓存（4.11 GB），后者清理至 0 B 并移除 builder。当前四个生产运行标签的镜像 ID 保持不变。下次 make platform-build 自动创建专属 builder。验收不替代业务功能全量联调，本次没有修改应用功能或部署新镜像。

[冷构建失败](../../../eval/verification/2026-11-19-docker-cleanup/build-check-final.txt) · [后端构建复测](../../../eval/verification/2026-11-19-docker-cleanup/build-backend-seeded.txt) · [最终完整构建](../../../eval/verification/2026-11-19-docker-cleanup/build-final-6gb.txt) · [最终构建器策略](../../../eval/verification/2026-11-19-docker-cleanup/builder-inspect-final.txt) · [后端层验收](../../../eval/verification/2026-11-19-docker-cleanup/backend-image-layers.txt) · [三端资源验收](../../../eval/verification/2026-11-19-docker-cleanup/web-final-image-verify.txt) · [原服务恢复](../../../eval/verification/2026-11-19-docker-cleanup/recovery-core-status.txt) · [最终健康状态](../../../eval/verification/2026-11-19-docker-cleanup/final-health.txt) · [最终数据卷](../../../eval/verification/2026-11-19-docker-cleanup/final-volumes.txt) · [最终数据库计数](../../../eval/verification/2026-11-19-docker-cleanup/final-db-count.txt)。

## 最终磁盘结果

| 指标 | 操作前 | 最终 |
|---|---:|---:|
| Docker 镜像 | 35 个 / 13.11 GB | 28 个 / 9.01 GB |
| Docker 构建缓存 | 64.12 GB | 35.87 GB |
| Docker 容器 | 127 个 / 30 个运行 | 54 个 / 30 个运行 |
| 数据卷 | 53 个 | 53 个 |
| Docker.raw 实际占用 | 约 77 GiB | 约 48 GiB |
| 宿主可用空间 | 约 1.5 GiB | 约 29 GiB |

最终镜像数量包含新下载的 BuildKit 构建器基础镜像，便于后续使用。保留其他项目的资源及历史数据卷。最终磁盘数据是全局快照，受运行实例正常写入影响。

[最终 Docker 空间](../../../eval/verification/2026-11-19-docker-cleanup/final-docker-df.txt) · [宿主磁盘](../../../eval/verification/2026-11-19-docker-cleanup/final-space.txt) · [Docker.raw](../../../eval/verification/2026-11-19-docker-cleanup/final-docker-raw.txt) · [证据内容指纹](../../../eval/verification/2026-11-19-docker-cleanup/内容指纹-SHA256.txt)。


## 追加清理全局构建缓存

用户确认继续清理其他项目可回收的构建缓存，同时保留现有运行环境及数据库。此次清理范围扩展至 Docker Desktop 默认构建器，不删除容器、镜像标签或数据卷。

剩余 590 条缓存记录按构建步骤、父子依赖和明确项目路径推断来源，BuildKit 无法为每条共享记录提供唯一项目标签，故以下为名义大小的估算归属，不能直接作为宿主释放空间相加。

| 来源 | 名义缓存 | 独占可回收 |
|---|---:|---:|
| Aster | 25.61 GB | 4.29 GB |
| Eventide | 3.04 GB | 2.09 GB |
| Voyacart | 0.95 GB | 0 GB |
| 共享基础镜像 | 0.97 GB | 0.69 GB |
| 通用或无法唯一归属 | 5.30 GB | 3.53 GB |

执行默认构建器全量可回收缓存清理（含内部构建记录），清理命令成功退出，共移除 577 条记录（名义大小 35.17 GB），保留 13 条 Docker 标记为不可回收的共享记录，合计 705.6 MB。最终可回收缓存为 0 B。镜像、容器及数据卷清单与操作前逐项一致；30 个运行容器 ID 一致，三端 HTTP 200，数据库在售商品 3602 件、合成买家 1000 位，核对通过。

| 指标 | 追加清理前 | 追加清理后 |
|---|---:|---:|
| 默认构建器缓存 | 35.87 GB | 705.6 MB |
| 可回收缓存 | 10.61 GB | 0 B |
| Docker.raw 实际占用 | 约 48 GiB | 约 16 GiB |
| 宿主可用空间 | 约 29 GiB | 约 62 GiB |

[来源归属](../../../eval/verification/2026-11-19-docker-cache-audit/cache-project-summary.txt) · [构建缓存原始记录](../../../eval/verification/2026-11-19-docker-cache-audit/cache-before.jsonl) · [清理操作](../../../eval/verification/2026-11-19-docker-cache-audit/cache-prune.txt) · [最终 Docker 空间](../../../eval/verification/2026-11-19-docker-cache-audit/final-docker-df.txt) · [最终健康状态](../../../eval/verification/2026-11-19-docker-cache-audit/final-health.txt) · [数据卷](../../../eval/verification/2026-11-19-docker-cache-audit/final-volumes.txt) · [数据库计数](../../../eval/verification/2026-11-19-docker-cache-audit/final-db-count.txt)。

[证据内容指纹](../../../eval/verification/2026-11-19-docker-cache-audit/内容指纹-SHA256.txt)。
