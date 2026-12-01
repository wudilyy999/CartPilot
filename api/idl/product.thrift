// product 服务：类目、店铺、商品、搜索与评价（docs/platform/04 §2-3）。时间为 UTC 毫秒，ID 为 i64，网关转字符串。
include "inventory.thrift"
include "shopstats.thrift"
namespace java dev.cartpilot.contract.product

struct Category {
  1: required i64 id
  2: required string name
  3: required string tagline
  4: required i32 product_count
  5: optional i64 parent_id
  6: optional i32 level
  7: optional list<CategoryAttribute> attributes // 类目属性模板；未配置模板的类目不限制属性
}
struct CategoryAttribute {
  1: required string name
  2: required string input_type        // text / select / multi_select / number
  3: optional list<string> options
  4: required bool required
}
struct CategoriesResp { 1: required list<Category> items }

struct ShopBrief {
  1: required i64 id
  2: required string name
  3: required string wordmark
  4: required double rating
  5: required i32 followers
}
struct Shop {
  1: required i64 id
  2: required string name
  3: required string wordmark
  4: required double rating
  5: required i32 followers
  6: required string intro
  7: required i32 product_count
  8: required string opened_at
  9: required bool followed
}

struct Sku {
  1: required i64 id
  2: required map<string,string> spec
  3: required i64 price_cents
  4: optional i64 original_price_cents
  5: required string stock_state      // in_stock / low / out
  6: optional string stock_hint
  7: required i32 purchase_limit
}

struct ProductCard {
  1: required i64 id
  2: required string title
  3: required string brand
  4: required string subtitle
  5: required string image
  6: required i64 price_cents
  7: optional i64 original_price_cents
  8: required double rating
  9: required i32 review_count
  10: required string sales_label
  11: required string shop_name
  12: required list<string> tags
}

struct ProductDetail {
  1: required i64 id
  2: required string title
  3: required string brand
  4: required string subtitle
  5: required string description
  6: required list<string> images
  7: required i64 category_id
  8: required string category_name
  9: required list<Highlight> highlights
  10: required list<Attr> attributes
  11: required list<SpecDim> spec_dims
  12: required list<Sku> skus
  13: required double rating
  14: required i32 review_count
  15: required string sales_label
  16: required ShopBrief shop
  17: required bool favorited
  18: required string data_notice
}
struct Highlight { 1: required string label; 2: required string detail }
struct Attr { 1: required string name; 2: required string value }
struct SpecDim { 1: required string name; 2: required list<string> values }

struct SearchReq {
  1: optional string q
  2: optional i64 category_id
  3: optional string brand
  4: optional i64 price_min_cents
  5: optional i64 price_max_cents
  6: optional bool in_stock
  7: optional string sort
  8: optional i32 page
  9: optional i32 page_size
  10: optional list<string> brand_ids
  11: optional double rating_min
  12: optional bool free_shipping
  13: optional string attrs
  14: optional string kind
}
struct Facet { 1: required string id; 2: required string name; 3: required i32 count }
struct PriceRange { 1: required i64 min_cents; 2: optional i64 max_cents; 3: required i32 count }
struct SearchResp {
  1: required list<ProductCard> items
  2: required i32 total
  3: required i32 page
  4: required i32 page_size
  5: required list<Facet> categories
  6: required list<Facet> brands
  7: optional list<string> degraded
  8: required list<PriceRange> price_ranges
  9: optional string corrected_query
}

struct Review {
  1: required i64 id
  2: required i32 rating
  3: required string content
  4: required string spec
  5: required string author
  6: required string created_at
  7: required list<string> images
  8: optional string reply
}
struct StarCounts { 1: required i32 one; 2: required i32 two; 3: required i32 three; 4: required i32 four; 5: required i32 five }
// next_cursor 为最后一条的 "创建毫秒:id"，has_more 为 true 时才有；average、count、star_counts 统计该商品全部可见评价。
struct ListReviewsResp { 1: required list<Review> items; 2: required double average; 3: required i32 count; 4: optional StarCounts star_counts; 5: optional string next_cursor; 6: optional bool has_more }

struct CompareReq { 1: required list<i64> spu_ids }
struct CompareRow { 1: required string name; 2: required list<string> values; 3: required bool different }
struct CompareResp { 1: required list<ProductCard> products; 2: required list<CompareRow> rows }

