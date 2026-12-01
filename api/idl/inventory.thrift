// inventory 服务：库存预占/确认/释放（docs/platform/08 §2.3）。时间为 UTC 毫秒，ID 为 i64。
namespace java dev.cartpilot.contract.inventory

// act_sku_id 非 0 表示秒杀单：从该活动的秒杀库存池预占（数据库闸门 reserved + sold <= total），不动普通可售。
struct ReserveItem { 1: required i64 sku_id; 2: required i32 quantity; 3: optional i64 act_sku_id }
struct ReserveReq {
  1: required string trade_no
  2: required list<ReserveItem> items
  3: required i64 expires_at_ms
}
struct ReserveResult { 1: required bool ok; 2: optional string reason; 3: optional list<i64> insufficient_sku_ids }
struct ChangeResult { 1: required bool ok }

struct StockView { 1: required i64 sku_id; 2: required i32 available; 3: required string stock_state }
struct GetStockResp { 1: required list<StockView> items }

struct SubscribeReq { 1: required i64 user_id; 2: required i64 sku_id }
struct Empty {}

service InventoryService {
  ReserveResult Reserve(1: ReserveReq req)
  ChangeResult Confirm(1: ReserveReq req)
  ChangeResult Release(1: ReserveReq req)
  GetStockResp GetStock(1: ListSkusReq req)
  Empty SubscribeRestock(1: SubscribeReq req)
  Empty UnsubscribeRestock(1: SubscribeReq req)
  ListRestockResp ListRestock(1: ListRestockReq req)
  Empty AllocateFlash(1: FlashAllocateReq req)
  FlashCloseResp CloseFlash(1: FlashCloseReq req)
  // 商家库存（docs/platform/05 M-INV-01..04）：一律按 shop_id 归属，他店或已删除的规格返回 NOT_FOUND。
  ShopStockResp ListShopStock(1: ShopStockReq req)
  AdjustStockResp AdjustStock(1: AdjustStockReq req)
  LedgerResp ListLedger(1: LedgerReq req)
  ShopStockRow SetAlertThreshold(1: AlertThresholdReq req)
  Empty SyncSkus(1: SyncSkusReq req)
  ShopStockInsightResp ListShopStockInsights(1: ShopStockInsightReq req)
  AgentStockPreview PreviewAgentStock(1: PreviewAgentStockReq req)
  AgentStockReceipt ExecuteAgentStock(1: AgentStockReq req)
  AgentStockReceipt GetAgentStockReceipt(1: AgentStockRef req)
}
struct ListSkusReq { 1: required list<i64> sku_ids }
// 到货提醒查询：返回该用户在这些 SKU 中已订阅的那些（商品详情展示“已订阅”）。
struct ListRestockReq { 1: required i64 user_id; 2: required list<i64> sku_ids }
struct ListRestockResp { 1: required list<i64> sku_ids }
// 秒杀库存池（docs/platform/08 §4.5）：报名通过前从普通可售划拨 total 件，按活动编号幂等；
// 活动结束且没有未决秒杀预占时归还未售出的部分，返回已售与归还数，重复调用返回同一结果。
struct FlashAllocateReq { 1: required i64 act_sku_id; 2: required i64 sku_id; 3: required i64 shop_id; 4: required i32 total }
struct FlashCloseReq { 1: required i64 act_sku_id }
struct FlashCloseResp { 1: required i32 sold; 2: required i32 returned }

// ---------- 商家库存 ----------
// sku_ids 给定时只查这些（网关按关键词先向 product 取本店规格，或为商品列表汇总可售数），最多 500 个。
// low_only 只返回可售 <= 预警阈值的；low_count 是全店（不含已删除规格）处于预警的规格数。
struct ShopStockReq {
  1: required i64 shop_id
  2: optional list<i64> sku_ids
  3: required bool low_only
  4: required i32 page
  5: required i32 page_size              // 1–500
}
struct ShopStockRow {
  1: required i64 sku_id
  2: required i32 available
  3: required i32 reserved
  4: required i32 sold
  5: required i32 alert_threshold
}
struct ShopStockResp { 1: required list<ShopStockRow> items; 2: required i32 total; 3: required i32 low_count }

// 按店铺和 SKU ID 升序查询未退役库存。分页复用 as_of_ms；销量为 [as_of_ms - 30 天, as_of_ms) 的普通订单库存确认件数。
struct ShopStockInsightReq {
  1: required i64 shop_id
  2: required i64 as_of_ms
  3: required i64 after_sku_id          // 首次为 0
  4: required i32 limit                // 1–500
}
struct ShopStockInsightRow {
  1: required i64 sku_id
  2: required i32 available
  3: required i32 alert_threshold
  4: required i64 confirmed_units
}
struct ShopStockInsightResp { 1: required list<ShopStockInsightRow> items; 2: required bool has_more }
// 手工调整可售：条件更新 available + delta >= 0，流水 (adjust, biz_no, sku_id) 唯一；同一业务号重复调用返回首次流水，duplicate=true。
struct AdjustStockReq {
  1: required i64 shop_id
  2: required i64 sku_id
  3: required i32 delta                  // ±1–999999
  4: required string reason              // 1–100 字
  5: required string biz_no              // 网关幂等键；商品编辑带出的调整为 "edit:" + 幂等键
  6: required string operator            // 员工姓名
}
struct AdjustStockResp { 1: required i64 ledger_id; 2: required ShopStockRow row; 3: required bool duplicate }
// 流水按 id 倒序；cursor 为上一页最后一条的 id。
struct LedgerReq { 1: required i64 shop_id; 2: required i64 sku_id; 3: optional i64 cursor; 4: required i32 limit }
// biz_type：reserve / release / confirm / adjust / flash_allocate / flash_return。
struct LedgerEntry {
  1: required i64 id
  2: required i64 created_at_ms
  3: required string biz_type
  4: required string biz_no
  5: required i32 delta_available
  6: required i32 delta_reserved
  7: required string operator
  8: required string reason
}
struct LedgerResp { 1: required list<LedgerEntry> items; 2: required bool has_more }
struct AlertThresholdReq { 1: required i64 shop_id; 2: required i64 sku_id; 3: required i32 threshold }
// 商品保存后同步规格：新规格按初始可售建库存行（已有的不变），商品库删除的规格标记为已删除。
struct StockInit { 1: required i64 sku_id; 2: required i32 available }
struct SyncSkusReq { 1: required i64 shop_id; 2: required list<StockInit> items; 3: required list<i64> retired_sku_ids }

// 商家助手确认后调整可售库存；执行时复核全部库存事实。
struct AgentStockItem {1: required i64 sku_id; 2: required i32 delta}
struct AgentStockRef {1: required i64 shop_id; 2: required i64 staff_id; 3: required i64 proposal_id}
struct PreviewAgentStockReq {1: required i64 shop_id; 2: required list<AgentStockItem> items}
struct AgentStockLine {1: required i64 sku_id; 2: required i64 version; 3: required i32 available; 4: required i32 reserved; 5: required i32 sold; 6: required i32 delta}
struct AgentStockPreview {1: required list<AgentStockLine> lines}
struct AgentStockReq {1: required AgentStockRef ref; 2: required string fingerprint; 3: required list<AgentStockLine> lines; 4: optional string precondition_status; 5: optional i64 lease_until_ms}
struct AgentStockReceipt {1: required string status; 2: required string fingerprint}
