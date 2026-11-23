# Go 商品服务与买家网关目录路由

## 需求

把买家浏览商品的核心链路（首页、类目、搜索、详情、评价、对比、店铺）从模拟数据迁到 Go 后端，并接入现有买家网关。

## 变更

- 提交 `cd47995`：product 服务与迁移（类目、店铺、SPU/SKU、详情、评价、收藏）；Kitex IDL `api/idl/product.thrift` 与生成代码；类目树、搜索、详情、评价、对比、店铺七个接口。
- 提交 `7fe09b6`：买家网关接入商品服务，新增 `gateways/buyer-gateway/catalog.go`，覆盖 `/home`、`/categories`、`/search`、`/products/:id`、`/products/compare`、`/shops/:id` 等，网关内用 Redis 实现收藏、足迹、关注店铺；`VC_PRODUCT_SERVICE_ADDR` 连商品服务。
- 提交 `daccb05`：按 gpt-6-astra / high 审阅修复。扩 IDL：类目补层级、搜索补 `brand_ids`/`rating_min`/`free_shipping`/`kind`、响应补 `price_ranges`/`corrected_query`、对比字段 `diff`→`different`、评价补筛选与游标与星级统计、店铺商品补 q/sort/cursor。SKU 增 `available`、SPU 增 `source`、评价增 `status`/`reply`，并补价格索引。
- 让商品卡的最低价比价与划线价来自同一最便宜 SKU（窗口函数）；库存状态与限购读 `available`；facet 基于只应用关键词的集合（品牌 facet 叠加类目），用 `COUNT` 按 SPU 计；时间统一 UTC 毫秒。
- Compare 去重、属性名取并集、输出所有行并标差异；JSON 解析、收藏查询、评价摘要的错误不再吞掉。
- 网关补 `parent_id` 之外的新增筛选映射、`price_ranges`/`corrected_query` 透传，并适配新 IDL 签名。

## 验证

- `go build ./...`、`go vet ./...` 通过。
- `go test -race -count=1 ./gateways/... ./services/...` 全绿：买家网关、user 服务、product 服务均通过（含 testcontainers 真实 MySQL/Redis）。
- product 服务三组集成测试覆盖：类目与搜索（关键词、品牌、价格分面、最低价/划线价一致）、详情与 SKU（库存状态、限购、评价摘要、404）、对比与店铺（2–4 校验、属性差异、冻结店铺过滤）。

## 失败与修复

- `price_asc` 排序触发 `only_full_group_by`：把最低价计算改为派生表（后用窗口函数取最便宜 SKU）。
- facet 用 `COUNT(*)` 在多 SKU 下重复计数（审阅 P0）：改为按 SPU 计，且 facet 条件与主查询分离。
- 最低价与划线价取自不同 SKU（审阅 P0）：改为同一最便宜 SKU 的两个价格。
- SKU 库存状态与限购写死（审阅 P1）：迁移加 `available`，按 mock 规则计算。
- JSON 解析与收藏查询吞错（审阅 P1）：全部上抛。
- 评价查询因 JOIN 产生列名歧义：where 中列加 `r.` 别名。
- 网关测试 mock 未按 IDL 变更更新签名与字段名：同步改 `ListReviewsReq` 与 `Different`。
- 测试断言把默认 relevance 排序当成价格排序：显式传 `sort=price_asc`。

## 未完成

- 首页 `hero`/`editorial`、秒杀摘要、商品券仍为空（依赖 marketing 服务，尚未实现）。
- 类目 `children` 按 kind 分组、搜索同义词纠正、向量融合检索、商品与店铺写接口尚未实现。
- 服务与网关尚未接入编排、未做真实端到端联调。