struct GetReq { 1: required i64 id; 2: optional i64 user_id }
struct SkuSnapshot {
  1: required i64 sku_id
  2: required i64 spu_id
  3: required i64 shop_id
  4: required string title
  5: required string image
  6: required string spec
  7: required i64 price_cents
  8: required i32 purchase_limit
  9: optional string spec_label         // 规格值按规格维度顺序以 " · " 连接
  10: optional string stock_state       // in_stock / low / out
  11: optional string shop_name
  12: optional i32 weight_g
  13: optional i32 commission_rate_bp  // 下单时类目佣金费率（基点），订单行记录快照
  14: optional i64 shipping_template_id
}
// 结算批量取快照：下架、店铺冻结或不存在的规格不出现在 items 中。
struct GetSkusReq { 1: required list<i64> sku_ids }
struct SkuSnapshots { 1: required list<SkuSnapshot> items }
struct ListReviewsReq { 1: required i64 id; 2: optional string filter; 3: optional string cursor }
// 收藏、足迹列表批量取卡片：1–100 个商品；下架、在库或店铺冻结的商品也返回卡片（available=false），
// 价格取启用规格的最低价；不存在的编号不返回。
struct GetProductCardsReq { 1: required list<i64> spu_ids }
struct ProductCardState { 1: required ProductCard card; 2: required bool available }
struct ProductCardsResp { 1: required list<ProductCardState> items }
struct ListShopProductsReq { 1: required i64 shop_id; 2: optional i32 page; 3: optional i32 page_size; 4: optional string q; 5: optional string sort; 6: optional string cursor }
struct ProductListResp { 1: required list<ProductCard> items; 2: required i32 total; 3: optional string next_cursor; 4: optional bool has_more }

// ---------- 商家商品管理（docs/platform/05 §3）：所有请求带 shop_id，商品不属于该店一律 NOT_FOUND ----------

struct MerchantProductsReq {
  1: required i64 shop_id
  2: optional string status            // on_sale / in_warehouse / auditing / rejected / taken_down / draft
  3: optional string q                 // 标题包含、商品 ID 或 SKU 编码
  4: optional i32 page
  5: optional i32 page_size
}
struct MerchantProductRow {
  1: required i64 id
  2: required string title
  3: required string image
  4: required string category
  5: required i64 min_price_cents
  6: required i64 max_price_cents
  7: required i32 sales
  8: required string status
  9: optional string reject_reason
  10: required i64 updated_at_ms
  11: required list<i64> sku_ids       // 网关据此向 inventory 汇总可售数
  12: required bool pending_review     // 已审核商品（在售、在库、被下架）有待审核的修改
}
struct MerchantProductsResp {
  1: required list<MerchantProductRow> items
  2: required i32 total
  3: required map<string,i32> counts   // 各状态商品数
}

struct SkuInput {
  1: optional i64 id                   // 缺省为新规格
  2: required map<string,string> spec
  3: required i64 price_cents
  4: required i32 stock                // 只作初始库存冗余；可售数以 inventory 为准
  5: required string code
  6: optional i32 weight_g              // 留空保留原重量，新规格默认为未知
}
struct ProductInput {
  1: required string title
  2: required string brand
  3: required i64 category_id
  4: required string subtitle
  5: required string description
  6: required list<string> images
  7: required map<string,string> attributes
  8: required list<SpecDim> spec_dims
  9: required list<SkuInput> skus
  // 须属于本店且未删除：首次被引用时登记归属店铺，已退役（RetireShippingTemplate）的模板不能再引用，否则返回字段错误；
  // 模板本体在 merchant 库，首次登记的归属仍由网关先向 merchant 校验。
  10: required i64 shipping_template_id
}
// 已审核商品（在售、在库、被下架）修改标题、类目、图片、品牌、副标题、详情、属性、规格名称或取值后的待审版本（整体），
// 审核通过前线上保留原版本；价格、库存、编码、运费模板与删除规格立即生效。规格名称或取值待审时不能同时新增规格（skus.N.spec 字段错误）。
// 5–10 由 product 总是填写；迁移前生成的旧待审版本没有这些内容，返回线上值。
struct PendingRevision {
  1: required string title
  2: required i64 category_id
  3: required list<string> images
  4: required i64 submitted_at_ms
  5: optional string brand
  6: optional string subtitle
  7: optional string description
  8: optional map<string,string> attributes
  9: optional list<SpecDim> spec_dims
  10: optional map<i64,map<string,string>> sku_specs   // 规格 id → 待审取值；不在其中的规格保持原取值
}
struct ProductEdit {
  1: required i64 id
  2: required i64 shop_id
  3: required i64 version
  4: required ProductInput input       // skus 带 id；stock 为商品库内的冗余值
  5: required string status
  6: optional string reject_reason
  7: optional PendingRevision pending_review
}
struct ShopProductReq { 1: required i64 shop_id; 2: required i64 id }
// 保存草稿：id 缺省为新建；version 不一致返回 VERSION_MISMATCH（details.current_version）。
// 店铺冻结时保存、提交审核、改价与上架返回 SHOP_FROZEN（422），下架不受限。
struct SaveProductReq {
  1: required i64 shop_id
  2: optional i64 id
  3: required i64 version
  4: required ProductInput input
  5: required string actor             // 操作员姓名，写入价格变更日志
}
struct SubmitProductReq { 1: required i64 shop_id; 2: required i64 id; 3: required i64 version }

