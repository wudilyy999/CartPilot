// order 服务：交易单、店铺单、下单与状态迁移（docs/platform/04 §6-8、08 §2.4-2.6）。ID i64，金额分，时间 UTC 毫秒。
include "shopstats.thrift"
namespace java dev.cartpilot.contract.order

struct CreateTradeReq {
  1: required i64 buyer_id
  2: required string idempotency_key
  3: required list<ShopInput> shops
  4: optional string source                // cart / buy_now / flash / agent_proposal
  5: optional binary receiver              // 已加密的收货地址快照
  6: optional i64 platform_coupon_template_id  // 给了模板必须同时给 platform_coupon_id
  7: optional string checkout_session_id   // 来自结算会话时填写，(buyer_id, checkout_session_id) 唯一，同一会话只能成单一次
  8: optional i64 platform_coupon_id       // 试算选中的平台券 user_coupon id，锁券时锁定这一张
}
struct ShopInput {
  1: required i64 shop_id
  2: required list<ItemInput> items
  3: required i64 shipping_cents
  4: optional string remark
  5: optional string shop_name
  6: optional i64 coupon_template_id       // 店铺券模板，下单时按 trade_no 锁定 coupon_id 那一张（必填配对）
  7: optional i64 coupon_id                // 试算选中的店铺券 user_coupon id
  8: optional list<i64> coupon_product_ids // 试算时店铺券的适用 SPU
}
struct ItemInput {
  1: required i64 sku_id
  2: required i64 spu_id
  3: required string title
  4: required string spec
  5: required string image
  6: required i64 price_cents
  7: required i32 quantity
  8: optional i64 shop_discount_cents      // 店铺券分摊到本行
  9: optional i64 platform_discount_cents  // 平台券分摊到本行（平台补贴）
  10: optional i32 commission_rate_bp     // 下单时类目佣金费率快照
}
struct TradeOrder {
  1: required string order_no
  2: required i64 shop_id
  3: required string shop_name
  4: required i64 pay_cents
}
struct CreatedTrade {
  1: required string trade_no
  2: required list<string> order_nos
  3: required i64 pay_cents
  4: required i64 pay_deadline_ms
  5: optional list<TradeOrder> orders
}
struct TradeResult {
  1: required bool created
  2: optional CreatedTrade trade
}

struct ByRequestReq { 1: required i64 buyer_id; 2: required string idempotency_key }
struct OrderRef { 1: required string order_no; 2: required i64 buyer_id }
struct EmptyResult { 1: required bool ok }
struct TradeRefReq { 1: required string trade_no }

// 结算会话（docs/platform/04 B-CHK-01..04）：会话存 Redis 15 分钟，version 为内容指纹。
struct CheckoutItem { 1: required i64 sku_id; 2: required i32 quantity }
struct CreateCheckoutReq {
  1: required i64 buyer_id
  2: required string source                // cart / buy_now
  3: required list<CheckoutItem> items
  4: optional i64 address_id               // 缺省用默认地址
}
struct UpdateCheckoutReq {
  1: required i64 buyer_id
  2: required string session_id
  3: required string version
  4: optional i64 address_id
  5: optional map<i64, i64> shop_coupons   // 店铺 → 券；0 表示不用券
  6: optional i64 platform_coupon_id       // 0 表示不用券
  7: optional map<i64, string> remarks
  8: optional list<CheckoutItem> items     // 只改已有商品的数量
}
struct CheckoutRef { 1: required i64 buyer_id; 2: required string session_id }
// 价格试算（docs/platform/04 B-MKT-05）：与结算同一套定价（商品快照、限购、自动最优券、运费），不落库、不占券。
struct QuotePriceReq { 1: required i64 buyer_id; 2: required list<CheckoutItem> items }
struct CheckoutCoupon {
  1: required i64 id
  2: required string title
  3: required i64 discount_cents
  4: required bool applicable
  5: optional string reason
}
struct CheckoutLine {
  1: required i64 sku_id
  2: required i64 spu_id
  3: required string title
  4: required string image
  5: required string spec_label
  6: required i64 price_cents
  7: required i32 quantity
  8: required i64 discount_cents
}
struct CheckoutShop {
  1: required i64 shop_id
  2: required string shop_name
  3: required list<CheckoutLine> lines
  4: required i64 shipping_cents
  5: required list<CheckoutCoupon> coupons
  6: optional i64 selected_coupon_id
  7: required i64 subtotal_cents
  8: required i64 platform_share_cents
  9: optional string remark
}
struct PriceBreakdown {
  1: required i64 items_cents
  2: required i64 shop_discount_cents
  3: required i64 platform_discount_cents
  4: required i64 shipping_cents
  5: required i64 payable_cents
}
struct CheckoutAddress {
  1: required i64 id
  2: required string receiver
  3: required string phone_masked
  4: required string region
  5: required string detail
  6: required bool is_default
}
struct CheckoutView {
  1: required string id
  2: required string version
  3: required i64 expires_at_ms
  4: optional CheckoutAddress address
  5: required list<CheckoutShop> shops
  6: required list<CheckoutCoupon> platform_coupons
  7: optional i64 selected_platform_coupon_id
  8: required PriceBreakdown price
  9: required list<string> warnings
  10: required string source
}
struct PlaceOrderReq {
  1: required i64 buyer_id
  2: required string idempotency_key
  3: required string session_id
  4: required string version
}

