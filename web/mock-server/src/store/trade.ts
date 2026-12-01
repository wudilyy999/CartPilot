/**
 * 模拟交易域的内存状态与规则（docs/platform/08）。三端路由共享这里的函数，保证买家下单后商家与运营看到同一份数据。
 * 金额全部为分；所有状态迁移都检查当前状态，与真实服务的条件更新语义一致。
 */
import type {
  Address,
  AftersaleStatus,
  AftersaleType,
  Cents,
  CheckoutSession,
  CouponTemplate,
  Message,
  MessageType,
  OrderStatus,
  PaymentStatus,
  PriceBreakdown,
  TrackingEvent,
} from '@cartpilot/contracts'
import { Fail } from '../http'
import { minPrice, product, products, shop, shopBrief, shops, sku, specLabel, type SkuRow } from './catalog'

export const now = () => new Date().toISOString()
const minutes = (m: number) => new Date(Date.now() + m * 60_000).toISOString()
const daysAgo = (d: number, h = 0) => new Date(Date.now() - d * 86400_000 - h * 3600_000).toISOString()
let seq = 1000
export const nextId = (prefix: string) => `${prefix}${Date.now().toString(36)}${(seq++).toString(36)}`.toUpperCase()
const orderNo = (prefix: string) => `${prefix}${new Date().toISOString().slice(0, 10).replaceAll('-', '')}${String(seq++).padStart(8, '0')}`

/* ---------------- 用户 ---------------- */

export const BUYER_ID = 'u-1001'
export const buyer = { id: BUYER_ID, nickname: '林知夏', phone: '13812345678', phone_masked: '138****5678', member_since: daysAgo(420) }
export const addresses: Address[] = [
  { id: 'addr-1', receiver: '林知夏', phone_masked: '138****5678', region: '上海市 徐汇区', detail: '漕溪北路 88 号 1203 室', is_default: true },
  { id: 'addr-2', receiver: '林知夏', phone_masked: '138****5678', region: '浙江省 杭州市 西湖区', detail: '文三路 478 号 华星科技大厦 6 层', is_default: false },
]

/* ---------------- 购物车 ---------------- */

export interface CartRow {
  sku_id: string
  quantity: number
  selected: boolean
  price_at_add: Cents
  added_at: string
}
export const cart: CartRow[] = []

function seedCart(skuId: string, quantity: number, priceDelta = 0) {
  const found = sku(skuId)!
  cart.push({ sku_id: skuId, quantity, selected: true, price_at_add: found.sku.price_cents + priceDelta, added_at: daysAgo(2) })
}

/* ---------------- 优惠券 ---------------- */

export const couponTemplates: (CouponTemplate & { total: number; used: number; valid_from: string; status: 'active' | 'stopped' | 'scheduled' })[] = [
  { id: 'ct-p1', issuer: 'platform', kind: 'full_reduction', title: '平台满 399 减 40', threshold_cents: 39900, value: 4000, valid_to: minutes(60 * 24 * 10), remaining_ratio: 0.62, claimed: 0, per_user_limit: 1, total: 50000, used: 8120, valid_from: daysAgo(3), status: 'active' },
  { id: 'ct-p2', issuer: 'platform', kind: 'full_reduction', title: '新客满 99 减 15', threshold_cents: 9900, value: 1500, valid_to: minutes(60 * 24 * 30), remaining_ratio: 0.81, claimed: 0, per_user_limit: 1, total: 100000, used: 12034, valid_from: daysAgo(10), status: 'active' },
  { id: 'ct-s1', issuer: 'shop', shop_id: 's-roamix', shop_name: 'Roamix 官方旗舰店', kind: 'full_reduction', title: '满 299 减 30', threshold_cents: 29900, value: 3000, valid_to: minutes(60 * 24 * 7), remaining_ratio: 0.44, claimed: 0, per_user_limit: 2, total: 5000, used: 1630, valid_from: daysAgo(5), status: 'active' },
  { id: 'ct-s2', issuer: 'shop', shop_id: 's-sonic', shop_name: '声电研究所', kind: 'discount', title: '数码 95 折', threshold_cents: 19900, value: 95, valid_to: minutes(60 * 24 * 5), remaining_ratio: 0.3, claimed: 0, per_user_limit: 1, total: 2000, used: 902, valid_from: daysAgo(2), status: 'active' },
  { id: 'ct-s3', issuer: 'shop', shop_id: 's-summit', shop_name: '山野制造', kind: 'full_reduction', title: '满 499 减 60', threshold_cents: 49900, value: 6000, valid_to: minutes(60 * 24 * 14), remaining_ratio: 0.71, claimed: 0, per_user_limit: 1, total: 3000, used: 410, valid_from: daysAgo(1), status: 'active' },
  { id: 'ct-s4', issuer: 'shop', shop_id: 's-voyage', shop_name: '远行社', kind: 'full_reduction', title: '满 199 减 20', threshold_cents: 19900, value: 2000, valid_to: minutes(60 * 24 * 9), remaining_ratio: 0.55, claimed: 0, per_user_limit: 1, total: 4000, used: 700, valid_from: daysAgo(4), status: 'active' },
  { id: 'ct-s5', issuer: 'shop', shop_id: 's-clay', shop_name: '陶与木', kind: 'full_reduction', title: '满 159 减 15', threshold_cents: 15900, value: 1500, valid_to: minutes(60 * 24 * 12), remaining_ratio: 0.9, claimed: 0, per_user_limit: 1, total: 1000, used: 33, valid_from: daysAgo(1), status: 'active' },
]

export interface UserCouponRow {
  id: string
  template_id: string
  status: 'unused' | 'locked' | 'used' | 'expired'
  expires_at: string
  lock_trade_no?: string
}
export const userCoupons: UserCouponRow[] = [
  { id: 'uc-1', template_id: 'ct-p2', status: 'unused', expires_at: minutes(60 * 24 * 20) },
  { id: 'uc-2', template_id: 'ct-s1', status: 'unused', expires_at: minutes(60 * 24 * 6) },
  { id: 'uc-3', template_id: 'ct-p1', status: 'used', expires_at: minutes(60 * 24 * 6) },
  { id: 'uc-4', template_id: 'ct-s4', status: 'expired', expires_at: daysAgo(3) },
]