struct BatchItem { 1: required i64 id; 2: required bool ok; 3: optional string code; 4: optional string message }
struct BatchResults { 1: required list<BatchItem> results }
// 批量上下架（≤ 200）：上架要求审核通过（in_warehouse）且 in_stock_spu_ids 包含该商品（网关从 inventory 汇总）。
struct BatchShelveReq {
  1: required i64 shop_id
  2: required list<i64> spu_ids
  3: required bool on_sale
  4: required list<i64> in_stock_spu_ids
}
struct PriceItem { 1: required i64 sku_id; 2: required i64 price_cents }
// 批量改价（≤ 500）：逐条结果；价格变化写变更日志并发布 product.price_changed。
struct BatchPriceReq {
  1: required i64 shop_id
  2: required list<PriceItem> items
  3: required string actor
}

// 店铺内规格：按 spu_ids、sku_ids（含已删除规格）或 q（标题包含/编码相等）筛选，三者取其一；只返回属于该店的规格。
struct MerchantSkusReq {
  1: required i64 shop_id
  2: optional list<i64> spu_ids
  3: optional list<i64> sku_ids
  4: optional string q
}
struct MerchantSku {
  1: required i64 sku_id
  2: required i64 spu_id
  3: required string title
  4: required string image
  5: required string spec_label
  6: required i64 price_cents
  7: required string code
  8: required string status            // 所属商品状态
  9: optional i64 version              // 商品版本，供助手库存预览复核
}
struct MerchantSkusResp { 1: required list<MerchantSku> items }

struct TemplateUsageReq { 1: required i64 shop_id; 2: required list<i64> template_ids }
// 删除运费模板前退役：仍有商品引用时返回 409 TEMPLATE_IN_USE（details.used_by），他店模板返回 NOT_FOUND，已退役时幂等成功。
struct TemplateReq { 1: required i64 shop_id; 2: required i64 id }
struct TemplateUsageResp { 1: required map<i64,i32> used_by }

// ---------- 运营审核（docs/platform/06 A-PROD-02/04） ----------

// 平台查询，shop_id 缺省为全部店铺。audit_kind 缺省时查询普通商品；
// 审核队列传 all / new / revision，返回待审内容。普通商品列表返回当前商品内容。
struct OpsProductsReq {
  1: required i32 page
  2: required i32 page_size
  3: optional i64 shop_id
  4: optional string status
  5: optional string q
  6: optional string audit_kind
}
struct OpsProductRow {
  1: required i64 id
  2: required i64 shop_id
  3: required string shop_name
  4: required string title
  5: required string brand
  6: required string image
  7: required string category
  8: required string status
  9: required i32 sales
  10: required i64 updated_at_ms
  11: required bool pending_review
  12: optional i64 min_price_cents
  13: optional i64 max_price_cents
  14: optional string reject_reason
  15: optional string audit_kind       // new / revision，仅队列返回
}
struct OpsProductsResp {
  1: required list<OpsProductRow> items
  2: required i64 total
}

