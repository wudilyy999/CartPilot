/**
 * 买家端专属的内存状态与规则（docs/platform/04）：收藏、足迹、关注、到货提醒、登录与设备、
 * 结算会话修改、秒杀令牌与预约。只新增，不改变 trade.ts / catalog.ts 中已有函数的语义。
 */
import type { Cents, CheckoutSession, FlashSession } from '@cartpilot/contracts'
import { Fail } from '../http'
import { product, sku, specLabel } from './catalog'
import {
  BUYER_ID,
  addresses,
  flashBought,
  flashSessions,
  flashTokens,
  getCheckout,
  nextId,
  now,
  orders,
  quote,
  reservations,
  trade,
  trades,
  type FlashItemRow,
  type FlashSessionRow,
  type QuoteItem,
} from './trade'

const ago = (ms: number) => new Date(Date.now() - ms).toISOString()
const later = (ms: number) => new Date(Date.now() + ms).toISOString()

/* ---------------- 账号、验证码、设备 ---------------- */

export interface AccountRow {
  subject: string
  phone: string
  password: string
  nickname: string
  failures: number
  locked_until: number
}

export const accounts: AccountRow[] = [{ subject: BUYER_ID, phone: '13812345678', password: 'voyacart123', nickname: '林知夏', failures: 0, locked_until: 0 }]

/** 验证码：phone:scene → 内容、过期时间、剩余验证次数、上次发送时间 */
export const smsCodes = new Map<string, { code: string; expires: number; attempts: number; sent_at: number }>()

export function sendSmsCode(phone: string, scene: string, captchaToken?: string) {
  const account = accounts.find((a) => a.phone === phone)
  if (account && account.failures >= 3 && captchaToken !== 'mock-captcha-ok') throw new Fail(422, 'CAPTCHA_REQUIRED', '请先完成安全验证')
  const key = `${phone}:${scene}`
  const previous = smsCodes.get(key)
  if (previous && Date.now() - previous.sent_at < 60_000) {
    throw new Fail(429, 'SMS_TOO_FREQUENT', '验证码发送太频繁，请稍后再试', { retry_after: Math.ceil((60_000 - (Date.now() - previous.sent_at)) / 1000) })
  }
  const code = String(Math.floor(100000 + Math.random() * 900000))
  smsCodes.set(key, { code, expires: Date.now() + 5 * 60_000, attempts: 5, sent_at: Date.now() })
  console.log(`[mock sms] ${scene} ${phone} → ${code}`)
  return code
}

/** 校验并消费验证码（比较并删除）。 */
export function consumeSmsCode(phone: string, scene: string, code: string) {
  const key = `${phone}:${scene}`
  const row = smsCodes.get(key)
  if (!row || row.expires < Date.now()) throw new Fail(422, 'SMS_CODE_INVALID', '验证码已过期，请重新获取')
  if (row.code !== code) {
    row.attempts -= 1
    if (row.attempts <= 0) smsCodes.delete(key)
    throw new Fail(422, 'SMS_CODE_INVALID', '验证码不正确')
  }
  smsCodes.delete(key)
}

export function passwordLogin(phone: string, password: string, captchaToken?: string) {
  const account = accounts.find((a) => a.phone === phone)
  if (!account) throw new Fail(422, 'CREDENTIALS_INVALID', '手机号或密码不正确')
  if (account.locked_until > Date.now()) throw new Fail(422, 'ACCOUNT_LOCKED', '密码错误次数过多，请 15 分钟后再试或使用验证码登录', { unlock_at: new Date(account.locked_until).toISOString() })
  if (account.failures >= 3 && captchaToken !== 'mock-captcha-ok') throw new Fail(422, 'CAPTCHA_REQUIRED', '请先完成安全验证')
  if (account.password !== password) {
    account.failures += 1
    if (account.failures >= 5) {
      account.locked_until = Date.now() + 15 * 60_000
      account.failures = 0
      throw new Fail(422, 'ACCOUNT_LOCKED', '密码错误次数过多，请 15 分钟后再试或使用验证码登录')
    }
    throw new Fail(422, 'CREDENTIALS_INVALID', '手机号或密码不正确', { captcha_required: account.failures >= 3 })
  }
  account.failures = 0
  return account
}

/** 短信登录：账号不存在时自动注册。 */
export function smsLogin(phone: string, code: string, scene: 'login' | 'register', password?: string) {
  consumeSmsCode(phone, scene, code)
  let account = accounts.find((a) => a.phone === phone)
  if (!account) {
    account = { subject: nextId('U').toLowerCase(), phone, password: password ?? '', nickname: `用户${phone.slice(-4)}`, failures: 0, locked_until: 0 }
    accounts.push(account)
  } else if (password) {
    account.password = password
  }
  account.failures = 0
  return account
}

