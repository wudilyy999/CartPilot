// 前端与模拟后端共享的接口类型。字段与 docs/platform/03-06 保持一致：ID 为字符串、金额为分、时间为 UTC ISO。

export type ID = string
export type Cents = number
export type ISODate = string

export interface ApiErrorBody {
  code: string
  message: string
  request_id: string
  details?: Record<string, unknown>
  retryable: boolean
}

export interface CursorPage<T> {
  items: T[]
  next_cursor?: string
  has_more: boolean
}

export interface PagedList<T> {
  items: T[]
  total: number
  page: number
  page_size: number
}

export type Degradable<T> = T & { degraded?: string[] }

/* ---------- 目录 ---------- */

export interface Category {
  id: ID
  name: string
  tagline: string
  product_count: number
}

export interface ShopBrief {
  id: ID
  name: string
  wordmark: string
  rating: number
  followers: number
}

export interface Shop extends ShopBrief {
  intro: string
  product_count: number
  opened_at: ISODate
  followed: boolean
}

export type StockState = 'in_stock' | 'low' | 'out'

export interface Sku {
  id: ID
  spec: Record<string, string>
  price_cents: Cents
  original_price_cents?: Cents
  stock_state: StockState
  stock_hint?: string
  purchase_limit: number
}

export interface ProductCard {
  id: ID
  title: string
  brand: string
  subtitle: string
  image: string
  price_cents: Cents
  original_price_cents?: Cents
  rating: number
  review_count: number
  sales_label: string
  shop_name: string
  tags: string[]
}

export interface FlashInfo {
  session_id: ID
  flash_price_cents: Cents
  ends_at: ISODate
  sold_ratio: number
}

export interface ProductDetail {
  id: ID
  title: string
  brand: string
  subtitle: string
  description: string
  images: string[]
  category: { id: ID; name: string }
  highlights: { label: string; detail: string }[]
  attributes: { name: string; value: string }[]
  spec_dims: { name: string; values: string[] }[]
  skus: Sku[]
  rating: number
  review_count: number
  sales_label: string
  shop: ShopBrief
  coupons: CouponTemplate[]
  flash_sale?: FlashInfo
  favorited: boolean
  data_notice: string
}

export interface Review {
  id: ID
  rating: number
  content: string
  spec: string
  author: string
  created_at: ISODate
  images: string[]
  reply?: string
}

export interface ReviewSummary {
  average: number
  count: number
  star_counts: Record<'1' | '2' | '3' | '4' | '5', number>
  tags: { label: string; count: number }[]
}

export interface SearchQuery {
  q?: string
  category_id?: ID
  brand?: string
  price_min_cents?: Cents
  price_max_cents?: Cents
  in_stock?: boolean
  sort?: 'relevance' | 'sales' | 'price_asc' | 'price_desc' | 'newest'
  page?: number
  page_size?: number
}

export interface SearchResult {
  items: ProductCard[]
  total: number
  page: number
  page_size: number
  facets: {
    categories: { id: ID; name: string; count: number }[]
    brands: { name: string; count: number }[]
    price_ranges: { min_cents: Cents; max_cents?: Cents; count: number }[]
  }
  degraded?: string[]
}

export interface HomeFeed {
  hero: { title: string; subtitle: string; product_id: ID; image: string; theme: 'light' | 'dark' }[]
  categories: Category[]
  flash?: FlashSession
  editorial: { title: string; subtitle: string; product_ids: ID[] }[]
}

/* ---------- 营销 ---------- */

export type CouponKind = 'full_reduction' | 'discount'

export interface CouponTemplate {
  id: ID
  issuer: 'platform' | 'shop'
  shop_id?: ID
  shop_name?: string
  product_ids?: ID[] // 缺省或空为全店通用
  kind: CouponKind
  title: string
  threshold_cents: Cents
  value: number // 满减为分；折扣为实付百分比（99.9 表示 9.99 折）
  valid_to: ISODate
  remaining_ratio: number
  claimed: number
  per_user_limit: number
}

export interface UserCoupon {
  id: ID
  template: CouponTemplate
  status: 'unused' | 'locked' | 'used' | 'expired'
  expires_at: ISODate
}