export function template(id: string) {
  const found = couponTemplates.find((t) => t.id === id)
  if (!found) throw new Fail(404, 'NOT_FOUND', '优惠券不存在')
  return found
}

export function claimCoupon(templateId: string) {
  const t = template(templateId)
  if (t.status !== 'active') throw new Fail(422, 'COUPON_NOT_STARTED', '这张券还没开始发放')
  const mine = userCoupons.filter((c) => c.template_id === templateId).length
  if (mine >= t.per_user_limit) throw new Fail(422, 'COUPON_LIMIT_REACHED', '已经领过这张券了')
  if (t.remaining_ratio <= 0) throw new Fail(422, 'COUPON_EXHAUSTED', '券已经被领完了')
  const row: UserCouponRow = { id: nextId('UC'), template_id: templateId, status: 'unused', expires_at: t.valid_to }
  userCoupons.push(row)
  t.remaining_ratio = Math.max(0, t.remaining_ratio - 0.0001)
  return row
}

export function couponDiscount(t: CouponTemplate, amount: Cents) {
  if (amount < t.threshold_cents) return 0
  return t.kind === 'full_reduction' ? t.value : Math.round((amount * (100 - t.value)) / 100)
}

export function claimedCount(templateId: string) {
  return userCoupons.filter((c) => c.template_id === templateId).length
}

/* ---------------- 结算与试算 ---------------- */

export interface QuoteItem {
  sku_id: string
  quantity: number
}

function shippingFor(itemsCents: Cents) {
  return itemsCents >= 9900 ? 0 : 800
}

function lineFor(item: QuoteItem) {
  const found = sku(item.sku_id)
  if (!found || found.product.status !== 'on_sale') throw new Fail(422, 'ITEM_UNAVAILABLE', '有商品已下架', { sku_ids: [item.sku_id] })
  return { ...found, quantity: item.quantity }
}

/** 试算时假设已领取的券以此前缀标记，只用于助手估算“领券后”的价格，不会进入真实结算。 */
export const CLAIM_PREFIX = 'claim:'

export function claimable(t: (typeof couponTemplates)[number]) {
  return t.status === 'active' && t.remaining_ratio > 0 && claimedCount(t.id) < t.per_user_limit
}

/**
 * 价格试算：店铺券（每店最优）→ 平台券（枚举最优）→ 运费；优惠按金额比例分摊到行，尾差记最后一行。
 */
export function quote(items: QuoteItem[], choice: { shop?: Record<string, string | null>; platform?: string | null } = {}, assumeClaimed: string[] = []) {
  const lines = items.map(lineFor)
  const byShop = new Map<string, typeof lines>()
  for (const line of lines) byShop.set(line.product.shop_id, [...(byShop.get(line.product.shop_id) ?? []), line])

  const usable = [
    ...userCoupons.filter((c) => c.status === 'unused').map((c) => ({ coupon: { id: c.id }, template: template(c.template_id) })),
    ...assumeClaimed.map((id) => ({ coupon: { id: `${CLAIM_PREFIX}${id}` }, template: template(id) })),
  ]
  const shops = [...byShop.entries()].map(([shopId, shopLines]) => {
    const items_cents = shopLines.reduce((sum, l) => sum + l.sku.price_cents * l.quantity, 0)
    const candidates = usable
      .filter((u) => u.template.issuer === 'shop' && u.template.shop_id === shopId)
      .map((u) => {
        const discount = couponDiscount(u.template, items_cents)
        return { id: u.coupon.id, title: u.template.title, discount_cents: discount, applicable: discount > 0, reason: discount > 0 ? undefined : `还差 ${((u.template.threshold_cents - items_cents) / 100).toFixed(2)} 元可用` }
      })
    const requested = choice.shop?.[shopId]
    const best = candidates.filter((c) => c.applicable).sort((a, b) => b.discount_cents - a.discount_cents)[0]
    const selected = requested === null ? undefined : candidates.find((c) => c.id === requested && c.applicable) ?? best
    const shopDiscount = selected?.discount_cents ?? 0
    return { shopId, lines: shopLines, items_cents, candidates, selected, shopDiscount, shipping: shippingFor(items_cents) }
  })

  const afterShop = shops.reduce((sum, s) => sum + s.items_cents - s.shopDiscount, 0)
  const platformCandidates = usable
    .filter((u) => u.template.issuer === 'platform')
    .map((u) => {
      const discount = couponDiscount(u.template, afterShop)
      return { id: u.coupon.id, title: u.template.title, discount_cents: discount, applicable: discount > 0, reason: discount > 0 ? undefined : `还差 ${((u.template.threshold_cents - afterShop) / 100).toFixed(2)} 元可用` }
    })
  const bestPlatform = platformCandidates.filter((c) => c.applicable).sort((a, b) => b.discount_cents - a.discount_cents)[0]
  const platform = choice.platform === null ? undefined : platformCandidates.find((c) => c.id === choice.platform && c.applicable) ?? bestPlatform
  const platformDiscount = platform?.discount_cents ?? 0

  const price: PriceBreakdown = {
    items_cents: shops.reduce((s, x) => s + x.items_cents, 0),
    shop_discount_cents: shops.reduce((s, x) => s + x.shopDiscount, 0),
    platform_discount_cents: platformDiscount,
    shipping_cents: shops.reduce((s, x) => s + x.shipping, 0),
    payable_cents: 0,
  }
  price.payable_cents = price.items_cents - price.shop_discount_cents - price.platform_discount_cents + price.shipping_cents

  const totalAfterShop = Math.max(1, afterShop)
  let platformLeft = platformDiscount
  const checkoutShops = shops.map((s, si) => {
    const shopPlatformShare = si === shops.length - 1 ? platformLeft : Math.round((platformDiscount * (s.items_cents - s.shopDiscount)) / totalAfterShop)
    platformLeft -= shopPlatformShare
    const shopTotalDiscount = s.shopDiscount + shopPlatformShare
    let left = shopTotalDiscount
    const lines = s.lines.map((l, li) => {
      const amount = l.sku.price_cents * l.quantity
      const share = li === s.lines.length - 1 ? left : Math.round((shopTotalDiscount * amount) / Math.max(1, s.items_cents))
      left -= share
      return { sku_id: l.sku.id, title: l.product.title, image: l.product.image, spec_label: specLabel(l.sku.spec), price_cents: l.sku.price_cents, quantity: l.quantity, discount_cents: share }
    })
    return {
      shop: shopBrief(s.shopId),
      lines,
      shipping_cents: s.shipping,
      coupons: s.candidates,
      selected_coupon_id: s.selected?.id,
      subtotal_cents: s.items_cents - shopTotalDiscount + s.shipping,
      platform_share_cents: shopPlatformShare,
    }
  })
  return { shops: checkoutShops, platform_coupons: platformCandidates, selected_platform_coupon_id: platform?.id, price }
}

