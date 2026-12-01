// marketing 服务：优惠券模板、领券与锁/核销/解锁（docs/platform/04 §4、08 §2.1、09 §5）。ID i64，金额分，时间 UTC 毫秒。
namespace java dev.cartpilot.contract.marketing

struct TemplateInput {
  1: required string issuer        // platform / shop
  2: required i64 shop_id          // platform 券为 0
  3: required string type          // full_reduction 满减 / discount 折扣
  4: required i64 threshold_cents  // 使用门槛
  5: required i64 value           // 满减=减多少分；折扣=千分比（如 850 = 8.5 折）
  6: required i64 max_discount_cents // 折扣封顶，满减为 0
  7: required i64 total           // 发行总量
  8: required i32 per_user_limit  // 每人限领
  9: required i64 valid_from_ms
  10: required i64 valid_to_ms
  11: optional string campaign_title
  12: optional string operation_id
  13: optional list<i64> product_ids // 店铺券适用 SPU；缺省或空为全店通用
}

struct Template {
  1: required i64 id
  2: required TemplateInput input
  3: required string status       // draft / active / ended
  4: required i64 claimed         // 全部用户已领数量
  5: required string title        // 展示用券名，如“满99减10”“满200享8.5折”，与试算同一口径
}

struct UserCoupon {
  1: required i64 id
  2: required i64 template_id
  3: required string status       // unused / locked / used / expired
  4: optional string lock_trade_no
  5: optional string used_order_no
  6: required i64 expires_at_ms
}

struct ByIdReq { 1: required i64 id }
struct ByOperationIdReq { 1: required string operation_id } // 运营写入的原审计请求号
struct Empty { }

// 可领券：进行中且在有效期内的模板。user_id 为 0 表示未登录，mine 恒为 0。
struct ListAvailableReq {
  1: required i64 user_id
  2: optional i64 shop_id         // 给了只返回平台券与该店铺券
  3: optional bool shop_only      // 与 shop_id 同用：只返回该店铺券（店铺页）
  4: required i32 offset
  5: required i32 limit           // 1–50
  6: optional i64 spu_id          // 商品页只返回适用于该 SPU 的券（shop_id 由商品事实确定）
}
struct AvailableTemplate {
  1: required Template template
  2: required i32 mine            // 当前用户已领张数
}
struct ListAvailableResp {
  1: required list<AvailableTemplate> items
  2: required bool has_more
}
struct AdminPage { 1: required i32 offset; 2: required i32 limit }
struct PlatformTemplates { 1: required list<Template> items; 2: required i64 total }

struct ClaimReq {
  1: required i64 user_id
  2: required i64 template_id
  3: optional string idempotency_key   // 同一请求重试返回同一张券
}
struct ClaimResp {
  1: required i64 user_coupon_id
  2: required MyCoupon coupon
}

// 我的券按买家视角分组：unused = 未过期未使用（含已用于待付款订单的锁定券）；
// used = 已核销；expired = 已过期（含过期未使用、库里仍为 unused 的券）。
struct ListMineReq {
  1: required i64 user_id
  2: required string status       // unused / used / expired
  3: optional string cursor
  4: required i32 limit
}
struct MyCoupon {
  1: required UserCoupon coupon   // status 为展示状态：过期未用的券返回 expired
  2: required Template template
  3: required i32 mine            // 该用户在此模板下已领张数
}
struct CouponCounts {
  1: required i32 unused
  2: required i32 used
  3: required i32 expired
}
struct ListMineResp {
  1: required list<MyCoupon> items
  2: required bool has_more
  3: optional string next_cursor
  4: required CouponCounts counts
}

struct LockReq {
  1: required i64 user_id
  2: required string trade_no
  3: required list<i64> template_ids
  4: optional list<i64> coupon_ids   // 与 template_ids 一一对应、同序：锁定试算选中的这几张；缺省按最早过期选
  5: optional list<LockShop> shops   // order 最新商品快照及实际分摊；指定商品券必须提供
}
struct LockResp { 1: required list<i64> locked_ids }  // 实际锁定的 user_coupon id

struct ByTradeReq { 1: required string trade_no }