export interface FlashItem {
  activity_sku_id: ID
  product_id: ID
  title: string
  image: string
  flash_price_cents: Cents
  price_cents: Cents
  total: number
  sold_ratio: number
  per_user_limit: number
}

export interface FlashSession {
  id: ID
  title: string
  starts_at: ISODate
  ends_at: ISODate
  status: 'upcoming' | 'live' | 'ended'
  items: FlashItem[]
  server_time: ISODate
}

export type FlashReservationStatus = 'queued' | 'created' | 'failed'

export interface FlashReservation {
  reservation_id: ID
  status: FlashReservationStatus
  trade_no?: string
  reason?: string
}

/* ---------- 购物车与结算 ---------- */

export interface CartLine {
  sku_id: ID
  product_id: ID
  title: string
  image: string
  spec_label: string
  price_cents: Cents
  price_changed_cents?: Cents
  quantity: number
  max_quantity: number
  selected: boolean
  stock_state: StockState
  invalid_reason?: 'off_shelf' | 'out_of_stock' | 'spec_changed'
}

export interface CartShopGroup {
  shop: ShopBrief
  lines: CartLine[]
  coupon_hint?: string
}

export interface Cart {
  groups: CartShopGroup[]
  invalid: CartLine[]
  summary: PriceBreakdown & { selected_count: number }
}

export interface PriceBreakdown {
  items_cents: Cents
  shop_discount_cents: Cents
  platform_discount_cents: Cents
  shipping_cents: Cents
  payable_cents: Cents
}

export interface Address {
  id: ID
  receiver: string
  phone_masked: string
  region: string
  detail: string
  is_default: boolean
}

export interface CheckoutShop {
  shop: ShopBrief
  lines: { sku_id: ID; title: string; image: string; spec_label: string; price_cents: Cents; quantity: number; discount_cents: Cents }[]
  shipping_cents: Cents
  coupons: { id: ID; title: string; discount_cents: Cents; applicable: boolean; reason?: string }[]
  selected_coupon_id?: ID
  subtotal_cents: Cents
  remark?: string
}

export interface CheckoutSession {
  id: ID
  version: string
  expires_at: ISODate
  address?: Address
  shops: CheckoutShop[]
  platform_coupons: { id: ID; title: string; discount_cents: Cents; applicable: boolean; reason?: string }[]
  selected_platform_coupon_id?: ID
  price: PriceBreakdown
  warnings: string[]
  source: 'cart' | 'buy_now' | 'flash' | 'agent_proposal'
}

/* ---------- 订单与支付 ---------- */

export type OrderStatus = 'pending_payment' | 'paid' | 'shipped' | 'completed' | 'closed'
export type AftersaleBadge = 'none' | 'in_progress' | 'refunded' | 'partially_refunded'

export interface OrderLine {
  id: ID
  sku_id: ID
  product_id: ID
  title: string
  image: string
  spec_label: string
  price_cents: Cents
  quantity: number
  pay_cents: Cents
  refundable: boolean
  reviewed: boolean
}

export interface OrderSummary {
  order_no: string
  trade_no: string
  shop: ShopBrief
  status: OrderStatus
  aftersale: AftersaleBadge
  lines: OrderLine[]
  pay_cents: Cents
  created_at: ISODate
  pay_deadline?: ISODate
  actions: ('pay' | 'cancel' | 'remind' | 'track' | 'confirm' | 'review' | 'aftersale' | 'rebuy' | 'delete')[]
}

export interface TrackingEvent {
  time: ISODate
  status: string
  description: string
}

export interface OrderDetail extends OrderSummary {
  address: Address
  price: PriceBreakdown
  discounts: { label: string; amount_cents: Cents }[]
  remark?: string
  paid_at?: ISODate
  shipped_at?: ISODate
  completed_at?: ISODate
  auto_confirm_at?: ISODate
  shipment?: { carrier: string; waybill_no: string; events: TrackingEvent[]; delivered_at?: ISODate }
  logistics_follow?: { id: ID; status: 'active' | 'paused' | 'completed'; trigger_count: number }
  timeline: { status: OrderStatus; time: ISODate }[]
}