export const checkoutSessions = new Map<string, CheckoutSession & { items: QuoteItem[]; remarks: Record<string, string> }>()

export function createCheckout(items: QuoteItem[], source: CheckoutSession['source'], addressId?: string) {
  if (items.length === 0) throw new Fail(422, 'CART_EMPTY', '还没有选择要结算的商品')
  const id = nextId('CK')
  const address = addresses.find((a) => a.id === addressId) ?? addresses.find((a) => a.is_default)
  const q = quote(items)
  const warnings = items.flatMap((i) => {
    const found = sku(i.sku_id)!
    if (found.sku.stock.available < i.quantity) return [`「${found.product.title}」库存仅剩 ${found.sku.stock.available} 件`]
    return found.sku.stock.available <= 10 ? [`「${found.product.title}」库存紧张，尽快下单`] : []
  })
  const session = { id, version: nextId('V'), expires_at: minutes(15), address, ...q, warnings, source, items, remarks: {} }
  checkoutSessions.set(id, session)
  return session
}

export function getCheckout(id: string) {
  const session = checkoutSessions.get(id)
  if (!session) throw new Fail(404, 'NOT_FOUND', '结算信息不存在')
  if (new Date(session.expires_at).getTime() < Date.now()) throw new Fail(422, 'CHECKOUT_EXPIRED', '结算信息已过期，请重新结算')
  return session
}

/* ---------------- 订单 ---------------- */

export interface OrderLineRow {
  id: string
  sku_id: string
  product_id: string
  title: string
  image: string
  spec_label: string
  price_cents: Cents
  quantity: number
  pay_cents: Cents
  refunded_cents: Cents
  reviewed: boolean
}

export interface OrderRow {
  order_no: string
  trade_no: string
  buyer_id: string
  shop_id: string
  status: OrderStatus
  lines: OrderLineRow[]
  items_cents: Cents
  discount_cents: Cents
  platform_subsidy_cents: Cents
  shipping_cents: Cents
  pay_cents: Cents
  commission_cents: Cents
  address: Address
  remark?: string
  created_at: string
  pay_deadline: string
  paid_at?: string
  shipped_at?: string
  completed_at?: string
  closed_at?: string
  close_reason?: string
  auto_confirm_at?: string
  shipment?: { carrier: string; waybill_no: string; events: TrackingEvent[] }
  timeline: { status: OrderStatus; time: string }[]
  deleted: boolean
  stock_source: 'normal' | 'flash'
}

export interface TradeRow {
  trade_no: string
  buyer_id: string
  status: 'pending_payment' | 'paid' | 'closed'
  pay_cents: Cents
  pay_deadline: string
  idempotency_key?: string
  order_nos: string[]
  coupon_ids: string[]
  created_at: string
}

export const trades: TradeRow[] = []
export const orders: OrderRow[] = []
export const tradeByIdempotency = new Map<string, string>()

export function order(orderNo: string) {
  const found = orders.find((o) => o.order_no === orderNo)
  if (!found) throw new Fail(404, 'NOT_FOUND', '订单不存在')
  return found
}

export function trade(tradeNo: string) {
  const found = trades.find((t) => t.trade_no === tradeNo)
  if (!found) throw new Fail(404, 'NOT_FOUND', '交易不存在')
  return found
}

function reserve(skuRow: SkuRow, quantity: number) {
  skuRow.stock.available -= quantity
  skuRow.stock.reserved += quantity
  ledger.push({ id: nextId('LG'), sku_id: skuRow.id, time: now(), biz_type: 'order_reserve', biz_no: '', delta_available: -quantity, delta_reserved: quantity, operator: '系统', reason: '下单预占' })
}

/** 下单：校验会话 → 预占库存（全部成功或全部失败）→ 锁券 → 写交易单与店铺单。 */
export function placeOrder(sessionId: string, version: string, idempotencyKey: string, source: OrderRow['stock_source'] = 'normal', payMinutes = 30) {
  const existing = tradeByIdempotency.get(idempotencyKey)
  if (existing) return trade(existing)
  const session = getCheckout(sessionId)
  if (session.version !== version) throw new Fail(412, 'VERSION_MISMATCH', '结算信息已更新，请确认后再提交')
  if (!session.address) throw new Fail(422, 'ADDRESS_REQUIRED', '请先选择收货地址')

  const fresh = quote(session.items, { shop: Object.fromEntries(session.shops.map((s) => [s.shop.id, s.selected_coupon_id ?? null])), platform: session.selected_platform_coupon_id ?? null })
  if (fresh.price.payable_cents !== session.price.payable_cents) {
    throw new Fail(422, 'PRICE_CHANGED', '价格有变化，请确认新的金额', { before_cents: session.price.payable_cents, after_cents: fresh.price.payable_cents })
  }
  const shortage = session.items.filter((i) => sku(i.sku_id)!.sku.stock.available < i.quantity)
  if (shortage.length > 0) throw new Fail(422, 'INVENTORY_INSUFFICIENT', '部分商品库存不足', { sku_ids: shortage.map((s) => s.sku_id) })

  const tradeNo = orderNo('T')
  const couponIds = [...session.shops.map((s) => s.selected_coupon_id), session.selected_platform_coupon_id].filter((x): x is string => Boolean(x))
  for (const id of couponIds) {
    const coupon = userCoupons.find((c) => c.id === id)!
    if (coupon.status !== 'unused') throw new Fail(422, 'COUPON_UNAVAILABLE', '优惠券已被使用')
  }
  for (const item of session.items) reserve(sku(item.sku_id)!.sku, item.quantity)
  for (const id of couponIds) Object.assign(userCoupons.find((c) => c.id === id)!, { status: 'locked', lock_trade_no: tradeNo })

  const created = now()
  const deadline = minutes(payMinutes)
  const orderNos: string[] = []
  for (const s of fresh.shops) {
    const no = orderNo('O')
    orderNos.push(no)
    const items_cents = s.lines.reduce((sum, l) => sum + l.price_cents * l.quantity, 0)
    const discount = s.lines.reduce((sum, l) => sum + l.discount_cents, 0)
    orders.push({
      order_no: no,
      trade_no: tradeNo,
      buyer_id: BUYER_ID,
      shop_id: s.shop.id,
      status: 'pending_payment',
      lines: s.lines.map((l) => {
        const found = sku(l.sku_id)!
        return { id: nextId('OL'), sku_id: l.sku_id, product_id: found.product.id, title: l.title, image: l.image, spec_label: l.spec_label, price_cents: l.price_cents, quantity: l.quantity, pay_cents: l.price_cents * l.quantity - l.discount_cents, refunded_cents: 0, reviewed: false }
      }),
      items_cents,
      discount_cents: discount,
      platform_subsidy_cents: s.platform_share_cents,
      shipping_cents: s.shipping_cents,
      pay_cents: s.subtotal_cents,
      commission_cents: Math.round((items_cents - discount) * 0.05),
      address: session.address,
      remark: session.remarks[s.shop.id],
      created_at: created,
      pay_deadline: deadline,
      timeline: [{ status: 'pending_payment', time: created }],
      deleted: false,
      stock_source: source,
    })
  }
  const row: TradeRow = { trade_no: tradeNo, buyer_id: BUYER_ID, status: 'pending_payment', pay_cents: fresh.price.payable_cents, pay_deadline: deadline, idempotency_key: idempotencyKey, order_nos: orderNos, coupon_ids: couponIds, created_at: created }
  trades.push(row)
  tradeByIdempotency.set(idempotencyKey, tradeNo)
  checkoutSessions.delete(sessionId)
  if (session.source === 'cart') {
    for (const item of session.items) {
      const index = cart.findIndex((c) => c.sku_id === item.sku_id)
      if (index >= 0) cart.splice(index, 1)
    }
  }
  return row
}