struct FlashSessionInput {
  1: required i64 start_at_ms
  2: required i64 end_at_ms
  3: required i64 register_deadline_ms
  4: optional string campaign_title
  5: optional string operation_id
}
struct FlashSession { 1: required i64 id; 2: required FlashSessionInput input; 3: optional i32 registered }
struct FlashSessions {
  1: required list<FlashSession> items
  2: optional i64 total // 运营分页才返回总数
}
struct FlashRegistration {
  1: required i64 session_id
  2: required i64 sku_id
  3: required i64 shop_id
  4: required i64 flash_price_cents
  5: required i32 total
  6: required i32 per_user_limit
}
struct FlashActivity {
  1: required i64 id
  2: required FlashRegistration input
  3: required string status
  4: required i32 reserved
  5: required i64 budget          // 可售名额 = 报名总数 − 1% 安全余量
  6: required i64 remaining       // 剩余名额：已预热读 Redis 可售数，未预热为 budget − reserved
}
struct FlashActivityPage {
  1: required i64 session_id
  2: required i64 after_id // 0 为首页
}
struct FlashActivities {
  1: required list<FlashActivity> items
  2: optional i64 next_after_id // 仅运营分页使用，有下一页时返回本页最后一个活动 ID
}
struct FlashDecision { 1: required i64 id; 2: required bool approve; 3: optional string reason }
struct FlashWarmupStatus {
  1: required string status
  2: required i64 remaining
  3: required i64 pending
}
struct FlashTokenReq {
  1: required i64 activity_sku_id
  2: required i64 user_id
  3: required i64 address_id
  4: required string device_id
  5: required string ip
}
struct FlashToken { 1: required string token; 2: required i64 expires_at_ms }
// 收货地址取资格签发时绑定的地址（Redis 资格值 uid:address），提交时不能更换。
struct FlashReserveReq {
  1: required i64 activity_sku_id
  2: required i64 user_id
  4: required string token
  5: required i32 qty
}
struct FlashReservationReq {
  1: required i64 activity_sku_id
  2: required i64 user_id
  3: required string reservation_id
}
struct FlashReservation {
  1: required string reservation_id
  2: required string status
  3: required string trade_no
  4: required string reason
}
struct MyFlashReservationsReq {
  1: required i64 user_id
  2: required list<i64> activity_sku_ids   // 1–100
}
struct MyFlashReservation {
  1: required i64 activity_sku_id
  2: required FlashReservation reservation
}
// 每个活动商品只返回该用户最近一次已落库的预约；仍在预约流里未转运的不在其中。
struct MyFlashReservations { 1: required list<MyFlashReservation> items }

// 结算试算（docs/platform/04 B-CHK-01 第 3 步）：枚举平台券，在未指定的店铺上求店铺券组合，取优惠合计最大；每张店铺单至少实付 1 分。
// 选择语义：selected_* 指定且可用则用它，否则自动最优；no_* 为 true 表示不用券。
struct QuoteItem {
  1: required i64 spu_id
  2: required i64 amount_cents
  3: optional i64 shop_discount_cents // 锁券时提供实际店铺券分摊
}
struct LockShop {
  1: required i64 shop_id
  2: required i64 coupon_id
  3: required list<QuoteItem> items
  4: optional list<i64> product_ids // 试算时的范围
}
struct QuoteShop {
  1: required i64 shop_id
  2: required i64 items_cents
  3: optional i64 selected_coupon_id
  4: optional bool no_coupon
  5: optional list<QuoteItem> items // 由 order 按商品快照填写
}
struct QuoteReq {
  1: required i64 user_id
  2: required list<QuoteShop> shops
  3: optional i64 selected_platform_coupon_id
  4: optional bool no_platform_coupon
}
struct CouponOption {
  1: required i64 user_coupon_id
  2: required i64 template_id
  3: required string title
  4: required i64 discount_cents
  5: required bool applicable
  6: optional string reason
  7: optional list<i64> product_ids // 本券适用的 SPU
}
struct ShopQuote {
  1: required i64 shop_id
  2: required list<CouponOption> coupons
  3: optional i64 selected_coupon_id
  4: required i64 discount_cents
}
struct QuoteResp {
  1: required list<ShopQuote> shops
  2: required list<CouponOption> platform_coupons
  3: optional i64 selected_platform_coupon_id
  4: required i64 platform_discount_cents
}

// 助手领券：预览整批模板与用户已领张数，执行按模板号升序加锁并核对事实。
struct AgentClaimRef {
  1: required i64 user_id
  2: required i64 proposal_id
}
struct PreviewAgentClaimReq {
  1: required i64 user_id
  2: required list<i64> template_ids
}
struct AgentClaimPreviewLine {
  1: required Template template
  2: required i32 mine
  3: required string template_fingerprint
}
struct AgentClaimPreview {
  1: required list<AgentClaimPreviewLine> lines // 按 template.id 升序，任一不可领则预览失败
}
struct AgentClaimLine {
  1: required i64 template_id
  2: required i32 expected_mine
  3: required string template_fingerprint
}
struct AgentClaimReq {
  1: required AgentClaimRef ref
  2: required string fingerprint // 已授权提案指纹
  3: required list<AgentClaimLine> lines
}
struct AgentClaimReceipt {
  1: required string status // executed / stale / not_found
  2: optional list<i64> coupon_ids // executed 时按 template_id 升序返回
  3: required string fingerprint // not_found 时为空
}

