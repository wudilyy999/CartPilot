# 商品搜索的关键词与向量混排

商品变更仍通过商品库的增量日志进入 Elasticsearch。配置 `VC_SEARCH_INFERENCE_ID` 后，独立选主任务批量读取缺少当前模型向量的已发布商品，每次最多 32 个。回写绑定物理索引的专属别名、文档序列号和主分片任期，期间下架或更新的商品由下一轮处理。商品上下架不等待模型推理。

查询长度达到四个字并使用相关度排序时，在 250 毫秒内请求查询向量，叠加关键词和向量得分。类目、属性、价格等过滤条件也传给向量召回，最终仍向商品服务核对可见性。模型未配置、超时、无有效向量都返回降级标记。每个端点 ID 应固定到一个模型版本，`VC_SEARCH_VECTOR_DIMENSIONS` 应与之相同。关闭端点并重启搜索服务即可恢复纯关键词。

使用前先在 Elasticsearch 配置有使用权限的 text_embedding 端点。集群的许可、模型、凭据和资源由部署方提供。[Elasticsearch 8 推理接口](https://www.elastic.co/guide/en/elasticsearch/reference/8.19/post-inference-api.html)

`go test -race ./services/search/...` 已通过，包括模型响应格式、按商品版本回写冲突、筛选、关闭与失败降级。测试向量由固定样本提供。真实模型召回率、推理成本和线上延迟未测量。见 [原始记录](../../../eval/verification/2026-11-20-semantic/race.txt)。

## 独审补充（58dcab3、4ed9188）

一批最多 32 件。遇到输入拒绝（HTTP 400、413、422）或无效向量时逐次拆半，确定单件后写入本模型五分钟退避；401、404、429、503 等返回整批错误。成功与退避都绑定该代写别名、序列号和主分片任期。商品目录变更整文档替换，下一版可立即重新处理。子批各有 15 秒预算且受选主取消控制，拒绝会增加推理次数；32 件全部拒绝时最多 63 次推理。回填查询会跳过退避期内同模型商品。

[实现](../../../services/search/internal/service/semantic.go) 的新映射随目录选主重建并切换新代，滚动升级应等新版目录发布后验收；旧严格映射可能暂时拒绝退避字段。关闭语义端点并重启可回到关键词搜索。HTTP 替身实测第 33 件继续回填、推理期间更新的商品拒绝过期写入、端点故障及慢拒绝。真实 Elasticsearch 映射、模型延迟与召回待协调。[最终短回归](../../../eval/verification/2026-11-20-soak-search-cache-k8s/final-go.log)

## 已发布 strict 索引首次退避（435822b）

旧索引未声明退避字段，首次单件退避可能得到 strict_dynamic_mapping_exception，部分 ES 响应将它包在 document_parsing_exception 中。现在只在原单件退避写入被严格映射拒绝时，对该代专属写别名添加 keyword 模型字段和 date 时间字段，取得 acknowledged 后按原序列号和主分片任期原样重发一次。这条路径复用已取到的推理结果。映射失败或重发再次失败时错误上浮。集群需授予该代映射更新权限；两个新增字段随该代索引保留，旧代码回滚后可忽略。

HTTP 替身模拟两种旧映射回执。修复后第 33 件继续回填；补字段期间更新的第一件商品拒绝旧 CAS，随后按新版本回填。短测及竞态测试通过。真实 ES 映射权限、版本响应和提供方仍待验。[旧版反例](../../../eval/verification/2026-11-20-soak-search-cache-k8s/incremental/baseline-red.log) · [语义复测](../../../eval/verification/2026-11-20-soak-search-cache-k8s/incremental/search.log) · [竞态复测](../../../eval/verification/2026-11-20-soak-search-cache-k8s/incremental/race.log)