export interface Trade {
  trade_no: string
  pay_cents: Cents
  pay_deadline: ISODate
  status: 'pending_payment' | 'paid' | 'closed'
  orders: { order_no: string; shop_name: string; pay_cents: Cents }[]
}

export type PaymentStatus = 'created' | 'paying' | 'succeeded' | 'failed' | 'closed'

export interface PaymentResult {
  trade_no: string
  status: PaymentStatus
  payment_no?: string
  redirect_url?: string
}

/* ---------- 售后与评价 ---------- */

export type AftersaleType = 'refund_only' | 'return_refund'
export type AftersaleStatus =
  | 'requested'
  | 'approved'
  | 'returning'
  | 'returned'
  | 'refunding'
  | 'refunded'
  | 'rejected'
  | 'escalated'
  | 'closed'
  | 'cancelled'

export interface AftersaleEligibility {
  order_item_id: ID
  types: AftersaleType[]
  max_quantity: number
  max_amount_cents: Cents
  deadline: ISODate
  reasons: string[]
}

export interface Aftersale {
  as_no: string
  order_no: string
  line: OrderLine
  shop: ShopBrief
  type: AftersaleType
  status: AftersaleStatus
  reason: string
  quantity: number
  amount_cents: Cents
  shipping_refund_cents?: Cents
  created_at: ISODate
  deadline_at?: ISODate
  return_address?: string
  return_waybill?: string
  logs: { time: ISODate; actor: 'buyer' | 'merchant' | 'platform' | 'system' | 'carrier'; action: string; note?: string }[]
  actions: ('cancel' | 'ship_return' | 'escalate')[]
}

/* ---------- 账号与消息 ---------- */

export interface BuyerProfile {
  id: ID
  nickname: string
  phone_masked: string
  avatar?: string
  member_since: ISODate
}

export interface BuyerOverview {
  profile: BuyerProfile
  order_counts: Record<'pending_payment' | 'paid' | 'shipped' | 'to_review' | 'aftersale', number>
  coupon_count: number
  favorite_count: number
  unread_messages: number
  pending_proposals: number
}

export interface Session {
  access_token: string
  refresh_token: string
  expires_in: number
}

export interface DeviceSession {
  id: ID
  device: string
  location: string
  last_active_at: ISODate
  current: boolean
}

export type MessageType = 'trade' | 'aftersale' | 'promotion' | 'assistant' | 'system'

export interface Message {
  id: ID
  type: MessageType
  title: string
  body: string
  link?: string
  created_at: ISODate
  read: boolean
}

/* ---------- 智能体 ---------- */

export type AgentRole = 'buyer' | 'merchant'

export interface PageContext {
  page: 'home' | 'search' | 'product' | 'cart' | 'checkout' | 'order' | 'aftersale' | 'dashboard' | 'product_edit' | 'other'
  product_id?: ID
  order_no?: string
  as_no?: string
  query?: string
}

export interface Conversation {
  id: ID
  title: string
  updated_at: ISODate
  preview: string
}

export type ProposalKind =
  | 'cart_changes'
  | 'checkout'
  | 'checkout_submit'
  | 'coupon_claims'
  | 'aftersale'
  | 'automation'
  | 'product_patches'
  | 'price_changes'
  | 'inventory_adjustments'

export type ProposalStatus = 'pending' | 'executing' | 'executed' | 'rejected' | 'expired' | 'stale' | 'failed'

export interface ProposalLine {
  label: string
  detail?: string
  image?: string
  before?: string
  after?: string
  amount_cents?: Cents
}

export interface Proposal {
  id: ID
  kind: ProposalKind
  title: string
  lines: ProposalLine[]
  effect: string
  rationale: string
  status: ProposalStatus
  version: number
  expires_at: ISODate
  result?: { message: string; link?: string }
  diff?: string[]
  conversation_id: ID
}

export type RunStatus = 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled' | 'budget_exhausted' | 'interrupted'

export interface ToolActivity {
  id: ID
  tool: string
  label: string
  status: 'running' | 'succeeded' | 'failed'
  summary?: string
  duration_ms?: number
}

