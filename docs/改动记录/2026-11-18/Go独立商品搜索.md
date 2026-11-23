# Go 独立商品搜索

买家搜索、联想、热搜和助手商品查找使用独立的 Search RPC。商品库通过游标只导出在售、店铺可经营的商品。选主任务分批写入 Elasticsearch 候选索引，全部写入并刷新后切换别名。查询按关键词、价格、评分、分类、品牌和属性筛选，返回总数和对应分面，批量回主库复核卡片可见性。热搜按 Redis 小时桶对商品计分，展示前复核可见性。热点缓存没有买家输入原文。

- 源码 [搜索进程](../../../services/search/cmd/main.go)、[索引发布](../../../services/search/internal/service/elastic.go)、[目录导出](../../../services/product/internal/service/search_index.go)、[买家路由](../../../gateways/buyer-gateway/catalog.go)。集成版本 `2e583e9`、`1139af2`。
- GPT‑6.2 Astra High 审阅确认长属性可能阻断索引，以及首次索引失败会挡住其他买家页面。本轮增加关键词字段长度上限、移除买家网关对 Search 就绪的硬依赖、隔离 Elasticsearch 容器网络，并补齐中文单字、选项拆分及下架商品热搜过滤。搜索快照分页与分面存在当前索引的可见延迟，订单下单以交易域当前快照为准。
- 搜索默认使用 Elasticsearch CJK 词法分析，按默认排序处理自然语言长查询时明确返回向量检索降级。Canal、嵌入和向量召回暂无部署验证。Compose 启用 core，买家配置 `VC_SEARCH_SERVICE_ADDR`。回滚可撤下该变量恢复商品服务查询，保留索引卷。
- Elasticsearch 8 的别名提交与批量导入分别按 [上游别名 API](https://www.elastic.co/docs/api/doc/elasticsearch/v8/operation/operation-indices-update-aliases) 和 [批量 API](https://www.elastic.co/docs/api/doc/elasticsearch/v8/operation/operation-bulk)。当前生产流量和索引延迟未知。