function moveOrder(o: OrderRow, from: OrderStatus[], to: OrderStatus) {
  if (!from.includes(o.status)) throw new Fail(409, 'CONFLICT', '订单状态已变化，请刷新', { current_status: o.status })
  o.status = to
  o.timeline.push({ status: to, time: now() })
}

/** 关单（超时或取消）：交易单下全部店铺单关闭，释放库存与券。 */
export function closeTrade(tradeNo: string, reason: string) {
  const t = trade(tradeNo)
  if (t.status !== 'pending_payment') throw new Fail(409, 'CONFLICT', '交易已支付或已关闭', { current_status: t.status })
  t.status = 'closed'
  for (const no of t.order_nos) {
    const o = order(no)
    moveOrder(o, ['pending_payment'], 'closed')
    o.closed_at = now()
    o.close_reason = reason
    for (const line of o.lines) {
      const found = sku(line.sku_id)!.sku
      found.stock.available += line.quantity
      found.stock.reserved -= line.quantity
    }
  }
  for (const id of t.coupon_ids) Object.assign(userCoupons.find((c) => c.id === id)!, { status: 'unused', lock_trade_no: undefined })
}

export function sweepExpired() {
  for (const t of trades) if (t.status === 'pending_payment' && new Date(t.pay_deadline).getTime() < Date.now()) closeTrade(t.trade_no, '超时未支付')
}

/* ---------------- 支付 ---------------- */

export const payments = new Map<string, { payment_no: string; trade_no: string; status: PaymentStatus; channel: string; created_at: string }>()

export function startPayment(tradeNo: string, channel: string) {
  sweepExpired()
  const t = trade(tradeNo)
  if (t.status === 'closed') throw new Fail(422, 'TRADE_CLOSED', '订单已关闭，无法支付')
  if (t.status === 'paid') throw new Fail(422, 'TRADE_ALREADY_PAID', '订单已经支付过了')
  const active = [...payments.values()].find((p) => p.trade_no === tradeNo && p.status === 'paying')
  if (active) return active
  const payment = { payment_no: orderNo('P'), trade_no: tradeNo, status: 'paying' as PaymentStatus, channel, created_at: now() }
  payments.set(payment.payment_no, payment)
  return payment
}

/** 支付回调：支付中 → 成功；交易单与店铺单进入已支付，库存确认，券核销，商家收到新订单通知。 */
export function paymentSucceeded(paymentNo: string) {
  const p = payments.get(paymentNo)
  if (!p) throw new Fail(404, 'NOT_FOUND', '支付单不存在')
  if (p.status === 'succeeded') return p
  const t = trade(p.trade_no)
  if (t.status === 'closed') {
    p.status = 'closed'
    pushMessage('trade', '订单关闭后到账，已原路退回', `交易 ${t.trade_no} 在关闭后收到付款，款项已原路退回。`)
    return p
  }
  p.status = 'succeeded'
  t.status = 'paid'
  for (const no of t.order_nos) {
    const o = order(no)
    moveOrder(o, ['pending_payment'], 'paid')
    o.paid_at = now()
    for (const line of o.lines) {
      const found = sku(line.sku_id)!
      found.sku.stock.reserved -= line.quantity
      found.sku.stock.sold += line.quantity
      found.product.sales += line.quantity
    }
    shopEvents.push({ shop_id: o.shop_id, type: 'new_order', ref: o.order_no, time: now() })
  }
  for (const id of t.coupon_ids) Object.assign(userCoupons.find((c) => c.id === id)!, { status: 'used' })
  pushMessage('trade', '支付成功', `订单已支付 ¥${(t.pay_cents / 100).toFixed(2)}，商家会尽快发货。`, `/orders/${t.order_nos[0]}`)
  return p
}

/* ---------------- 发货、物流与确认 ---------------- */

const CARRIERS = ['顺丰速运', '中通快递', '京东物流', '圆通速递']

export function shipOrder(orderNo: string, carrier: string, waybill: string) {
  const o = order(orderNo)
  if (aftersales.some((a) => a.order_no === orderNo && a.type === 'refund_only' && ACTIVE_AS.includes(a.status))) {
    throw new Fail(422, 'AFTERSALE_IN_PROGRESS', '买家正在申请仅退款，请先处理售后')
  }
  moveOrder(o, ['paid'], 'shipped')
  o.shipped_at = now()
  o.auto_confirm_at = minutes(60 * 24 * 10)
  o.shipment = { carrier, waybill_no: waybill, events: [{ time: now(), status: '已揽收', description: `${carrier} 已揽收，正在发往转运中心` }] }
  pushMessage('trade', '你的包裹已发出', `${shop(o.shop_id).name} 已通过 ${carrier} 发货，运单号 ${waybill}。`, `/orders/${o.order_no}`)
}