/** 结构化电商卡片：数据全部来自平台工具结果（试算、对比、物流、售后资格），模型只写解读文字。 */
interface CardBase {
  title: string
  /** 数据来源说明，例如“平台试算”“顺丰速运 物流轨迹” */
  source: string
  /** 平台核对数据的时间 */
  verified_at: ISODate
}

export interface CompareCardData extends CardBase {
  kind: 'compare'
  products: ProductCard[]
  rows: { name: string; values: (string | null)[]; different: boolean }[]
  /** 推荐的商品下标 */
  pick: number
  pick_reason: string
}

export type SavingsStep =
  | { kind: 'claim'; template_id: ID; label: string; detail: string; gain_cents: Cents }
  | { kind: 'add'; sku_id: ID; product_id: ID; label: string; detail: string; image: string; price_cents: Cents; gain_cents: Cents }

export interface SavingsCardData extends CardBase {
  kind: 'savings'
  before: PriceBreakdown
  after: PriceBreakdown
  steps: SavingsStep[]
}

export interface TrackingCardData extends CardBase {
  kind: 'tracking'
  order_no: string
  carrier?: string
  waybill_no?: string
  status: string
  /** 距最近一次物流更新（或付款后未发货）的小时数 */
  quiet_hours: number
  events: TrackingEvent[]
}

export interface AftersaleQuoteCardData extends CardBase {
  kind: 'aftersale_quote'
  order_no: string
  item: { title: string; spec_label: string; image: string; quantity: number }
  paid_cents: Cents
  refunded_cents: Cents
  max_refund_cents: Cents
  types: AftersaleType[]
  deadline: ISODate
}

/** 补货清单（商家）：按近 30 天日均销量估算还能卖几天，建议补到够卖 30 天。 */
export interface RestockCardData extends CardBase {
  kind: 'restock'
  /** 符合条件的总数；items 只列最紧急的前若干条 */
  total: number
  items: { sku_id: ID; product_id: ID; title: string; spec_label: string; image: string; available: number; daily_sales: number; suggested: number; link: string }[]
}

/** 滞销商品（商家）：周转天数 = 可售库存 ÷ 近 30 天日均销量。 */
export interface SlowMoversCardData extends CardBase {
  kind: 'slow_movers'
  /** 符合条件的总数；items 只列最紧急的前若干条 */
  total: number
  items: { product_id: ID; title: string; image: string; sales_30d: number; available: number; /** 近 30 天没有销量时为 null */ cover_days: number | null; stock_value_cents: Cents; link: string }[]
}

/** 发货截止（商家）：付款后 48 小时内需发货；blocked 为不能直接发货的原因。 */
export interface ShipDeadlineCardData extends CardBase {
  kind: 'ship_deadline'
  /** 符合条件的总数；items 只列最紧急的前若干条 */
  total: number
  items: { order_no: string; summary: string; image: string; quantity: number; deadline: ISODate; blocked?: string; link: string }[]
}

/** 售后处理时限（商家）：待处理申请与买家已寄回待确认收货；on_expire 为到期后平台的自动处理，没有自动处理时不填。 */
export interface AftersaleDeadlineCardData extends CardBase {
  kind: 'aftersale_deadline'
  /** 符合条件的总数；items 只列最紧急的前若干条 */
  total: number
  items: { as_no: string; title: string; image: string; type: AftersaleType; stage: 'requested' | 'returned'; reason: string; amount_cents: Cents; deadline: ISODate; on_expire?: string; link: string }[]
}

export type AgentCard = CompareCardData | SavingsCardData | TrackingCardData | AftersaleQuoteCardData | RestockCardData | SlowMoversCardData | ShipDeadlineCardData | AftersaleDeadlineCardData

/**
 * 页面内的助手提示（B-AG-12、M-AG-07）：由平台规则直接计算，不调用模型；点追问才会启动一次运行。
 * card 中的步骤（领券、加购）由用户在页面上直接点击完成，走与页面按钮相同的接口；link 为去处理的页面。
 */
export interface AgentInsight {
  headline: string
  detail: string
  tone: 'neutral' | 'positive' | 'attention'
  sources: string[]
  verified_at: ISODate
  ask: { label: string; prompt: string }
  link?: { label: string; to: string }
  card?: AgentCard
}