struct AuditProductsReq {
  1: required list<i64> spu_ids        // 1–50
  2: required bool approve
  3: optional string reason            // 驳回必填
  // spu_id → 审核员看到的待审版本提交时间（PendingRevision.submitted_at_ms，毫秒）。
  // 修改稿必须带上且与当前一致，否则该条返回 REVISION_CHANGED；兼容只带提交时间的既有修改稿客户端。
  // 待审规格与商品现有规格冲突（不符合待审规格维度或组合重复）时该条返回 SPEC_CONFLICT，什么都不改，应驳回让商家修改。
  4: optional map<i64,i64> revision_submitted_at_ms
  // spu_id → 审核员看到的 ProductEdit.version。新商品（含驳回重提）必须提供，否则该条返回 VERSION_MISMATCH。
  // 修改稿同时提供时，两种凭据都要匹配。
  5: optional map<i64,i64> versions
}
struct TakedownReq { 1: required i64 spu_id; 2: required string reason }
struct ProductStatus { 1: required i64 spu_id; 2: required string status }

service ProductService {
  Empty RecordProductVisit(1: shopstats.Visit req)
  SkuSnapshot GetSku(1: GetReq req)
  SkuSnapshots GetSkus(1: GetSkusReq req)
  CategoriesResp GetCategories(1: Empty req)
  SearchResp Search(1: SearchReq req)
  ProductDetail GetProduct(1: GetReq req)
  ListReviewsResp ListReviews(1: ListReviewsReq req)
  CompareResp CompareProducts(1: CompareReq req)
  Shop GetShop(1: GetReq req)
  ProductListResp ListShopProducts(1: ListShopProductsReq req)
  ProductCardsResp GetProductCards(1: GetProductCardsReq req)
  ReviewSubmission SubmitReview(1: ReviewSubmissionReq req)
  ReviewSubmissionState GetReviewSubmissionState(1: ReviewSubmissionRef req)
}

// 商家商品管理与运营审核：与 ProductService 同进程注册的第二个服务，调用方经 TTHeader 携带服务名路由。
// 独立成服务，买家侧调用方（含其测试替身）不受新增方法影响。
service ProductManageService {
  shopstats.Traffic GetShopTraffic(1: shopstats.Window req)
  MerchantProductsResp ListMerchantProducts(1: MerchantProductsReq req)
  ProductEdit GetProductEdit(1: ShopProductReq req)
  ProductEdit SaveProduct(1: SaveProductReq req)
  ProductEdit SubmitProduct(1: SubmitProductReq req)
  BatchResults BatchShelve(1: BatchShelveReq req)
  BatchResults BatchPrice(1: BatchPriceReq req)
  FlashCandidatePage ListFlashCandidates(1: FlashCandidateQuery req)
  MerchantSkusResp ListMerchantSkus(1: MerchantSkusReq req)
  TemplateUsageResp CountTemplateUsage(1: TemplateUsageReq req)
  Empty RetireShippingTemplate(1: TemplateReq req)
  BatchResults AuditProducts(1: AuditProductsReq req)
  ProductStatus TakedownProduct(1: TakedownReq req)
  ProductStatus RestoreProduct(1: TakedownReq req)
  OpsProductsResp ListOpsProducts(1: OpsProductsReq req)
  ProductEdit GetOpsAuditProduct(1: GetReq req)
  ShopReviews ListShopReviews(1: ShopReviewsReq req)
  ShopReview WriteShopReview(1: ShopReviewWrite req)
  PendingReviewAppeals ListPendingReviewAppeals(1: PendingReviewsReq req)
  ReviewSubmission DecideReviewAppeal(1: ReviewDecisionReq req)
  PendingReviews ListPendingReviews(1: PendingReviewsReq req)
  ReviewSubmission DecideReview(1: ReviewDecisionReq req)
  AgentPricePreview PreviewAgentPrice(1: PreviewAgentPriceReq req)
  AgentPriceReceipt ExecuteAgentPrice(1: AgentPriceReq req)
  AgentPriceReceipt GetAgentPriceReceipt(1: AgentPriceRef req)
  inventory.AgentStockReceipt ExecuteAgentStockFenced(1: AgentStockFenceReq req)
}
struct Empty {}

struct ReviewSubmissionReq {
  1: required i64 buyer_id
  2: required i64 order_item_id
  3: required i32 rating
  4: required string content
  5: required bool anonymous
  6: required string idempotency_key
}
struct ReviewSubmission { 1: required i64 id; 2: required string status }
struct ReviewSubmissionRef { 1: required i64 buyer_id; 2: required i64 order_item_id }
struct ReviewSubmissionState { 1: required bool submitted }
struct PendingReviewsReq { 1: required i32 limit; 2: optional i64 after_id }
struct PendingReview {
  1: required i64 id
  2: required i64 spu_id
  3: required i32 rating
  4: required string content
  5: required i64 created_at_ms
}
struct PendingReviews { 1: required list<PendingReview> items; 2: optional i64 next_id }
struct ReviewDecisionReq {
  1: required i64 id
  2: required i64 reviewer_id
  3: required string request_id
  4: required string decision
  5: required string reason
}