export function confirmReceipt(orderNo: string) {
  const o = order(orderNo)
  moveOrder(o, ['shipped'], 'completed')
  o.completed_at = now()
  o.shipment?.events.unshift({ time: now(), status: '已签收', description: '买家已确认收货' })
  settleOrder(o)
}

/* ---------------- 售后 ---------------- */

export const ACTIVE_AS: AftersaleStatus[] = ['requested', 'approved', 'returning', 'returned', 'refunding', 'escalated']

export interface AftersaleRow {
  as_no: string
  order_no: string
  line_id: string
  shop_id: string
  type: AftersaleType
  status: AftersaleStatus
  reason: string
  description?: string
  quantity: number
  amount_cents: Cents
  created_at: string
  deadline_at?: string
  return_address?: string
  return_waybill?: string
  return_restock?: boolean
  merchant_claim?: string
  ruling?: string
  logs: { time: string; actor: 'buyer' | 'merchant' | 'platform' | 'system'; action: string; note?: string }[]
}

export const aftersales: AftersaleRow[] = []

export function aftersale(asNo: string) {
  const found = aftersales.find((a) => a.as_no === asNo)
  if (!found) throw new Fail(404, 'NOT_FOUND', '售后单不存在')
  return found
}

export function lineOf(lineId: string) {
  for (const o of orders) {
    const line = o.lines.find((l) => l.id === lineId)
    if (line) return { order: o, line }
  }
  throw new Fail(404, 'NOT_FOUND', '订单商品不存在')
}

export const AFTERSALE_REASONS = ['不想要了', '商品与描述不符', '质量问题', '少件或漏发', '收到时已损坏', '尺码或规格不合适', '物流太慢']

export function eligibility(lineId: string) {
  const { order: o, line } = lineOf(lineId)
  const max = line.pay_cents - line.refunded_cents
  const types: AftersaleType[] = o.status === 'paid' ? ['refund_only'] : o.status === 'shipped' || o.status === 'completed' ? ['refund_only', 'return_refund'] : []
  const received = aftersales.filter((a) => a.line_id === lineId && a.return_restock !== undefined).reduce((sum, a) => sum + a.quantity, 0)
  const remaining = line.quantity - received
  return { order_item_id: lineId, types: max > 0 ? types.filter((t) => t !== 'return_refund' || remaining > 0) : [], max_quantity: remaining, max_amount_cents: max, deadline: new Date(new Date(o.completed_at ?? o.created_at).getTime() + 15 * 86400_000).toISOString(), reasons: AFTERSALE_REASONS }
}

export function createAftersale(input: { order_item_id: string; type: AftersaleType; reason: string; quantity: number; amount_cents: number; description?: string }) {
  const e = eligibility(input.order_item_id)
  if (!e.types.includes(input.type)) throw new Fail(422, 'AFTERSALE_NOT_ALLOWED', '当前订单状态不支持这种售后')
  if (input.amount_cents <= 0 || input.amount_cents > e.max_amount_cents) throw new Fail(422, 'AMOUNT_EXCEEDED', `退款金额最多 ¥${(e.max_amount_cents / 100).toFixed(2)}`)
  const { order: o, line } = lineOf(input.order_item_id)
  const quantityLimit = input.type === 'return_refund' ? e.max_quantity : line.quantity
  if (input.quantity > quantityLimit) throw new Fail(422, 'QUANTITY_EXCEEDED', `最多可退 ${quantityLimit} 件`)
  if (aftersales.some((a) => a.line_id === input.order_item_id && ACTIVE_AS.includes(a.status))) throw new Fail(409, 'AFTERSALE_EXISTS', '这件商品已有进行中的售后')
  const row: AftersaleRow = {
    as_no: orderNo('R'),
    order_no: o.order_no,
    line_id: input.order_item_id,
    shop_id: o.shop_id,
    type: input.type,
    status: 'requested',
    reason: input.reason,
    description: input.description,
    quantity: input.quantity,
    amount_cents: input.amount_cents,
    created_at: now(),
    deadline_at: minutes(60 * 48),
    logs: [{ time: now(), actor: 'buyer', action: `申请${input.type === 'refund_only' ? '仅退款' : '退货退款'}`, note: `${input.reason}${input.description ? '：' + input.description : ''}` }],
  }
  aftersales.push(row)
  shopEvents.push({ shop_id: o.shop_id, type: 'new_aftersale', ref: row.as_no, time: now() })
  return row
}

function moveAftersale(a: AftersaleRow, from: AftersaleStatus[], to: AftersaleStatus, actor: AftersaleRow['logs'][number]['actor'], action: string, note?: string) {
  if (!from.includes(a.status)) throw new Fail(409, 'CONFLICT', '售后状态已变化，请刷新', { current_status: a.status })
  a.status = to
  a.logs.push({ time: now(), actor, action, note })
}

/** 退款 Saga 的模拟：冻结结算 → 通道退款 → 券与库存 → 完成。这里同步完成并记录步骤。 */
export function refund(a: AftersaleRow, actor: AftersaleRow['logs'][number]['actor'], restock = false) {
  moveAftersale(a, ['approved', 'returned', 'requested', 'escalated'], 'refunding', actor, '开始退款')
  const { line, order: o } = lineOf(a.line_id)
  line.refunded_cents += a.amount_cents
  if (restock && a.type === 'return_refund') {
    const found = sku(line.sku_id)!.sku
    found.stock.available += a.quantity
  }
  ledgerEntries.push({ id: nextId('JE'), time: now(), type: 'refund', biz_no: a.as_no, amount_cents: -a.amount_cents, balance_after_cents: 0, account: o.status === 'completed' ? 'pending' : 'pending', description: `售后退款 ${a.as_no}`, shop_id: o.shop_id })
  moveAftersale(a, ['refunding'], 'refunded', 'system', '退款成功', `¥${(a.amount_cents / 100).toFixed(2)} 已原路退回`)
  pushMessage('aftersale', '退款已到账', `售后单 ${a.as_no} 的 ¥${(a.amount_cents / 100).toFixed(2)} 已原路退回。`, `/aftersale/${a.as_no}`)
}