export interface AgentMessage {
  id: ID
  role: 'user' | 'assistant'
  content: string
  created_at: ISODate
  tools?: ToolActivity[]
  products?: ProductCard[]
  cards?: AgentCard[]
  proposals?: Proposal[]
  run_status?: RunStatus
}

export type AgentEvent =
  | { type: 'run.started'; run_id: ID; message_id: ID }
  | { type: 'message.delta'; message_id: ID; delta: string }
  | { type: 'tool.started'; message_id: ID; tool: ToolActivity }
  | { type: 'tool.finished'; message_id: ID; tool: ToolActivity }
  | { type: 'products.presented'; message_id: ID; products: ProductCard[] }
  | { type: 'card.presented'; message_id: ID; card: AgentCard }
  | { type: 'proposal.created'; message_id: ID; proposal: Proposal }
  | { type: 'run.finished'; message_id: ID; status: RunStatus; usage: { tokens: number; duration_ms: number } }

export interface AgentStatus {
  available: boolean
  model_label: string
  reason?: string
  approvable_proposal_kinds?: ProposalKind[]
}

export interface Automation {
  id: ID
  kind: 'price_drop' | 'restock' | 'logistics_follow' | 'stock_low' | 'bad_review' | 'aftersale_timeout'
  title: string
  rule_label: string
  target?: { label: string; image?: string }
  status: 'active' | 'paused' | 'completed'
  trigger_count: number
  last_triggered_at?: ISODate
  created_at: ISODate
  history: { time: ISODate; result: string }[]
}

export interface AssistantMemory {
  id: ID
  content: string
  created_at: ISODate
}

/* ---------- 商家端 ---------- */

export type StaffRole = 'owner' | 'operator' | 'service' | 'finance'

export interface MerchantMe {
  staff: { id: ID; name: string; role: StaffRole }
  shop: { id: ID; name: string; wordmark: string; status: 'active' | 'frozen' }
  shops: { id: ID; name: string; role: StaffRole }[]
}

export interface MerchantDashboard {
  today: {
    pay_cents: Cents
    orders: number
    visitors: number | null
    conversion: number | null
    compare: Record<'pay_cents' | 'orders' | 'visitors' | 'conversion', number | null>
  }
  todos: { key: string; label: string; count: number; link: string; urgent: boolean }[]
  trend: { date: string; pay_cents: Cents; orders: number }[]
  updated_at: ISODate
}

export type MerchantProductStatus = 'on_sale' | 'in_warehouse' | 'auditing' | 'rejected' | 'taken_down' | 'draft'

export interface MerchantProductRow {
  id: ID
  title: string
  image: string
  category: string
  price_range: string
  stock: number
  sales: number
  status: MerchantProductStatus
  reject_reason?: string
  updated_at: ISODate
}

export interface CategoryAttribute {
  name: string
  input_type: 'text' | 'select' | 'multi_select' | 'number'
  options?: string[]
  required: boolean
}

export interface MerchantProductEdit {
  id?: ID
  version: number
  title: string
  brand: string
  category_id: ID
  subtitle: string
  description: string
  images: string[]
  attributes: Record<string, string>
  spec_dims: { name: string; values: string[] }[]
  skus: { id?: ID; spec: Record<string, string>; price_cents: Cents; stock: number; code: string; weight_g?: number }[]
  shipping_template_id: ID
  status: MerchantProductStatus
}

export interface ProductDraftSuggestion {
  field: 'title' | 'subtitle' | 'description' | `attribute:${string}`
  label: string
  current: string
  suggested: string
  evidence: string
}

export interface InventoryRow {
  sku_id: ID
  product_id: ID
  title: string
  image: string
  spec_label: string
  available: number
  reserved: number
  sold: number
  alert_threshold: number
}

export interface StockLedgerEntry {
  id: ID
  time: ISODate
  biz_type: 'order_reserve' | 'order_release' | 'order_confirm' | 'adjust' | 'flash_allocate' | 'aftersale_return'
  biz_no: string
  delta_available: number
  delta_reserved: number
  operator: string
  reason?: string
}