// 买家订单查询（docs/platform/04 §8 B-ORD-01..07）。
struct ListOrdersReq {
  1: required i64 buyer_id
  2: optional string status               // pending_payment / paid / shipped / completed / closed；缺省全部
  3: optional string cursor
  4: required i32 limit
}
struct OrderLine {
  1: required i64 id
  2: required i64 sku_id
  3: required i64 spu_id
  4: required string title
  5: required string image
  6: required string spec_label
  7: required i64 price_cents
  8: required i32 quantity
  9: required i64 pay_cents
  10: required i64 refunded_cents
  11: required bool reviewed
}
struct OrderSummary {
  1: required string order_no
  2: required string trade_no
  3: required i64 shop_id
  4: required string shop_name
  5: required string status
  6: required string aftersale_status
  7: required list<OrderLine> lines
  8: required i64 pay_cents
  9: required i64 created_at_ms
  10: optional i64 pay_deadline_ms
  11: optional i64 completed_at_ms
}
struct OrderEntry {
  1: required string key                  // 合并的待付款交易用 trade_no，其他用 order_no
  2: required string trade_no
  3: required bool merged
  4: required i64 pay_cents
  5: optional i64 pay_deadline_ms
  6: required list<OrderSummary> orders
}
struct ListOrdersResp {
  1: required list<OrderEntry> items
  2: required bool has_more
  3: optional string next_cursor
}
struct OrderTimeline { 1: required string status; 2: required i64 at_ms }
struct OrderDiscount { 1: required string kind; 2: required i64 amount_cents }
struct OrderDetail {
  1: required OrderSummary summary
  2: required CheckoutAddress address     // 手机号脱敏
  3: required PriceBreakdown price
  4: required list<OrderDiscount> discounts
  5: optional string remark
  6: optional i64 paid_at_ms
  7: optional i64 shipped_at_ms
  8: optional i64 auto_confirm_at_ms
  9: optional i64 closed_at_ms
  10: optional string close_reason
  11: required list<OrderTimeline> timeline
  12: required i64 trade_pay_cents
  13: required i32 trade_order_count
}
struct GetTradeReq { 1: required i64 buyer_id; 2: required string trade_no }
struct TradeView {
  1: required string trade_no
  2: required string status
  3: required i64 pay_cents
  4: required i64 pay_deadline_ms
  5: required list<TradeOrder> orders
}
// 秒杀预约结局（08 §4.4）：营销按预约号核实排队过久的预约。status 为 created（带 trade_no）、failed（带 reason）
// 或 unknown（订单服务没有处理过该预约，例如 reserved 消息重试耗尽进了死信）。
struct FlashOutcomeReq { 1: required string reservation_id; 2: required i64 buyer_id }
struct FlashOutcome { 1: required string status; 2: optional string trade_no; 3: optional string reason }
struct RebuyItem { 1: required i64 sku_id; 2: required i32 quantity; 3: required string title }
struct RebuyResp { 1: required list<RebuyItem> items }
struct CancelReq { 1: required i64 buyer_id; 2: required string order_no; 3: optional string reason }

// 商家端只按会话绑定的店铺访问；不接收买家标识。
struct ShopOrderRef { 1: required i64 shop_id; 2: required string order_no }
struct OpsOrderRef { 1: required string order_no; 2: optional i64 buyer_id }
struct ShopOrdersReq {
  1: required i64 shop_id
  2: required i32 page
  3: required i32 page_size
  4: required string status
  5: required string query
  6: required i64 from_ms
  7: required i64 to_ms
  8: required bool overdue
}
struct ShopOrderRow {
  1: required OrderSummary summary
  2: required string buyer_masked
  3: required i64 paid_at_ms
}
struct ShopOrdersPage {
  1: required list<ShopOrderRow> items
  2: required i64 total
  3: required map<string, i64> counts
  4: required i64 overdue_count
  5: required i64 read_at_ms
  6: optional i64 past_due_count  // 已达到发货截止时间，不含 12 小时内将到期的订单
}
struct ShopOrderDetail {
  1: required ShopOrderRow row
  2: required CheckoutAddress receiver_masked
  3: required PriceBreakdown price
  4: required i64 commission_cents
  5: required i64 platform_subsidy_cents
  6: required string remark
  7: required string close_reason
  8: required list<OrderTimeline> timeline
  9: optional string shipment_carrier
  10: optional string shipment_waybill_no
}
struct ShipShopOrderReq {
  1: required i64 shop_id
  2: required string order_no
  3: required string carrier
  4: required string waybill_no
}
struct RevealShopReceiverReq {
  1: required i64 staff_id
  2: required i64 shop_id
  3: required string order_no
  4: required string request_key
  5: required string request_id
}
struct RevealedReceiver {
  1: required string name
  2: required string phone
  3: required string address
  4: required i32 remaining_today
}