export const aftersaleOps = {
  cancel(a: AftersaleRow) {
    moveAftersale(a, ['requested', 'approved', 'returning'], 'cancelled', 'buyer', '买家撤销申请')
  },
  approve(a: AftersaleRow, returnAddress?: string) {
    if (a.type === 'refund_only') {
      moveAftersale(a, ['requested'], 'approved', 'merchant', '商家同意退款')
      refund(a, 'merchant')
    } else {
      moveAftersale(a, ['requested'], 'returning', 'merchant', '商家同意退货', returnAddress)
      a.return_address = returnAddress
      a.deadline_at = minutes(60 * 24 * 7)
    }
  },
  reject(a: AftersaleRow, reason: string) {
    moveAftersale(a, ['requested', 'returned'], 'rejected', 'merchant', '商家拒绝', reason)
    a.merchant_claim = reason
  },
  shipReturn(a: AftersaleRow, waybill: string) {
    moveAftersale(a, ['returning'], 'returned', 'buyer', '买家已寄回', waybill)
    a.return_waybill = waybill
    delete a.deadline_at
  },
  confirmReturn(a: AftersaleRow, restock: boolean) {
    if (a.status !== 'returned') throw new Fail(409, 'CONFLICT', '买家还没寄回商品', { current_status: a.status })
    a.logs.push({ time: now(), actor: 'merchant', action: '确认收到退货' })
    a.return_restock = restock
    refund(a, 'merchant', restock)
  },
  escalate(a: AftersaleRow, note: string) {
    moveAftersale(a, ['rejected'], 'escalated', 'buyer', '申请平台介入', note)
  },
  rule(a: AftersaleRow, decision: 'buyer' | 'merchant', amount?: number) {
    if (a.status !== 'escalated') throw new Fail(409, 'CONFLICT', '售后不在平台介入状态', { current_status: a.status })
    if (decision === 'buyer') {
      a.ruling = `支持买家，退款 ¥${((amount ?? a.amount_cents) / 100).toFixed(2)}`
      a.amount_cents = amount ?? a.amount_cents
      a.logs.push({ time: now(), actor: 'platform', action: '平台裁决：支持买家', note: a.ruling })
      refund(a, 'platform')
    } else {
      a.ruling = '支持商家，售后关闭'
      moveAftersale(a, ['escalated'], 'closed', 'platform', '平台裁决：支持商家')
    }
  },
}

/* ---------------- 评价 ---------------- */

export interface ReviewRow {
  id: string
  product_id: string
  line_id?: string
  rating: number
  content: string
  spec: string
  author: string
  created_at: string
  images: string[]
  reply?: string
  appeal_status?: 'pending' | 'accepted' | 'rejected'
}
export const reviews: ReviewRow[] = []

const REVIEW_TEXT = [
  [5, '做工比预想的好，细节处理很干净，用了两周没有任何问题。'],
  [5, '包装很用心，拆开就能用。颜色和图片一致，很满意。'],
  [4, '整体不错，就是比想象中稍微重一点，出差带着还可以接受。'],
  [5, '第二次回购了，送给朋友也很体面。'],
  [3, '能用，但是说明书写得比较简单，摸索了一会儿才会用。'],
  [5, '性价比很高，这个价位挑不出毛病。'],
  [2, '收到时外盒有压痕，东西本身没问题，客服处理得挺快。'],
  [4, '质感很好，希望以后能出更多颜色。'],
] as const
const AUTHORS = ['阿杰', '一只鹿', '小满', 'Momo', '晚风', '陈先生', '叶子', '路过的猫', 'K', '周末去爬山']

for (const [pi, p] of products.entries()) {
  for (let i = 0; i < 6; i++) {
    const [rating, content] = REVIEW_TEXT[(pi + i) % REVIEW_TEXT.length]
    const s = p.skus[(pi + i) % p.skus.length]
    reviews.push({ id: `rv-${p.id}-${i}`, product_id: p.id, rating, content, spec: specLabel(s.spec), author: AUTHORS[(pi * 3 + i) % AUTHORS.length], created_at: daysAgo(i * 3 + (pi % 5), i), images: [], reply: i === 0 ? '感谢支持，我们会继续把细节做好。' : undefined })
  }
}

/* ---------------- 消息与通知 ---------------- */

export const messages: Message[] = []
export function pushMessage(type: MessageType, title: string, body: string, link?: string) {
  messages.unshift({ id: nextId('M'), type, title, body, link, created_at: now(), read: false })
}

/** 商家端事件（新订单、新售后），由商家通知流读取。 */
export const shopEvents: { shop_id: string; type: 'new_order' | 'new_aftersale'; ref: string; time: string }[] = []

/* ---------------- 资金 ---------------- */

export interface LedgerEntryRow {
  id: string
  time: string
  type: 'order_settle' | 'commission' | 'refund' | 'settlement' | 'withdraw' | 'withdraw_return' | 'subsidy'
  biz_no: string
  amount_cents: Cents
  balance_after_cents: Cents
  account: 'pending' | 'available' | 'frozen'
  description: string
  shop_id: string
}
export const ledgerEntries: LedgerEntryRow[] = []

export const merchantAccounts = new Map<string, { pending: Cents; available: Cents; frozen: Cents }>()
for (const s of shops) merchantAccounts.set(s.id, { pending: 0, available: 0, frozen: 0 })

function settleOrder(o: OrderRow) {
  const account = merchantAccounts.get(o.shop_id)!
  const income = o.pay_cents + o.platform_subsidy_cents
  account.pending += income - o.commission_cents
  ledgerEntries.push({ id: nextId('JE'), time: now(), type: 'order_settle', biz_no: o.order_no, amount_cents: income, balance_after_cents: account.pending + o.commission_cents, account: 'pending', description: '订单完成入账', shop_id: o.shop_id })
  ledgerEntries.push({ id: nextId('JE'), time: now(), type: 'commission', biz_no: o.order_no, amount_cents: -o.commission_cents, balance_after_cents: account.pending, account: 'pending', description: '平台佣金 5%', shop_id: o.shop_id })
}

/** 库存流水（商家库存页使用）。 */
export const ledger: { id: string; sku_id: string; time: string; biz_type: 'order_reserve' | 'order_release' | 'order_confirm' | 'adjust' | 'flash_allocate' | 'aftersale_return'; biz_no: string; delta_available: number; delta_reserved: number; operator: string; reason?: string }[] = []