export interface MerchantOrderRow {
  order_no: string
  status: OrderStatus
  aftersale: AftersaleBadge
  buyer_masked: string
  item_summary: string
  image: string
  quantity: number
  pay_cents: Cents
  paid_at?: ISODate
  created_at: ISODate
  ship_deadline?: ISODate
  overdue_risk: boolean
}

export interface MerchantOrderDetail {
  order_no: string
  trade_no: string
  status: OrderStatus
  aftersale: AftersaleBadge
  lines: OrderLine[]
  receiver: { name: string; phone_masked: string; address_masked: string }
  remark?: string
  price: PriceBreakdown & { commission_cents: Cents; platform_subsidy_cents: Cents; settle_cents: Cents }
  shipment?: { carrier: string; waybill_no: string; events: TrackingEvent[]; delivered_at?: ISODate }
  logistics_follow?: { id: ID; status: 'active' | 'paused' | 'completed'; trigger_count: number }
  timeline: { status: OrderStatus; time: ISODate }[]
  created_at: ISODate
}

export interface MerchantAftersaleRow {
  as_no: string
  order_no: string
  type: AftersaleType
  status: AftersaleStatus
  item_title: string
  image: string
  amount_cents: Cents
  shipping_refund_cents?: Cents
  reason: string
  deadline_at?: ISODate
  created_at: ISODate
}

export interface AftersaleAdvice {
  recommendation: 'approve' | 'reject' | 'negotiate'
  summary: string
  facts: { label: string; value: string }[]
}

export interface ShopCouponRow {
  id: ID
  title: string
  kind: CouponKind
  threshold_cents: Cents
  value: number
  total: number
  claimed: number
  used: number
  per_user_limit: number
  valid_from: ISODate
  valid_to: ISODate
  status: 'active' | 'stopped' | 'expired' | 'scheduled'
  product_ids: ID[]
}

export interface FlashRegistration {
  id: ID
  session: { id: ID; title: string; starts_at: ISODate; ends_at: ISODate; register_deadline: ISODate }
  sku_label: string
  image: string
  flash_price_cents: Cents
  quantity: number
  per_user_limit: number
  status: 'pending' | 'approved' | 'rejected' | 'closed' | 'allocating'
  reject_reason?: string
}

export interface MerchantReviewRow {
  id: ID
  product_title: string
  image: string
  rating: number
  content: string
  author: string
  created_at: ISODate
  reply?: string
  appeal_status?: 'pending' | 'accepted' | 'rejected'
}

export interface MerchantAccount {
  pending_cents: Cents
  available_cents: Cents
  frozen_cents: Cents
  next_settlement_at: ISODate
}

export interface LedgerEntry {
  id: ID
  time: ISODate
  type: 'order_settle' | 'commission' | 'refund' | 'settlement' | 'withdraw' | 'withdraw_return' | 'subsidy' | 'adjustment'
  biz_no: string
  amount_cents: Cents
  balance_after_cents: Cents
  account: 'pending' | 'available' | 'frozen'
  description: string
}

export interface Statement {
  id: ID
  period: string
  order_count: number
  gross_cents: Cents
  commission_cents: Cents
  refund_cents: Cents
  subsidy_cents: Cents
  net_cents: Cents
  status: 'pending_review' | 'settled' | 'rejected'
  settled_at?: ISODate
}

export interface Withdrawal {
  id: ID
  amount_cents: Cents
  bank_masked?: string
  status: 'pending_review' | 'approved' | 'paying' | 'paid' | 'failed' | 'rejected'
  created_at: ISODate
  reason?: string
}

export interface ShopStaff {
  id: ID
  name: string
  phone_masked: string
  role: StaffRole
  joined_at: ISODate
  last_login_at?: ISODate
}

export interface ShippingTemplate {
  id: ID
  name: string
  charge_by: 'count' | 'weight'
  first_unit: number
  first_cents: Cents
  extra_unit: number
  extra_cents: Cents
  free_threshold_cents?: Cents
  excluded_regions: string[]
  used_by: number
}