struct ShopPaidTodayReq { 1: required i64 shop_id }
struct ShopPaidDay {
  1: required string date  // 北京时间 YYYY-MM-DD
  2: required i64 pay_cents
  3: required i64 orders
}
struct ShopPaidToday {
  1: required list<ShopPaidDay> trend  // 14 天，从早到晚；最后一项是截至当前的今天
  2: required ShopPaidDay yesterday_same_period
  3: required i64 read_at_ms  // 时间窗口的排他上界
}
struct OrderItemRef { 1: required i64 buyer_id; 2: required i64 order_item_id }
struct ReviewReplayReq { 1: required string event_id; 2: required string message_id }
struct ReviewReplayReceipt { 1: required string content_fingerprint }
struct ReviewFailureQuery { 1: required string event_id }
struct ReviewProjectionFailure {
  1: required string message_id
  2: required string content_fingerprint
  3: required i64 failed_at_ms
}

struct AgentCheckoutRef { 1: required i64 buyer_id; 2: required i64 proposal_id }
struct AgentCheckoutReq {
  1: required AgentCheckoutRef ref
  2: required string session_id
  3: required string version
  4: required string fingerprint
}
struct AgentCheckoutReceipt {
  1: required string status
  2: optional string message
  3: optional string trade_no
}

service OrderService {
  shopstats.PaidDays GetShopPaidDays(1: shopstats.Window req)
  shopstats.Ranking GetShopProductRanking(1: shopstats.RankQuery req)
  ShopPaidToday GetShopPaidToday(1: ShopPaidTodayReq req)
  ShopOrdersPage ListShopOrders(1: ShopOrdersReq req)
  ShopOrderDetail GetShopOrder(1: ShopOrderRef req)
  ShopOrderDetail GetOpsOrder(1: OpsOrderRef req)
  EmptyResult ShipShopOrder(1: ShipShopOrderReq req)
  RevealedReceiver RevealShopReceiver(1: RevealShopReceiverReq req)
  ListOrdersResp ListOrders(1: ListOrdersReq req)
  OrderDetail GetOrder(1: OrderRef req)
  TradeView GetTrade(1: GetTradeReq req)
  EmptyResult RemindShip(1: OrderRef req)
  RebuyResp Rebuy(1: OrderRef req)
  EmptyResult DeleteOrder(1: OrderRef req)
  EmptyResult CancelByBuyer(1: CancelReq req)
  CheckoutView CreateCheckout(1: CreateCheckoutReq req)
  CheckoutView GetCheckout(1: CheckoutRef req)
  CheckoutView UpdateCheckout(1: UpdateCheckoutReq req)
  PriceBreakdown QuotePrice(1: QuotePriceReq req)
  TradeResult PlaceOrder(1: PlaceOrderReq req)
  TradeResult GetByRequest(1: ByRequestReq req)
  EmptyResult CloseTrade(1: TradeRefReq req)
  EmptyResult CancelOrder(1: OrderRef req)
  EmptyResult ConfirmReceipt(1: OrderRef req)
  EmptyResult ShipOrder(1: OrderRef req)
  FlashOutcome GetFlashOutcome(1: FlashOutcomeReq req)
  // 评价按买家分片查订单行，返回的 lines 只包含指定行。
  OrderSummary GetOrderByItem(1: OrderItemRef req)
  ReviewReplayReceipt ReplayReviewProjection(1: ReviewReplayReq req)
  list<ReviewProjectionFailure> ListReviewProjectionFailures(1: ReviewFailureQuery req)
  AgentCheckoutReceipt ExecuteAgentCheckout(1: AgentCheckoutReq req)
  AgentCheckoutReceipt GetAgentCheckoutReceipt(1: AgentCheckoutRef req)
}

// 运营侧脱敏搜索和经营看板，必须使用运营订单专用内部凭据。
struct OpsOrdersReq {
  1: required i64 from_ms
  2: required i64 to_ms
  3: required i32 page
  4: required i32 page_size
  5: optional i64 buyer_id
  6: optional i64 shop_id
}
struct OpsOrderListRow {
  1: required string order_no
  2: required string trade_no
  3: required i64 shop_id
  4: required string shop_name
  5: required string status
  6: required i64 pay_cents
  7: required i64 created_at_ms
  8: required string buyer_masked
}
struct OpsOrdersPage { 1: required list<OpsOrderListRow> items; 2: required i64 total }
struct OpsDashboardReq { 1: required i64 read_at_ms }
struct OpsOrderMinute { 1: required i64 minute_ms; 2: required i64 gmv_cents; 3: required i64 orders }
struct OpsOrderDashboard {
  1: required i64 gmv_today_cents
  2: required i64 orders_today
  3: required i64 created_trades_today
  4: required i64 paid_trades_today
  5: required list<OpsOrderMinute> minutes
}
service OrderOpsService {
  OpsOrdersPage ListOpsOrders(1: OpsOrdersReq req)
  OpsOrderDashboard GetOpsOrderDashboard(1: OpsDashboardReq req)
}