export interface DeviceRow {
  id: string
  subject: string
  device: string
  location: string
  last_active_at: string
  token: string
}

export const devices: DeviceRow[] = [
  { id: 'sid-iphone', subject: BUYER_ID, device: 'iPhone 17 · CartPilot App', location: '上海', last_active_at: ago(3 * 3600_000), token: 'device-iphone' },
  { id: 'sid-ipad', subject: BUYER_ID, device: 'iPad · Safari', location: '杭州', last_active_at: ago(4 * 86400_000), token: 'device-ipad' },
]

/* ---------------- 收藏、足迹、关注、到货提醒 ---------------- */

export const favorites = new Map<string, { at: string; price_cents: Cents }>([
  ['R06', { at: ago(6 * 86400_000), price_cents: 64900 }],
  ['P1003', { at: ago(3 * 86400_000), price_cents: product('P1003')!.skus[0].price_cents }],
  ['R23', { at: ago(86400_000), price_cents: product('R23')!.skus[0].price_cents }],
])

export const history: { spu_id: string; at: string }[] = ['P1004', 'R16', 'P1002', 'R10'].map((spu_id, index) => ({ spu_id, at: ago((index + 1) * 5 * 3600_000) }))

export function recordView(spuId: string) {
  const index = history.findIndex((h) => h.spu_id === spuId)
  if (index >= 0) history.splice(index, 1)
  history.unshift({ spu_id: spuId, at: now() })
  history.length = Math.min(history.length, 200)
}

export const followedShops = new Set<string>(['s-summit'])
export const restockAlerts = new Set<string>()
export const remindedAt = new Map<string, number>()

/* ---------------- 结算会话修改（B-CHK-02） ---------------- */

export interface CheckoutPatch {
  address_id?: string
  items?: QuoteItem[]
  shop_coupons?: Record<string, string | null>
  platform_coupon_id?: string | null
  remarks?: Record<string, string>
}

/** 修改结算会话：校验版本 → 按新的地址、数量、选券重新试算 → 生成新版本。 */
export function updateCheckout(id: string, version: string, patch: CheckoutPatch) {
  const session = getCheckout(id)
  if (session.version !== version) throw new Fail(412, 'VERSION_MISMATCH', '结算信息已更新，请确认后再提交', { current_version: session.version })
  if (patch.address_id) {
    const address = addresses.find((a) => a.id === patch.address_id)
    if (!address) throw new Fail(404, 'NOT_FOUND', '收货地址不存在')
    session.address = address
  }
  if (patch.items) {
    for (const item of patch.items) {
      const found = sku(item.sku_id)
      if (!found) throw new Fail(422, 'ITEM_UNAVAILABLE', '有商品已下架', { sku_ids: [item.sku_id] })
      if (item.quantity < 1 || item.quantity > Math.min(10, Math.max(1, found.sku.stock.available))) throw new Fail(422, 'QUANTITY_EXCEEDED', `「${found.product.title}」最多可买 ${Math.min(10, Math.max(1, found.sku.stock.available))} 件`)
    }
    session.items = session.items.map((item) => patch.items!.find((p) => p.sku_id === item.sku_id) ?? item)
  }
  for (const [shopId, text] of Object.entries(patch.remarks ?? {})) session.remarks[shopId] = text
  const shopChoice = { ...Object.fromEntries(session.shops.map((s) => [s.shop.id, s.selected_coupon_id ?? null])), ...patch.shop_coupons }
  const platformChoice = patch.platform_coupon_id !== undefined ? patch.platform_coupon_id : session.selected_platform_coupon_id ?? null
  const q = quote(session.items, { shop: shopChoice, platform: platformChoice })
  const warnings = session.items.flatMap((i) => {
    const found = sku(i.sku_id)!
    if (found.sku.stock.available < i.quantity) return [`「${found.product.title}」库存仅剩 ${found.sku.stock.available} 件`]
    return found.sku.stock.available <= 10 ? [`「${found.product.title}」库存紧张，尽快下单`] : []
  })
  Object.assign(session, q, { selected_platform_coupon_id: q.selected_platform_coupon_id, version: nextId('V'), warnings })
  return session
}

/** 对外的会话视图：去掉内部字段，把留言合并到店铺分组。 */
export function checkoutView(session: ReturnType<typeof getCheckout>): CheckoutSession {
  const { items: _items, remarks, ...rest } = session
  return { ...rest, shops: rest.shops.map((s) => ({ ...s, remark: remarks[s.shop.id] })) }
}