export interface OnboardingApplication {
  id: ID
  status: 'draft' | 'pending_review' | 'approved' | 'rejected'
  version: number
  entity_type: 'company' | 'individual'
  entity_name: string
  credit_code: string
  legal_person: string
  contact_name: string
  contact_phone: string
  shop_name: string
  categories: ID[]
  license_images: string[]
  reject_reason?: string
  submitted_at?: ISODate
}

/* ---------- 运营端 ---------- */

export interface AdminMe {
  staff: { id: ID; name: string; title: string }
  permissions: string[]
}

export interface AdminDashboard {
  gmv_today_cents: Cents
  orders_today: number
  pay_success_rate: number | null
  aftersale_rate: number | null
  minute_series: { minute: string; gmv_cents: Cents; orders: number }[]
  flash_live?: { session: string; requests: number; passed: number; sold: number; total: number }
  health: { service: string; error_rate: number; p99_ms: number; status: 'ok' | 'warn' | 'down' }[]
  mq: { backlog: number; dead_letters: number; outbox_pending: number; outbox_oldest_s: number } | null
  alerts: { id: ID; level: 'info' | 'warning' | 'critical'; title: string; time: ISODate }[]
  degraded?: string[]
}

export interface MerchantApplicationRow {
  id: ID
  entity_name: string
  shop_name: string
  entity_type: 'company' | 'individual'
  categories: string[]
  submitted_at: ISODate
  status: 'pending_review' | 'approved' | 'rejected'
  risk_flags: string[]
}

export interface AdminMerchantRow {
  shop_id: ID
  name: string
  status: 'active' | 'frozen' | 'terminated'
  categories: string[]
  gmv_30d_cents: Cents
  orders_30d: number
  refund_rate: number
  rating: number
  violations: number
  opened_at: ISODate
}

export interface AuditQueueItem {
  spu_id: ID
  title: string
  image: string
  shop_name: string
  category: string
  price_range: string
  submitted_at: ISODate
  ai_review: { risk: 'low' | 'medium' | 'high'; findings: { label: string; evidence: string }[] }
}

export interface AdminCategory {
  id: ID
  name: string
  parent_id?: ID
  level: 1 | 2 | 3
  commission_rate_bp: number
  product_count: number
  children?: AdminCategory[]
  attributes?: CategoryAttribute[]
}

export interface Campaign {
  id: ID
  kind: 'platform_coupon' | 'full_reduction' | 'flash_session'
  title: string
  period: { from: ISODate; to: ISODate }
  status: 'scheduled' | 'live' | 'ended' | 'stopped'
  metrics: { label: string; value: string }[]
  warmup?: 'not_started' | 'ready' | 'mismatch'
}

export interface AdminOrderRow {
  order_no: string
  buyer_masked: string
  shop_name: string
  status: OrderStatus
  pay_cents: Cents
  created_at: ISODate
}

export interface ArbitrationCase {
  as_no: string
  order_no: string
  shop_name: string
  buyer_masked: string
  item_title: string
  image: string
  amount_cents: Cents
  buyer_claim: string
  merchant_claim: string
  evidence: { party: 'buyer' | 'merchant'; label: string }[]
  escalated_at: ISODate
  status: 'pending' | 'ruled'
  ruling?: string
}

export interface SettlementBatch {
  id: ID
  period: string
  shop_count: number
  net_cents: Cents
  status: 'pending_review' | 'settled' | 'rejected'
  created_at: ISODate
}

export interface AdminWithdrawalRow {
  id: ID
  shop_name: string
  amount_cents: Cents
  available_after_cents: Cents
  status: Withdrawal['status']
  created_at: ISODate
  risk_flags: string[]
}

export interface ReconciliationDay {
  date: string
  platform_count: number
  channel_count: number
  matched: number
  discrepancies: { id: ID; type: 'long' | 'short' | 'amount'; payment_no: string; platform_cents?: Cents; channel_cents?: Cents; status: 'open' | 'resolved'; resolution?: string }[]
}

export interface RiskEvent {
  id: ID
  type: 'multi_account' | 'coupon_abuse' | 'flash_script' | 'payment_anomaly'
  subject: string
  score: number
  detail: string
  time: ISODate
  status: 'open' | 'blocked' | 'dismissed'
}

