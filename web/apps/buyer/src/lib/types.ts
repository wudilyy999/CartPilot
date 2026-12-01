/**
 * 买家网关在共享契约之外额外返回的字段（模拟网关已实现）。
 * 已在汇报中提给根负责人，待并入 packages/contracts 后改为直接引用。
 */
import type {
  Address,
  Aftersale,
  AftersaleEligibility,
  Category,
  CheckoutSession,
  CouponTemplate,
  CursorPage,
  FlashItem,
  FlashReservation,
  FlashSession,
  HomeFeed,
  OrderDetail,
  OrderLine,
  OrderSummary,
  ProductCard,
  ProductDetail,
  Review,
  ReviewSummary,
  Shop,
  ShopBrief,
  UserCoupon,
} from '@cartpilot/contracts'

export interface FlashItemView extends FlashItem {
  sold_out: boolean
  my_reservation?: FlashReservation
}
export type FlashSessionView = Omit<FlashSession, 'items'> & { items: FlashItemView[] }

export interface HomeData extends Omit<HomeFeed, 'flash'> {
  flash?: FlashSessionView
  next_flash?: FlashSessionView
  products: ProductCard[]
  assistant_prompt: { title: string; placeholder: string; suggestions: string[] }
}

export type Feed = CursorPage<ProductCard> & { degraded?: string[] }

export interface CategoryNode extends Category {
  children: { id: string; name: string; image: string; product_count: number; brands: string[] }[]
}

export type ProductView = ProductDetail & { restock_alerts: string[] }
export type ReviewPage = CursorPage<Review> & { summary: ReviewSummary }
export type ShopView = Shop & { logo?: string; coupons: CouponTemplate[] }

export interface CompareResult {
  products: ProductCard[]
  rows: { name: string; values: (string | null)[]; different: boolean }[]
}

export type SavedProduct = { product: ProductCard; available: boolean } & ({ saved_at: string; price_drop_cents?: number } | { viewed_at: string })

export type CouponPage = CursorPage<UserCoupon> & { counts: Record<'unused' | 'used' | 'expired', number> }

export interface Quote {
  price: CheckoutSession['price']
  after_coupon_cents: number
}

export type CheckoutView = CheckoutSession

export interface OrderLineView extends OrderLine {
  aftersale_no?: string
}

export interface OrderEntry {
  key: string
  trade_no: string
  merged: boolean
  pay_cents: number
  pay_deadline?: string
  orders: (OrderSummary & { lines: OrderLineView[] })[]
}

export type OrderView = Omit<OrderDetail, 'lines'> & {
  lines: OrderLineView[]
  close_reason?: string
  closed_at?: string
  trade_pay_cents: number
  trade_order_count: number
}

export type AftersaleView = Aftersale & { merchant_claim?: string; ruling?: string; description?: string; line: OrderLineView }

export type EligibilityView = AftersaleEligibility & { line: OrderLineView; order_no: string; order_status: string; active_as_no?: string }

export interface ReviewEligibility {
  line: OrderLineView
  order_no: string
  shop: ShopBrief
  allowed: boolean
  submission_available?: boolean
  reviewed: boolean
  deadline?: string
}

export interface Cashier {
  trade_no: string
  pay_cents: number
  pay_deadline: string
  status: 'pending_payment' | 'paid' | 'closed'
  orders: { order_no: string; shop_name: string; pay_cents: number }[]
  channels: { id: string; label: string; description: string }[]
}

export interface PaymentStatusView {
  trade_no: string
  status: 'created' | 'paying' | 'succeeded' | 'failed' | 'closed'
  payment_no?: string
  resume_available?: boolean
  pay_cents: number
  first_order_no: string
}

export interface Overview {
  profile: { id: string; nickname: string; phone_masked: string; member_since: string }
  order_counts: Record<'pending_payment' | 'paid' | 'shipped' | 'to_review' | 'aftersale', number>
  coupon_count: number
  favorite_count: number
  history_count: number
  unread_messages: number
  pending_proposals: number
}

export type AddressList = { items: Address[]; limit: number }