/* ---------------- 秒杀（B-FS-01..04） ---------------- */

function flashItem(activitySkuId: string) {
  for (const session of flashSessions) {
    const item = session.items.find((i) => i.activity_sku_id === activitySkuId)
    if (item) return { session, item }
  }
  throw new Fail(404, 'NOT_FOUND', '秒杀商品不存在')
}

export function flashStatus(session: FlashSessionRow): FlashSession['status'] {
  const t = Date.now()
  if (t < new Date(session.starts_at).getTime()) return 'upcoming'
  return t < new Date(session.ends_at).getTime() ? 'live' : 'ended'
}

/** 预约对应的交易单关闭后，回补活动库存与限购记录（按预约去重）。 */
const returnedReservations = new Set<string>()
function reconcileFlash() {
  for (const r of reservations.values()) {
    if (r.status !== 'created' || returnedReservations.has(r.reservation_id) || trade(r.trade_no!).status !== 'closed') continue
    returnedReservations.add(r.reservation_id)
    flashItem(r.activity_sku_id).item.remaining += 1
    const key = reservationOwner.get(r.reservation_id)!
    flashBought.set(key, flashBought.get(key)! - 1)
  }
}

const reservationOwner = new Map<string, string>()
const userTokens = new Map<string, string>()

const sessionClock = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', hour: '2-digit', minute: '2-digit', hour12: false })

export function flashView(subject: string | undefined) {
  reconcileFlash()
  const serverTime = now()
  return flashSessions.map((session) => ({
    id: session.id,
    title: `${sessionClock.format(new Date(session.starts_at))} 场`,
    starts_at: session.starts_at,
    ends_at: session.ends_at,
    status: flashStatus(session),
    server_time: serverTime,
    items: session.items.map((item) => flashItemView(item, subject)),
  }))
}

function flashItemView(item: FlashItemRow, subject: string | undefined) {
  const found = sku(item.sku_id)!
  const mine = subject ? [...reservations.values()].filter((r) => r.activity_sku_id === item.activity_sku_id && reservationOwner.get(r.reservation_id) === `${subject}:${item.activity_sku_id}`).at(-1) : undefined
  return {
    activity_sku_id: item.activity_sku_id,
    product_id: found.product.id,
    title: found.product.title,
    image: found.product.image,
    flash_price_cents: item.flash_price_cents,
    price_cents: found.sku.price_cents,
    total: item.total,
    sold_ratio: Number((1 - item.remaining / item.total).toFixed(2)),
    per_user_limit: item.per_user_limit,
    sold_out: item.remaining <= 0,
    my_reservation: mine && returnedReservations.has(mine.reservation_id) ? undefined : mine && { reservation_id: mine.reservation_id, status: mine.status, trade_no: mine.trade_no, reason: mine.reason },
  }
}

/** 取一次性抢购令牌：校验场次时间与用户限购，绑定收货地址（可选 address_id，缺省用默认地址）；每个用户每个活动商品同时只有一个有效令牌。 */
export function issueFlashToken(subject: string, activitySkuId: string, addressId?: string) {
  reconcileFlash()
  const { session, item } = flashItem(activitySkuId)
  const status = flashStatus(session)
  if (status === 'upcoming') throw new Fail(422, 'FLASH_NOT_STARTED', '还没开抢，请稍候', { starts_at: session.starts_at })
  if (status === 'ended') throw new Fail(422, 'FLASH_ENDED', '本场已经结束')
  if (item.remaining <= 0) throw new Fail(422, 'SOLD_OUT', '已经抢光了')
  const key = `${subject}:${activitySkuId}`
  if ((flashBought.get(key) ?? 0) >= item.per_user_limit) throw new Fail(422, 'FLASH_LIMIT_REACHED', `每人限购 ${item.per_user_limit} 件，你已经抢到了`)
  const address = addressId ? addresses.find((a) => a.id === addressId) : addresses.find((a) => a.is_default)
  if (addressId && !address) throw new Fail(400, 'INVALID_ARGUMENT', '参数不正确', { fields: { address_id: '收货地址不存在' } })
  if (!address) throw new Fail(422, 'ADDRESS_REQUIRED', '请先添加收货地址')
  const previous = userTokens.get(key)
  if (previous) flashTokens.delete(previous)
  const token = nextId('FT')
  flashTokens.set(token, { activity_sku_id: activitySkuId, expires: Date.now() + 30_000, address_id: address.id })
  userTokens.set(key, token)
  return { token, expires_at: later(30_000) }
}

