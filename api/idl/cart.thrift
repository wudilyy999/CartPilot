// cart 服务：购物车行、勾选与角标（docs/platform/04 §5、09 §6）。ID i64，金额分。
namespace java dev.cartpilot.contract.cart

struct CartItemInput {
  1: required i64 sku_id
  2: required i32 quantity
  3: required i64 spu_id
  4: required i64 shop_id
  5: required string title
  6: required string image
  7: required i64 price_cents
  8: required i32 purchase_limit      // 该 SKU 权威限购（由网关取 product 可售量）
}
struct AddReq { 1: required i64 user_id; 2: required CartItemInput item }
struct AddResp {
  1: required i32 quantity        // 该 SKU 加购后的最终数量
  2: required i32 count           // 有效行数量合计，与 Count 口径一致
  3: required bool capped         // 超出限购被截断到上限
}
struct ValidityReq { 1: required i64 user_id; 2: required list<i64> sku_ids; 3: required bool valid }
struct SetQtyReq { 1: required i64 user_id; 2: required i64 sku_id; 3: required i32 quantity }
struct ChangeSkuReq {
  1: required i64 user_id
  2: required i64 from_sku_id
  3: required CartItemInput item      // 新规格的权威快照；quantity 为换规格后期望数量
}
struct ChangeSkuResp { 1: required i32 quantity; 2: required bool merged }
struct RemoveReq { 1: required i64 user_id; 2: required list<i64> sku_ids }
struct SelectReq {
  1: required i64 user_id
  2: optional list<i64> sku_ids    // 指定行；与 shop_id 二选一，都不传表示全部
  3: required bool selected
  4: optional i64 shop_id          // 店铺全选
}
struct ByUserReq { 1: required i64 user_id }
struct Empty { }

struct CartLine {
  1: required i64 sku_id
  2: required i64 spu_id
  3: required i64 shop_id
  4: required string title
  5: required string image
  6: required i64 price_cents       // 当前价（由查询侧聚合，落库价为 price_at_add）
  7: required i64 price_at_add_cents
  8: required i32 quantity
  9: required bool selected
  10: required bool valid           // 上架且未失效
}
struct CartResp { 1: required list<CartLine> items; 2: required i32 count }
struct CountResp { 1: required i32 count }

// 旧版助手整行移除。每行字段来自同一次 CartService 快照。
struct AgentRemoveLine {
  1: required i64 sku_id
  2: required string title
  3: required i32 quantity
  4: required bool selected
  5: required bool valid
  6: required i64 price_at_add_cents
  7: required string added_at
}
struct AgentRemoveRef { 1: required i64 user_id; 2: required i64 proposal_id }
struct AgentRemoveReq { 1: required AgentRemoveRef ref; 2: required string fingerprint; 3: required list<AgentRemoveLine> lines }
struct AgentRemoveSnapshot { 1: required list<AgentRemoveLine> lines }
struct AgentRemoveReceipt {
  1: required string status
  2: optional string mode
  3: optional string fingerprint
}

// 确认的原始限购、可售库存和规格文本，用于持锁后的最后一次复核。
struct AgentCartProductFacts {
  1: required i32 purchase_limit
  2: required i32 available
  3: required string spec_label
}

// 新模式使用同一提案回执表。before 缺省表示预览时该 SKU 不存在；item.quantity 为确认的最终数量。
struct AgentCartChange {
  1: required i64 sku_id
  2: required string action
  3: optional AgentRemoveLine before
  4: optional CartItemInput item
  5: optional AgentCartProductFacts product_facts // add/set 必须传入原预览事实
}
struct AgentCartWriteReq {
  1: required AgentRemoveRef ref
  2: required string fingerprint
  3: required list<AgentCartChange> changes
  4: optional string precondition_status // 权威商品/库存复核失败时持久化 stale 或 failed
}

service CartService {
  AddResp Add(1: AddReq req)
  Empty SetQuantity(1: SetQtyReq req)
  ChangeSkuResp ChangeSku(1: ChangeSkuReq req)
  Empty Remove(1: RemoveReq req)
  Empty Select(1: SelectReq req)
  Empty SetValidity(1: ValidityReq req)
  Empty ClearInvalid(1: ByUserReq req)
  CartResp GetCart(1: ByUserReq req)
  CountResp Count(1: ByUserReq req)
  AgentRemoveSnapshot PreviewAgentRemove(1: RemoveReq req)
  AgentRemoveReceipt ExecuteAgentRemove(1: AgentRemoveReq req)
  AgentRemoveReceipt GetAgentRemoveReceipt(1: AgentRemoveRef req)
  AgentRemoveSnapshot PreviewAgentCartWrite(1: ByUserReq req)
  AgentRemoveReceipt ExecuteAgentCartWrite(1: AgentCartWriteReq req)
}