/* ---------------- 秒杀 ---------------- */

export interface FlashItemRow {
  activity_sku_id: string
  sku_id: string
  flash_price_cents: Cents
  total: number
  remaining: number
  per_user_limit: number
}
export interface FlashSessionRow {
  id: string
  title: string
  starts_at: string
  ends_at: string
  items: FlashItemRow[]
}

function flashItems(ids: string[], discount: number, total: number): FlashItemRow[] {
  return ids.map((productId, index) => {
    const p = product(productId)!
    const cheapest = p.skus.reduce((a, b) => (a.price_cents <= b.price_cents ? a : b))
    return { activity_sku_id: `fa-${cheapest.id}`, sku_id: cheapest.id, flash_price_cents: Math.round((cheapest.price_cents * discount) / 100) * 100 - 100, total, remaining: Math.max(0, total - [37, 12, 58, 4, 21, 0][index % 6]), per_user_limit: 1 }
  })
}

const top = products.filter((p) => minPrice(p) >= 9900 && p.skus.some((s) => s.stock.available > 0))
export const flashSessions: FlashSessionRow[] = [
  { id: 'fs-now', title: '正在疯抢', starts_at: minutes(-50), ends_at: minutes(70), items: flashItems(top.slice(0, 6).map((p) => p.id), 0.7, 60) },
  { id: 'fs-next', title: '即将开始', starts_at: minutes(70), ends_at: minutes(190), items: flashItems(top.slice(6, 12).map((p) => p.id), 0.65, 50).map((i) => ({ ...i, remaining: i.total })) },
]

export interface ReservationRow {
  reservation_id: string
  activity_sku_id: string
  status: 'queued' | 'created' | 'failed'
  trade_no?: string
  reason?: string
  created_at: number
  address_id: string
}
export const flashTokens = new Map<string, { activity_sku_id: string; expires: number; address_id: string }>()
export const reservations = new Map<string, ReservationRow>()
export const flashBought = new Map<string, number>()

/* ---------------- 演示数据 ---------------- */

function seedOrder(items: QuoteItem[], status: OrderStatus, ageDays: number) {
  const session = createCheckout(items, 'buy_now')
  const t = placeOrder(session.id, session.version, nextId('SEED'))
  for (const no of t.order_nos) {
    const o = order(no)
    const created = daysAgo(ageDays, 3)
    o.created_at = created
    o.timeline = [{ status: 'pending_payment', time: created }]
  }
  t.created_at = daysAgo(ageDays, 3)
  if (status === 'pending_payment') return t
  if (status === 'closed') {
    closeTrade(t.trade_no, '超时未支付')
    return t
  }
  const p = startPayment(t.trade_no, 'mockpay_wallet')
  paymentSucceeded(p.payment_no)
  for (const no of t.order_nos) {
    const o = order(no)
    o.paid_at = daysAgo(ageDays, 2)
    o.timeline[o.timeline.length - 1].time = o.paid_at
  }
  if (status === 'paid') return t
  for (const no of t.order_nos) {
    const o = order(no)
    const carrier = CARRIERS[seq % CARRIERS.length]
    shipOrder(no, carrier, `SF${String(1300000000 + seq * 7919).slice(0, 12)}`)
    o.shipped_at = daysAgo(ageDays, -2)
    o.timeline[o.timeline.length - 1].time = o.shipped_at
    o.shipment!.events = [
      { time: daysAgo(ageDays - 2, -5), status: '派送中', description: '快递员正在派送，请保持电话畅通' },
      { time: daysAgo(ageDays - 1, 6), status: '运输中', description: '已到达【上海徐汇转运中心】' },
      { time: daysAgo(ageDays - 1, 14), status: '运输中', description: '已离开【杭州转运中心】，发往上海' },
      { time: daysAgo(ageDays, -2), status: '已揽收', description: `${carrier} 已揽收` },
    ]
    if (status === 'completed') confirmReceipt(no)
  }
  return t
}

const firstSku = (productId: string, index = 0) => product(productId)!.skus.filter((s) => s.stock.available > 0)[index]?.id ?? product(productId)!.skus[0].id

seedOrder([{ sku_id: firstSku('P1004'), quantity: 1 }], 'completed', 18)
seedOrder([{ sku_id: firstSku('R10'), quantity: 2 }, { sku_id: firstSku('P1036'), quantity: 1 }], 'completed', 11)
seedOrder([{ sku_id: firstSku('P1002'), quantity: 1 }], 'shipped', 3)
/** 一单物流停在转运中心 2 天多：订单页的助手提示会提醒买家。 */
const stuck = order(seedOrder([{ sku_id: firstSku('R03'), quantity: 1 }], 'shipped', 5).order_nos[0])
stuck.shipment!.events = stuck.shipment!.events.slice(1).map((e, i) => (i === 0 ? { ...e, time: daysAgo(2, 6) } : e))
seedOrder([{ sku_id: firstSku('R05'), quantity: 1 }, { sku_id: firstSku('P1043'), quantity: 1 }], 'paid', 1)
seedOrder([{ sku_id: firstSku('P1045'), quantity: 1 }], 'closed', 6)
seedOrder([{ sku_id: firstSku('R16'), quantity: 1 }], 'pending_payment', 0)

const doneOrder = orders.find((o) => o.status === 'completed')!
const seededAs = createAftersale({ order_item_id: doneOrder.lines[0].id, type: 'return_refund', reason: '质量问题', quantity: 1, amount_cents: doneOrder.lines[0].pay_cents, description: '左耳偶尔断连' })
aftersaleOps.approve(seededAs, '上海市 闵行区 申长路 988 号 Roamix 售后中心')

seedCart(firstSku('R06'), 1, 2000)
seedCart(firstSku('P1005'), 2)
seedCart(firstSku('P1031'), 1)
seedCart(firstSku('R14'), 1)
cart.push({ sku_id: product('R11')!.skus[0].id, quantity: 1, selected: false, price_at_add: product('R11')!.skus[0].price_cents, added_at: daysAgo(9) })