/** 提交抢购：消费令牌 → 检查限购 → 扣活动库存 → 记录已抢 → 写入预约（地址用令牌绑定的地址），异步建单。 */
export function submitFlash(subject: string, activitySkuId: string, token: string) {
  const key = `${subject}:${activitySkuId}`
  const held = flashTokens.get(token)
  if (!held || held.activity_sku_id !== activitySkuId || userTokens.get(key) !== token || held.expires < Date.now()) throw new Fail(422, 'FLASH_TOKEN_INVALID', '抢购资格已失效，请重新点击抢购')
  flashTokens.delete(token)
  userTokens.delete(key)
  const { item } = flashItem(activitySkuId)
  if ((flashBought.get(key) ?? 0) >= item.per_user_limit) throw new Fail(422, 'FLASH_LIMIT_REACHED', `每人限购 ${item.per_user_limit} 件，你已经抢到了`)
  if (item.remaining <= 0) throw new Fail(422, 'SOLD_OUT', '已经抢光了')
  const address = addresses.find((a) => a.id === held.address_id)!
  item.remaining -= 1
  flashBought.set(key, (flashBought.get(key) ?? 0) + 1)
  const reservation = { reservation_id: nextId('FR'), activity_sku_id: activitySkuId, status: 'queued' as const, created_at: Date.now(), address_id: address.id }
  reservations.set(reservation.reservation_id, reservation)
  reservationOwner.set(reservation.reservation_id, key)
  setTimeout(() => createFlashOrder(reservation.reservation_id, item, key), 1500)
  return { reservation_id: reservation.reservation_id, status: 'queued' as const }
}

/** 异步建单：秒杀价、5 分钟支付期限；失败时回补活动库存与限购记录。 */
function createFlashOrder(reservationId: string, item: FlashItemRow, key: string) {
  const reservation = reservations.get(reservationId)!
  const found = sku(item.sku_id)!
  if (found.sku.stock.available < 1) {
    Object.assign(reservation, { status: 'failed', reason: '商品库存不足，名额已退回' })
    item.remaining += 1
    flashBought.set(key, flashBought.get(key)! - 1)
    return
  }
  found.sku.stock.available -= 1
  found.sku.stock.reserved += 1
  const created = now()
  const deadline = later(5 * 60_000)
  const tradeNo = nextId('T')
  const orderNo = nextId('O')
  const shipping = item.flash_price_cents >= 9900 ? 0 : 800
  const address = addresses.find((a) => a.id === reservation.address_id)!
  orders.push({
    order_no: orderNo,
    trade_no: tradeNo,
    buyer_id: BUYER_ID,
    shop_id: found.product.shop_id,
    status: 'pending_payment',
    lines: [{ id: nextId('OL'), sku_id: found.sku.id, product_id: found.product.id, title: found.product.title, image: found.product.image, spec_label: specLabel(found.sku.spec), price_cents: item.flash_price_cents, quantity: 1, pay_cents: item.flash_price_cents, refunded_cents: 0, reviewed: false }],
    items_cents: item.flash_price_cents,
    discount_cents: 0,
    platform_subsidy_cents: 0,
    shipping_cents: shipping,
    pay_cents: item.flash_price_cents + shipping,
    commission_cents: Math.round(item.flash_price_cents * 0.05),
    address,
    created_at: created,
    pay_deadline: deadline,
    timeline: [{ status: 'pending_payment', time: created }],
    deleted: false,
    stock_source: 'flash',
  })
  trades.push({ trade_no: tradeNo, buyer_id: BUYER_ID, status: 'pending_payment', pay_cents: item.flash_price_cents + shipping, pay_deadline: deadline, order_nos: [orderNo], coupon_ids: [], created_at: created })
  Object.assign(reservation, { status: 'created', trade_no: tradeNo })
}

export function reservation(subject: string, id: string) {
  const row = reservations.get(id)
  if (!row || !reservationOwner.get(id)?.startsWith(`${subject}:`)) throw new Fail(404, 'NOT_FOUND', '抢购记录不存在')
  return { reservation_id: row.reservation_id, status: row.status, trade_no: row.trade_no, reason: row.reason }
}

/** 正在进行的场次里包含该商品时返回秒杀信息（商品详情用）。 */
export function flashInfoFor(productId: string) {
  for (const session of flashSessions) {
    if (flashStatus(session) !== 'live') continue
    const item = session.items.find((i) => sku(i.sku_id)!.product.id === productId)
    if (item) return { session_id: session.id, flash_price_cents: item.flash_price_cents, ends_at: session.ends_at, sold_ratio: Number((1 - item.remaining / item.total).toFixed(2)) }
  }
  return undefined
}

