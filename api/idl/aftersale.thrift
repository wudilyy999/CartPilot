// aftersale 服务：售后单状态机与退款 Saga（docs/platform/04 §10、05 §6、08 §5、09 §10）。ID i64，金额分，时间 UTC 毫秒。
// 买家与商家的操作都带主体：buyer_id / shop_id 与售后单不符一律返回 NOT_FOUND，不能只凭单号操作。
include "shopstats.thrift"
namespace java dev.cartpilot.contract.aftersale

// 申请时的订单行快照：售后列表与详情据此展示，不随订单删除而丢失。
struct LineSnapshot {
  1: required i64 sku_id
  2: required i64 spu_id
  3: required string title
  4: required string image
  5: required string spec_label
  6: required i64 price_cents
  7: required i32 quantity
  8: required i64 pay_cents
}
struct CreateReq {
  1: required string order_no
  2: required i64 order_item_id
  3: required i64 buyer_id
  4: required i64 shop_id
  5: required string type           // refund_only / return_refund
  6: required string reason
  7: required i32 quantity
  8: required i64 amount_cents
  9: required string trade_no       // 退款时据此定位支付单
  10: required i64 max_amount_cents // 网关资格校验得出的可退上限（订单行实付 − 已退）
  11: optional string description
  12: required LineSnapshot line
  13: required string shop_name
  14: optional i64 apply_deadline_at_ms // 网关按已核对订单计算的申请截止时间，创建时必传
}
struct AftersaleLog {
  1: required string from_status
  2: required string to_status
  3: required string actor          // buyer / merchant / platform / system
  4: required string action         // 动作名，如“商家同意退货”
  5: required string note           // 原因、地址、运单号等补充内容，可为空
  6: required i64 at_ms
}
struct Aftersale {
  1: required string as_no
  2: required string order_no
  3: required i64 order_item_id
  4: required i64 buyer_id
  5: required i64 shop_id
  6: required string type
  7: required string status         // requested/approved/returning/returned/refunding/refunded/rejected/escalated/ruled/closed/cancelled
  8: required string reason
  9: required i32 quantity
  10: required i64 amount_cents
  11: required i64 deadline_at_ms   // 当前环节的处理截止时间，退货待签收为 0
  12: required string trade_no
  13: required string description
  14: required i64 created_at_ms
  15: optional string return_address    // 商家同意退货时的地址快照
  16: optional string return_carrier
  17: optional string return_waybill_no
  18: required list<AftersaleLog> logs   // 协商记录，按时间正序；列表与最近售后查询不含
  19: required LineSnapshot line
  20: required string shop_name
  21: optional i32 received_quantity // LatestByItems 返回本订单行累计已验收件数
  22: optional i64 shipping_refund_cents // 含在 amount_cents 内，单列以便核对商品退款
}
struct BuyerReq { 1: required string as_no; 2: required i64 buyer_id; 3: optional string note }
struct ReturnShipmentReq {
  1: required string as_no
  2: required i64 buyer_id
  3: required string carrier
  4: required string waybill_no
}
struct ShopReq {
  1: required string as_no
  2: required i64 shop_id
  3: optional string reason
  4: optional string return_address  // 同意退货退款时必填，落库为快照
  5: optional bool restock // 确认退货时默认入库，可显式选择不回补可售
}
// 模拟承运商签收回执，签名绑定售后单、承运商、运单及两个时间。
struct ReturnDeliveryReq {
  1: required string as_no
  2: required string carrier
  3: required string waybill_no
  4: required i64 delivered_at_ms
  5: required i64 timestamp_ms
  6: required string signature
}
struct SystemReq { 1: required string as_no; 2: optional string reason }
struct ListByBuyerReq {
  1: required i64 buyer_id
  2: required string status         // all / active / finished
  3: optional string cursor
}
struct BuyerPage { 1: required list<Aftersale> items; 2: required bool has_more; 3: optional string next_cursor }
struct ListByShopReq {
  1: required i64 shop_id
  2: required list<string> statuses // 空表示全部
  3: required i32 page              // 从 1 开始
  4: required i32 page_size
  5: optional i64 deadline_before_ms
}
struct ShopPage {
  1: required list<Aftersale> items
  2: required i64 total
  3: required map<string, i64> counts  // 本店各状态的售后单数
}
struct LatestByItemsReq { 1: required i64 buyer_id; 2: required list<i64> order_item_ids }
struct AftersaleList { 1: required list<Aftersale> items }
struct Empty { }

struct RulingReq {
  1: required string as_no
  2: required string decision
  3: required i64 amount_cents
  4: required string reason
  5: required string operation_id
}
struct ArbitrationReq { 1: required string status; 2: required i32 page; 3: required i32 page_size }
struct ArbitrationRow {
  1: required Aftersale application
  2: required i64 escalated_at_ms
  3: required string merchant_claim
  4: optional string ruling
  5: optional i64 requested_cents
  6: optional i64 ruled_cents
  7: optional string ruling_reason
  8: optional string operation_id
  9: optional string escalation_reason
}
struct ArbitrationPage { 1: required list<ArbitrationRow> items; 2: required i64 total }

// 助手申请回执与售后单同事务；application 缺省表示网关事实已经变化。
struct AgentApplyRef { 1: required i64 buyer_id; 2: required i64 proposal_id }
struct AgentApplyReq {
  1: required AgentApplyRef ref
  2: required string fingerprint
  3: optional CreateReq application
  4: required i64 expected_refunded_cents
  5: required string expected_latest_no
  6: optional string expected_order_status
  7: optional string terminal_status // application 缺省时为 stale 或 failed
}
struct AgentApplyReceipt {
  1: required string status
  2: optional string as_no
  3: optional string fingerprint
}

service AftersaleService {
  Empty RecordReturnDelivery(1: ReturnDeliveryReq req)
  shopstats.RefundDays GetShopRefundDays(1: shopstats.Window req)
  AgentApplyReceipt ApplyFromAgent(1: AgentApplyReq req)
  AgentApplyReceipt GetAgentApplyReceipt(1: AgentApplyRef req)
  Aftersale Create(1: CreateReq req)
  Aftersale GetForBuyer(1: BuyerReq req)
  Aftersale GetForShop(1: ShopReq req)
  BuyerPage ListByBuyer(1: ListByBuyerReq req)        // 按申请时间倒序，游标分页，每页 10 条
  ShopPage ListByShop(1: ListByShopReq req)           // 进行中的按处理截止时间升序在前，其余按申请时间倒序
  AftersaleList LatestByItems(1: LatestByItemsReq req) // 每个订单行最近一张售后单（本人）
  Aftersale Approve(1: ShopReq req)        // 仅退款：同意即退款；退货退款：记录退货地址，等待买家寄回
  Aftersale Reject(1: ShopReq req)         // 必填理由；买家可申请平台介入
  Aftersale ConfirmReturn(1: ShopReq req)  // 确认收到退货 → 退款
  Aftersale SubmitReturn(1: ReturnShipmentReq req)  // 买家填写退货运单 → returned
  Aftersale Cancel(1: BuyerReq req)        // 退款开始前撤销
  Aftersale Escalate(1: BuyerReq req)      // 商家拒绝后申请平台介入
  Aftersale Close(1: SystemReq req)        // 平台关闭
  ArbitrationPage ListArbitrations(1: ArbitrationReq req)
  Aftersale Rule(1: RulingReq req)
  Empty ResumeRefund(1: SystemReq req)     // 重放未完成的退款 Saga
}