messages.length = 0
pushMessage('promotion', '周末专场：户外装备满 499 减 60', '山野制造店铺券限量发放，先到先得。', '/shop/s-summit')
pushMessage('assistant', '你关注的降噪耳机降价了', 'Roamix 降噪蓝牙耳机到手价降到 ¥579，低于你设定的 ¥600。', '/p/R06')
pushMessage('trade', '你的包裹正在派送', '远行社 的包裹正在派送中，请保持电话畅通。', `/orders/${orders.find((o) => o.status === 'shipped')!.order_no}`)
messages[2].read = true

/* ---------------- 跨端共享：入驻、提现、秒杀报名（商家端创建，运营端审核） ---------------- */

export interface ApplicationRow {
  id: string
  status: 'draft' | 'pending_review' | 'approved' | 'rejected'
  version: number
  entity_type: 'company' | 'individual'
  entity_name: string
  credit_code: string
  legal_person: string
  contact_name: string
  contact_phone: string
  shop_name: string
  categories: string[]
  license_images: string[]
  reject_reason?: string
  submitted_at?: string
  risk_flags: string[]
  applicant: string
}

export const applications: ApplicationRow[] = [
  { id: 'app-1', status: 'pending_review', version: 2, entity_type: 'company', entity_name: '杭州山岚户外用品有限公司', credit_code: '91330106MA2H3K7X1Q', legal_person: '许山岚', contact_name: '许山岚', contact_phone: '139****2201', shop_name: '山岚户外', categories: ['c-outdoor', 'c-travel'], license_images: ['license-a'], submitted_at: daysAgo(0, 5), risk_flags: [], applicant: 'm-new-1' },
  { id: 'app-2', status: 'pending_review', version: 1, entity_type: 'individual', entity_name: '周小禾', credit_code: '92310115MA1L8P2C3D', legal_person: '周小禾', contact_name: '周小禾', contact_phone: '186****9031', shop_name: '小禾的陶器', categories: ['c-home'], license_images: ['license-b'], submitted_at: daysAgo(1, 2), risk_flags: ['联系人手机号 30 天内关联 2 个申请'], applicant: 'm-new-2' },
  { id: 'app-3', status: 'rejected', version: 3, entity_type: 'company', entity_name: '深圳迅充科技有限公司', credit_code: '91440300MA5F0Q9W8E', legal_person: '刘迅', contact_name: '陈晨', contact_phone: '135****6610', shop_name: '迅充数码', categories: ['c-digital'], license_images: ['license-c'], submitted_at: daysAgo(4), reject_reason: '营业执照经营范围不含电子产品销售', risk_flags: [], applicant: 'm-new-3' },
]

export function decideApplication(id: string, decision: 'approve' | 'reject', reason?: string) {
  const row = applications.find((a) => a.id === id)
  if (!row) throw new Fail(404, 'NOT_FOUND', '入驻申请不存在')
  if (row.status !== 'pending_review') throw new Fail(409, 'CONFLICT', '申请已被处理', { current_status: row.status })
  row.status = decision === 'approve' ? 'approved' : 'rejected'
  row.reject_reason = decision === 'reject' ? reason : undefined
  row.version += 1
  return row
}

export interface WithdrawalRow {
  id: string
  shop_id: string
  amount_cents: Cents
  bank_masked: string
  status: 'pending_review' | 'approved' | 'paying' | 'paid' | 'rejected'
  created_at: string
  reason?: string
}
export const withdrawals: WithdrawalRow[] = []

/** 提现申请：可提现 → 冻结（条件扣减，余额不足拒绝）。 */
export function requestWithdrawal(shopId: string, amount: Cents) {
  const account = merchantAccounts.get(shopId)!
  if (amount <= 0 || amount > account.available) throw new Fail(422, 'BALANCE_INSUFFICIENT', '可提现余额不足')
  account.available -= amount
  account.frozen += amount
  const row: WithdrawalRow = { id: nextId('WD'), shop_id: shopId, amount_cents: amount, bank_masked: '招商银行 尾号 6612', status: 'pending_review', created_at: now() }
  withdrawals.unshift(row)
  ledgerEntries.push({ id: nextId('JE'), time: now(), type: 'withdraw', biz_no: row.id, amount_cents: -amount, balance_after_cents: account.available, account: 'available', description: '提现申请，资金冻结', shop_id: shopId })
  return row
}

/** 提现审核：通过 → 打款成功（冻结扣除）；驳回 → 冻结退回可提现。 */
export function decideWithdrawal(id: string, decision: 'approve' | 'reject', reason?: string) {
  const row = withdrawals.find((w) => w.id === id)
  if (!row) throw new Fail(404, 'NOT_FOUND', '提现单不存在')
  if (row.status !== 'pending_review') throw new Fail(409, 'CONFLICT', '提现单已被处理', { current_status: row.status })
  const account = merchantAccounts.get(row.shop_id)!
  account.frozen -= row.amount_cents
  if (decision === 'approve') {
    row.status = 'paid'
  } else {
    row.status = 'rejected'
    row.reason = reason
    account.available += row.amount_cents
    ledgerEntries.push({ id: nextId('JE'), time: now(), type: 'withdraw_return', biz_no: row.id, amount_cents: row.amount_cents, balance_after_cents: account.available, account: 'available', description: '提现驳回，资金退回', shop_id: row.shop_id })
  }
  return row
}

/** 结算：把指定店铺的待结算全部转为可提现，返回结算金额。 */
export function settleShop(shopId: string) {
  const account = merchantAccounts.get(shopId)!
  const amount = account.pending
  account.pending = 0
  account.available += amount
  ledgerEntries.push({ id: nextId('JE'), time: now(), type: 'settlement', biz_no: nextId('ST'), amount_cents: amount, balance_after_cents: account.available, account: 'available', description: '结算周期转入可提现', shop_id: shopId })
  return amount
}

export interface FlashRegistrationRow {
  id: string
  session_id: string
  shop_id: string
  sku_id: string
  flash_price_cents: Cents
  quantity: number
  per_user_limit: number
  status: 'pending' | 'approved' | 'rejected'
  reject_reason?: string
  created_at: string
}
export const flashRegistrations: FlashRegistrationRow[] = []

for (const shopId of merchantAccounts.keys()) settleShop(shopId)
merchantAccounts.get('s-roamix')!.available += 1268000
merchantAccounts.get('s-roamix')!.pending += 386500
requestWithdrawal('s-roamix', 500000)
decideWithdrawal(withdrawals[0].id, 'approve')
requestWithdrawal('s-roamix', 200000)