service MarketingService {
  QuoteResp Quote(1: QuoteReq req)
  i64 CreateTemplate(1: TemplateInput req)
  Template GetTemplate(1: ByIdReq req)
  Template GetPlatformTemplateByOperation(1: ByOperationIdReq req)
  PlatformTemplates ListPlatformTemplates(1: AdminPage req)
  Empty ActivateTemplate(1: ByIdReq req)
  ListAvailableResp ListAvailable(1: ListAvailableReq req)
  ClaimResp Claim(1: ClaimReq req)
  AgentClaimPreview PreviewAgentClaim(1: PreviewAgentClaimReq req)
  AgentClaimReceipt ExecuteAgentClaim(1: AgentClaimReq req)
  AgentClaimReceipt GetAgentClaimReceipt(1: AgentClaimRef req)
  ListMineResp ListMine(1: ListMineReq req)
  LockResp Lock(1: LockReq req)
  Empty Consume(1: ByTradeReq req)      // 支付成功：locked → used
  Empty Unlock(1: ByTradeReq req)       // 关单：locked → unused
  i64 CreateFlashSession(1: FlashSessionInput req)
  FlashSessions ListFlashSessions(1: Empty req)
  FlashSession GetFlashSession(1: ByIdReq req)
  FlashSession GetFlashSessionByOperation(1: ByOperationIdReq req)
  FlashSessions ListAdminFlashSessions(1: AdminPage req)
  i64 RegisterFlash(1: FlashRegistration req)
  FlashActivity DecideFlash(1: FlashDecision req)
  FlashActivities ListFlashActivities(1: ByIdReq req)
  FlashRegistrationRows ListSessionRegistrations(1: SessionRegistrationPage req)
  FlashActivities ListAdminFlashActivities(1: FlashActivityPage req)
  Empty WarmupFlash(1: ByIdReq req)
  FlashWarmupStatus GetFlashWarmupStatus(1: ByIdReq req)
  FlashToken IssueFlashToken(1: FlashTokenReq req)
  FlashReservation ReserveFlash(1: FlashReserveReq req)
  FlashReservation GetFlashReservation(1: FlashReservationReq req)
  MyFlashReservations ListMyFlashReservations(1: MyFlashReservationsReq req)
}

// 商家网关从已校验的店铺会话填充 shop_id。
struct ShopTemplatePage { 1: required i64 shop_id; 2: required i32 offset; 3: required i32 limit }
struct ShopTemplateRef { 1: required i64 shop_id; 2: required i64 id }
struct ShopTemplateRow { 1: required Template template; 2: required i64 used }
struct ShopTemplates { 1: required list<ShopTemplateRow> items; 2: required i64 total }
struct ShopTemplateDay { 1: required string date; 2: required i64 claimed; 3: required i64 used }
struct ShopTemplateStats {
  1: required i64 claimed
  2: required i64 used
  3: required list<ShopTemplateDay> daily
  4: optional list<i64> product_ids
}
service ShopCouponService {
  FlashSessions ListShopFlashSessions(1: ShopTemplatePage req)
  FlashRegistrationRows ListShopFlashRegistrations(1: ShopTemplatePage req)
  FlashRegistrationRow SubmitShopFlash(1: ShopFlashInput req)
  ShopTemplates ListShopTemplates(1: ShopTemplatePage req)
  ShopTemplateRow CreateShopTemplate(1: TemplateInput req)
  ShopTemplateRow StopShopTemplate(1: ShopTemplateRef req)
  ShopTemplateStats GetShopTemplateStats(1: ShopTemplateRef req)
}

struct SessionRegistrationPage { 1: required i64 session_id; 2: required i32 offset; 3: required i32 limit }
struct ShopFlashInput { 1: required FlashRegistration registration; 2: required string request_id }
struct FlashRegistrationRow {
  1: required i64 id; 2: required FlashRegistration input; 3: required FlashSession session
  4: required string status; 5: required string reject_reason
  6: required string title; 7: required string spec_label; 8: required string image
  9: optional i64 price_cents; 10: required string shop_name
}
struct FlashRegistrationRows { 1: required list<FlashRegistrationRow> items; 2: required i64 total }