// 搜索索引的公开目录投影，按 ID 游标导出当前可见商品。
struct SearchDocument {
  1: required i64 id
  2: required string title
  3: required string brand
  4: required string subtitle
  5: required i64 category_id
  6: required string category_name
  7: required string category_path
  8: required string kind
  9: required i64 price_cents
  10: required double rating
  11: required i32 sales
  12: required bool in_stock
  13: required i64 created_at_ms
  14: required list<Attr> attributes
}
struct SearchDocumentsReq { 1: required i64 after_id }
struct SearchDocuments { 1: required list<SearchDocument> items }

// 每页以一致性快照读取变化编号及当前公开投影；缺失的 document 表示删除。
struct SearchChange { 1: required i64 spu_id; 2: optional SearchDocument document }
// floor_seq 及其之前的日志已回收，epoch 在目录恢复或重置时更新。
struct SearchWatermark { 1: required i64 seq; 2: required string epoch; 3: required i64 floor_seq }
struct SearchChangesReq { 1: required i64 after_seq; 2: required i64 through_seq; 3: optional string epoch }
// 游标超出可用范围时返回当前水位和空页，调用方须重建。
struct SearchChanges { 1: required i64 next_seq; 2: required list<SearchChange> items; 3: required SearchWatermark watermark }

service ProductIndexService {
  SearchDocuments ListSearchDocuments(1: SearchDocumentsReq req)
  SearchWatermark GetSearchWatermark(1: Empty req)
  SearchChanges ListSearchChanges(1: SearchChangesReq req)
}

struct AgentPriceRef { 1: required i64 shop_id; 2: required i64 staff_id; 3: required i64 proposal_id }
struct PreviewAgentPriceReq { 1: required i64 shop_id; 2: required list<PriceItem> items }
struct AgentPriceLine {
  1: required i64 sku_id
  2: required i64 spu_id
  3: required i64 version
  4: required i64 before_cents
  5: required i64 price_cents
  6: required string title
  7: required string spec_label
}
struct AgentPricePreview { 1: required list<AgentPriceLine> lines }
struct AgentPriceReq { 1: required AgentPriceRef ref; 2: required string fingerprint; 3: required list<AgentPriceLine> lines }
// 商品事实与库存调整同一个确认请求；商品服务持有规格事实锁直到库存域返回回执。
struct AgentStockCatalogFact {
  1: required i64 sku_id
  2: required i64 spu_id
  3: required i64 version
  4: required string title
  5: required string spec_label
  6: required string status
}
struct AgentStockFenceReq {
  1: required inventory.AgentStockReq adjustment
  2: required list<AgentStockCatalogFact> facts
}
struct AgentPriceReceipt { 1: required string status; 2: required string fingerprint }

struct ShopReviewsReq {
  1: required i64 shop_id; 2: required i32 offset; 3: required i32 limit
  4: required string rating; 5: optional bool replied
}
struct ShopReview {
  1: required i64 id; 2: required string product_title; 3: required string image
  4: required string spec; 5: required string author; 6: required i32 rating
  7: required string content; 8: required i64 created_at_ms
  9: optional string reply; 10: optional string appeal_status
}
struct ReviewCounts {
  1: required i64 all; 2: required i64 good; 3: required i64 neutral
  4: required i64 bad; 5: required i64 unreplied
}
struct ShopReviews { 1: required list<ShopReview> items; 2: required i64 total; 3: required ReviewCounts counts }
struct ShopReviewWrite {
  1: required i64 shop_id; 2: required i64 id; 3: required string action
  4: required string text; 5: required string request_id
}
struct PendingReviewAppeal { 1: required i64 id; 2: required string reason; 3: required string content; 4: required i32 rating; 5: required i64 shop_id }
struct PendingReviewAppeals { 1: required list<PendingReviewAppeal> items; 2: optional i64 next_id }

struct FlashCandidateQuery { 1: required i64 shop_id; 2: required string q; 3: required i32 offset; 4: required i32 limit }
struct FlashCandidatePage { 1: required list<MerchantSku> items; 2: required i64 total }