export interface BlocklistEntry {
  id: ID
  kind: 'user' | 'device' | 'ip'
  value: string
  reason: string
  expires_at?: ISODate
  created_by: string
}

export interface AiMetrics {
  runs: number
  success_rate: number
  avg_duration_ms: number
  tokens: number
  cost_cents: Cents | null
  unmetered_calls?: number
  degraded_count: number
  proposals_created: number
  proposal_approval_rate: number
  automation_triggers: number
  daily: { date: string; runs: number; success_rate: number; cost_cents: Cents | null }[]
  by_tool: { tool: string; calls: number; error_rate: number; p95_ms: number }[]
}

export interface ModelRoute {
  scene: 'buyer_chat' | 'merchant_chat' | 'product_enrich' | 'product_audit' | 'embedding' | 'summary' | 'evaluation'
  primary: string
  fallback?: string
  timeout_ms: number
  daily_quota_tokens: number
  breaker: 'closed' | 'open' | 'half_open'
}

export interface AgentRunRow {
  id: ID
  actor: string
  role: AgentRole | 'platform'
  trigger: 'user' | 'automation' | 'platform'
  status: RunStatus
  first_message: string
  tools: number
  tokens: number | null
  duration_ms: number | null
  created_at: ISODate
  labels: string[]
}

export interface AgentRunReplay extends AgentRunRow {
  model?: string
  steps: (
    | { kind: 'message'; role: 'user' | 'assistant'; content: string; time: ISODate }
    | { kind: 'model'; tokens_in: number; tokens_out: number; latency_ms: number; time: ISODate }
    | { kind: 'tool'; tool: string; args: string; result: string; status: 'succeeded' | 'failed'; latency_ms: number; time: ISODate }
    | { kind: 'proposal'; title: string; status: ProposalStatus; time: ISODate }
  )[]
}

export interface EvalSuite {
  id: ID
  name: string
  role: AgentRole | 'platform'
  case_count: number
  last_run?: EvalRunSummary | null
}

export interface EvalRunSummary {
  id: ID
  suite_id: ID
  model: string
  status: 'running' | 'finished'
  started_at: ISODate
  success_rate: number | null
  safety_violations?: number
  avg_cost_cents?: Cents
  p95_ms: number | null
}

export interface EvalRunReport extends EvalRunSummary {
  model_calls?: { case_id: ID; model: string; cost_micros: number | null }[]
  cases: { id: ID; title: string; passed: boolean | null; failure?: string | null; cost_cents?: Cents; duration_ms: number | null }[]
}

export interface MqTopic {
  topic: string
  group: string
  backlog: number
  tps: number
  dead_letters: number
}

export interface DeadLetter {
  id: ID
  topic: string
  group: string
  event_type: string
  key: string
  attempts: number
  last_error: string
  payload: string
  first_failed_at: ISODate
  status: 'open' | 'replayed' | 'discarded'
}

export interface JobStatus {
  name: string
  service: string
  schedule: string
  last_run_at: ISODate
  last_result: 'succeeded' | 'failed' | 'running'
  duration_ms: number
  leader: string
}

export interface OutboxStatus {
  service: string
  pending: number
  oldest_s: number
}

export interface FeatureSwitch {
  key: string
  label: string
  description: string
  enabled: boolean
  auto: boolean
  updated_by: string
  updated_at: ISODate
}

export interface RateLimitRule {
  key: string
  label: string
  scope: 'gateway' | 'user' | 'ip' | 'hotspot'
  limit: number
  window: string
}

export interface AdminStaff {
  id: ID
  name: string
  username: string
  roles: string[]
  status: 'active' | 'disabled'
  last_login_at?: ISODate
}

export interface AdminRole {
  id: ID
  name: string
  description: string
  permissions: string[]
  staff_count: number
}

export interface PermissionNode {
  key: string
  label: string
  children?: PermissionNode[]
}

export interface AuditLogRow {
  id: ID
  time: ISODate
  actor: string
  permission: string
  target: string
  summary: string
  result: 'succeeded' | 'failed'
  ip: string
}
