import type { Context } from 'hono'
import { Hono } from 'hono'
import { streamSSE } from 'hono/streaming'
import type {
  Aftersale,
  AftersaleBadge,
  AftersaleType,
  BuyerProfile,
  Cart,
  CartLine,
  CouponTemplate,
  OrderDetail,
  OrderLine,
  OrderSummary,
  ProductDetail,
  Review,
  Shop,
  UserCoupon,
} from '@cartpilot/contracts'
import { issueToken, requireAuth } from '../auth'
import { Fail, body, cursorPage } from '../http'
import { agentState, proposals } from '../store/agent'
import {
  accounts,
  checkoutView,
  consumeSmsCode,
  devices,
  favorites,
  flashInfoFor,
  flashView,
  followedShops,
  history,
  issueFlashToken,
  passwordLogin,
  recordView,
  remindedAt,
  reservation,
  restockAlerts,
  sendSmsCode,
  smsLogin,
  submitFlash,
  updateCheckout,
  type CheckoutPatch,
} from '../store/buyer'
import { categories, compareRows, dataNotice, ORIGIN_NAME, hasPhoto, onSale, product, shop, shopBrief, sku, specLabel, stockState, toCard, toSku, type ProductRow } from '../store/catalog'
import {
  ACTIVE_AS,
  addresses,
  aftersale,
  aftersaleOps,
  aftersales,
  cart,
  claimCoupon,
  claimedCount,
  closeTrade,
  confirmReceipt,
  couponTemplates,
  createAftersale,
  createCheckout,
  eligibility,
  getCheckout,
  lineOf,
  messages,
  nextId,
  now,
  order,
  orders,
  paymentSucceeded,
  payments,
  placeOrder,
  quote,
  reviews,
  startPayment,
  sweepExpired,
  template,
  trade,
  tradeByIdempotency,
  userCoupons,
  type OrderRow,
  type QuoteItem,
} from '../store/trade'
import { agentRoutes } from './agent'

/** 买家网关 /api/buyer/v1（docs/platform/04）。 */
export const buyerRoutes = new Hono()

/** 助手接口由根负责人维护（routes/agent.ts），请勿在此重复实现。 */
buyerRoutes.route('/agent', agentRoutes('buyer'))

const subject = (c: Context) => c.get('subject' as never) as string
/** 公开接口上的可选身份：带了买家令牌就识别，没带就是游客。 */
const viewer = (c: Context) => {
  const token = (c.req.header('Authorization') ?? '').replace(/^Bearer\s+/, '')
  return token.startsWith('demo-buyer-') ? token.slice('demo-buyer-'.length) : undefined
}
const auth = requireAuth('buyer')

/* ---------------- 本地验证用的故障注入（不属于接口文档，仅模拟网关） ---------------- */

/** place_order / pay 为一次性故障；feed / search 降级保持到清除为止；agent=down 关闭助手。 */
const faults: Record<string, string | undefined> = {}
const faultView = () => ({ ...faults, agent: agentState.available ? undefined : 'down' })

buyerRoutes.get('/_mock/faults', (c) => c.json(faultView()))
buyerRoutes.post('/_mock/faults', async (c) => {
  const input = await body<Record<string, string | null>>(c)
  for (const [key, value] of Object.entries(input)) {
    if (key === 'agent') agentState.available = value !== 'down'
    else faults[key] = value ?? undefined
  }
  return c.json(faultView())
})

/** 模拟支付通道收银页：确认付款后回调平台并返回支付结果页。“回调延迟”用于验证主动查询补偿。 */
const channelPaid = new Map<string, number>()

buyerRoutes.get('/_mock/paychannel/:no', (c) => {
  const p = payments.get(c.req.param('no'))
  if (!p) throw new Fail(404, 'NOT_FOUND', '支付单不存在')
  const t = trade(p.trade_no)
  const base = `/api/buyer/v1/_mock/paychannel/${p.payment_no}`
  return c.html(`<!doctype html><html lang="zh-CN"><meta name="viewport" content="width=device-width,initial-scale=1"><title>MockPay 收银台</title>
<style>body{font-family:-apple-system,"PingFang SC",sans-serif;background:#f5f5f7;color:#1d1d1f;display:grid;place-items:center;min-height:100vh;margin:0}main{background:#fff;border-radius:24px;padding:40px;width:min(380px,90vw);box-shadow:0 20px 60px rgba(0,0,0,.08);text-align:center}h1{font-size:15px;color:#6e6e73;font-weight:500;margin:0}p.amt{font-size:44px;font-weight:600;margin:12px 0 4px}small{color:#86868b}a{display:block;margin-top:14px;padding:13px;border-radius:980px;text-decoration:none;font-size:16px}a.pay{background:#0071e3;color:#fff}a.alt{background:#f0f0f2;color:#1d1d1f}a.cancel{color:#0066cc}</style>
<main><h1>MockPay 模拟支付通道</h1><p class="amt">¥${(t.pay_cents / 100).toFixed(2)}</p><small>${p.channel === 'mockpay_card' ? '模拟银行卡' : '模拟钱包'} · 支付单 ${p.payment_no}</small>
<a class="pay" href="${base}/pay?notify=1">确认付款</a><a class="alt" href="${base}/pay?notify=0">确认付款（回调延迟）</a><a class="cancel" href="/pay/${t.trade_no}">取消并返回</a></main></html>`)
})

buyerRoutes.get('/_mock/paychannel/:no/pay', (c) => {
  const p = payments.get(c.req.param('no'))
  if (!p) throw new Fail(404, 'NOT_FOUND', '支付单不存在')
  if (c.req.query('notify') === '1') paymentSucceeded(p.payment_no)
  else channelPaid.set(p.payment_no, Date.now())
  return c.redirect(`/pay/result?trade=${p.trade_no}`)
})

/* ---------------- 账号（B-AUTH-01..07） ---------------- */

const PHONE = /^1\d{10}$/
const devicesBySubject = new Map<string, string>()
const mask = (phone: string) => `${phone.slice(0, 3)}****${phone.slice(-4)}`

function profile(id: string): BuyerProfile {
  const account = accounts.find((a) => a.subject === id)!
  return { id, nickname: account.nickname, phone_masked: mask(account.phone), member_since: '2025-09-20T02:00:00.000Z' }
}

function validPassword(value: string | undefined) {
  if (!value || value.length < 8 || value.length > 32 || !/[A-Za-z]/.test(value) || !/\d/.test(value)) {
    throw new Fail(400, 'INVALID_ARGUMENT', '密码需为 8–32 位，同时包含字母和数字', { fields: { password: '格式不正确' } })
  }
  return value
}

function validPhone(phone: string | undefined) {
  if (!phone || !PHONE.test(phone)) throw new Fail(400, 'INVALID_ARGUMENT', '请输入正确的手机号', { fields: { phone: '格式不正确' } })
  return phone
}

buyerRoutes.post('/auth/sms-codes', async (c) => {
  const input = await body<{ phone?: string; scene?: string; captcha_token?: string }>(c)
  const phone = validPhone(input.phone)
  if (!['login', 'register', 'reset', 'bind'].includes(input.scene ?? '')) throw new Fail(400, 'INVALID_ARGUMENT', 'scene 不合法')
  const code = sendSmsCode(phone, input.scene!, input.captcha_token)
  /** 开发环境：验证码随响应返回，便于本地体验（真实环境只发短信）。 */
  return c.json({ sent: true, expires_in: 300, resend_after: 60, dev_code: code })
})

buyerRoutes.post('/auth/sessions', async (c) => {
  const input = await body<{ phone?: string; sms_code?: string; password?: string; device_name?: string; captcha_token?: string; scene?: 'login' | 'register' }>(c)
  const phone = validPhone(input.phone)
  let account
  if (input.sms_code) {
    const register = input.scene === 'register'
    if (register) validPassword(input.password)
    account = smsLogin(phone, input.sms_code, register ? 'register' : 'login', register ? input.password : undefined)
  } else if (input.password) {
    account = passwordLogin(phone, input.password, input.captcha_token)
  } else {
    throw new Fail(400, 'INVALID_ARGUMENT', '请输入验证码或密码')
  }
  devicesBySubject.set(account.subject, (input.device_name ?? '浏览器').slice(0, 40))
  return c.json({ ...issueToken('buyer', account.subject), user: profile(account.subject) }, 201)
})

buyerRoutes.post('/auth/password-resets', async (c) => {
  const input = await body<{ phone?: string; sms_code?: string; new_password?: string }>(c)
  const phone = validPhone(input.phone)
  if (!input.sms_code) throw new Fail(400, 'INVALID_ARGUMENT', '请填写验证码', { fields: { sms_code: '必填' } })
  const password = validPassword(input.new_password)
  const account = accounts.find((a) => a.phone === phone)
  if (!account) throw new Fail(422, 'ACCOUNT_NOT_FOUND', '这个手机号还没有注册')
  consumeSmsCode(phone, 'reset', input.sms_code)
  Object.assign(account, { password, failures: 0, locked_until: 0 })
  return c.body(null, 204)
})

buyerRoutes.post('/auth/sessions/refresh', async (c) => {
  const input = await body<{ refresh_token?: string }>(c)
  const id = input.refresh_token?.startsWith('refresh-buyer-') ? input.refresh_token.slice('refresh-buyer-'.length) : undefined
  if (!id || !accounts.some((a) => a.subject === id)) throw new Fail(401, 'UNAUTHENTICATED', '登录已过期，请重新登录')
  return c.json(issueToken('buyer', id))
})

buyerRoutes.delete('/auth/sessions/current', auth, (c) => {
  devicesBySubject.delete(subject(c))
  return c.body(null, 204)
})

buyerRoutes.put('/me/password', auth, async (c) => {
  const input = await body<{ old_password?: string; new_password?: string }>(c)
  const account = accounts.find((a) => a.subject === subject(c))!
  if (account.password !== input.old_password) throw new Fail(422, 'CREDENTIALS_INVALID', '原密码不正确', { fields: { old_password: '不正确' } })
  account.password = validPassword(input.new_password)
  for (const d of devices.filter((d) => d.subject === account.subject)) devices.splice(devices.indexOf(d), 1)
  return c.json({ signed_out_devices: true })
})

buyerRoutes.put('/me/phone', auth, async (c) => {
  const input = await body<{ phone?: string; sms_code?: string }>(c)
  const phone = validPhone(input.phone)
  if (!input.sms_code) throw new Fail(400, 'INVALID_ARGUMENT', '请填写验证码', { fields: { sms_code: '必填' } })
  if (accounts.some((a) => a.phone === phone)) throw new Fail(409, 'PHONE_TAKEN', '这个手机号已绑定其他账号')
  consumeSmsCode(phone, 'bind', input.sms_code)
  accounts.find((a) => a.subject === subject(c))!.phone = phone
  return c.json(profile(subject(c)))
})

buyerRoutes.get('/me/sessions', auth, (c) => {
  const current = { id: 'sid-current', device: devicesBySubject.get(subject(c)) ?? '当前浏览器', location: '上海', last_active_at: now(), current: true }
  const others = devices.filter((d) => d.subject === subject(c)).map(({ id, device, location, last_active_at }) => ({ id, device, location, last_active_at, current: false }))
  return c.json({ items: [current, ...others] })
})

buyerRoutes.delete('/me/sessions/:sid', auth, (c) => {
  const index = devices.findIndex((d) => d.id === c.req.param('sid') && d.subject === subject(c))
  if (index === -1) throw new Fail(404, 'NOT_FOUND', '设备不存在或已下线')
  devices.splice(index, 1)
  return c.body(null, 204)
})

/* ---------------- 地址（B-ADDR-01..04） ---------------- */

interface AddressInput {
  receiver?: string
  phone?: string
  region?: string
  detail?: string
  is_default?: boolean
}

/** 新增时手机号必填；修改时可不填（保留原手机号，接口只返回脱敏值）。 */
function checkAddress(input: AddressInput, phoneRequired: boolean) {
  const fields: Record<string, string> = {}
  if (!input.receiver?.trim() || input.receiver.trim().length > 20) fields.receiver = '请填写 1–20 字的收货人'
  if ((phoneRequired || input.phone) && !PHONE.test(input.phone ?? '')) fields.phone = '请填写 11 位手机号'
  if (!input.region?.trim()) fields.region = '请选择所在地区'
  if (!input.detail?.trim() || input.detail.trim().length < 4 || input.detail.trim().length > 120) fields.detail = '详细地址需 4–120 字'
  if (Object.keys(fields).length) throw new Fail(400, 'INVALID_ARGUMENT', '请检查地址信息', { fields })
}

function setDefault(id: string) {
  for (const a of addresses) a.is_default = a.id === id
}

buyerRoutes.get('/me/addresses', auth, (c) => c.json({ items: addresses, limit: 20 }))

buyerRoutes.post('/me/addresses', auth, async (c) => {
  const input = await body<AddressInput>(c)
  checkAddress(input, true)
  if (addresses.length >= 20) throw new Fail(422, 'ADDRESS_LIMIT', '最多保存 20 个地址')
  const row = { id: nextId('ADDR').toLowerCase(), receiver: input.receiver!.trim(), phone_masked: mask(input.phone!), region: input.region!.trim(), detail: input.detail!.trim(), is_default: false }
  addresses.push(row)
  if (input.is_default || addresses.length === 1) setDefault(row.id)
  return c.json(row, 201)
})

buyerRoutes.put('/me/addresses/:id', auth, async (c) => {
  const row = addresses.find((a) => a.id === c.req.param('id'))
  if (!row) throw new Fail(404, 'NOT_FOUND', '地址不存在')
  const input = await body<AddressInput>(c)
  checkAddress(input, false)
  Object.assign(row, { receiver: input.receiver!.trim(), region: input.region!.trim(), detail: input.detail!.trim() })
  if (input.phone) row.phone_masked = mask(input.phone)
  if (input.is_default) setDefault(row.id)
  return c.json(row)
})

buyerRoutes.delete('/me/addresses/:id', auth, (c) => {
  const index = addresses.findIndex((a) => a.id === c.req.param('id'))
  if (index === -1) throw new Fail(404, 'NOT_FOUND', '地址不存在')
  const [removed] = addresses.splice(index, 1)
  if (removed.is_default && addresses.length) setDefault(addresses[0].id)
  return c.body(null, 204)
})

/* ---------------- 首页、分类、搜索（B-HOME、B-CAT、B-SRCH） ---------------- */


const categoryList = () => categories.map((cat) => ({ ...cat, product_count: onSale().filter((p) => p.category_id === cat.id).length }))

buyerRoutes.get('/home', (c) => {
  const sessions = flashView(viewer(c))
  const hero = [
    { title: '安静，随身携带。', subtitle: '主动降噪 35dB，40 小时续航。长途飞行的好伙伴。', product_id: 'R06', image: product('R06')!.image, theme: 'dark' as const },
    { title: '一只箱子，走遍四季。', subtitle: '铝框登机箱，静音万向轮，TSA 海关锁。', product_id: 'P1002', image: product('P1002')!.image, theme: 'light' as const },
    { title: '慢下来，冲一杯。', subtitle: '细口稳流的手冲壶，早晨的小仪式。', product_id: 'R23', image: product('R23')!.image, theme: 'light' as const },
  ]
  const editorial = [
    { title: '为远行打包', subtitle: '登机箱、收纳与长途飞行的小物。', product_ids: ['P1002', 'P1003', 'P1001', 'R04'] },
    { title: '专注的桌面', subtitle: '让工作的时间更安静一些。', product_ids: ['R25', 'R26', 'R27', 'R07'] },
  ].map((e) => ({ ...e, product_ids: e.product_ids.filter((id) => product(id)?.status === 'on_sale') }))
  const ids = [...new Set([...hero.map((h) => h.product_id), ...editorial.flatMap((e) => e.product_ids)])]
  return c.json({
    hero,
    categories: categoryList(),
    flash: sessions.find((s) => s.status === 'live') ?? sessions.find((s) => s.status === 'upcoming'),
    next_flash: sessions.find((s) => s.status === 'upcoming'),
    editorial,
    products: ids.map((id) => toCard(product(id)!)),
    assistant_prompt: { title: '说说你想买什么', placeholder: '例如：600 元以内、适合长途飞行的降噪耳机', suggestions: ['600 元以内的降噪耳机', '帮我凑单省钱', '给爸妈挑个保温壶'] },
  })
})

buyerRoutes.get('/home/feed', (c) => {
  const ranked = onSale().sort((a, b) => Number(hasPhoto(b)) - Number(hasPhoto(a)) || b.sales - a.sales)
  const who = viewer(c)
  if (faults.feed === 'degraded') return c.json({ ...cursorPage(ranked.map(toCard), c.req.query('cursor'), 12), degraded: ['feed'] })
  if (!who) return c.json(cursorPage(ranked.map(toCard), c.req.query('cursor'), 12))
  const weight = new Map<string, number>()
  for (const h of history.slice(0, 50)) {
    const cat = product(h.spu_id)?.category_id
    if (cat) weight.set(cat, (weight.get(cat) ?? 0) + 1)
  }
  const score = (p: ProductRow) => (hasPhoto(p) ? 1000 : 0) + (1 + (weight.get(p.category_id) ?? 0)) * Math.log(p.sales + 2)
  return c.json(cursorPage([...ranked].sort((a, b) => score(b) - score(a)).map(toCard), c.req.query('cursor'), 12))
})

buyerRoutes.get('/categories', (c) =>
  c.json({
    items: categoryList().map((cat) => {
      const inCat = onSale().filter((p) => p.category_id === cat.id)
      return {
        ...cat,
        children: [...new Set(inCat.map((p) => p.kind))].map((kind) => {
          const ofKind = inCat.filter((p) => p.kind === kind)
          return { id: kind, name: kind, image: (ofKind.find(hasPhoto) ?? ofKind[0]).image, product_count: ofKind.length, brands: [...new Set(ofKind.map((p) => p.brand))] }
        }),
      }
    }),
  }),
)

const SYNONYMS: Record<string, string> = { 充电宝: '移动电源', 拉杆箱: '行李箱', 旅行箱: '行李箱', 保温杯: '保温', 水杯: '马克杯', 帐篷: '露营' }

function matches(p: ProductRow, q: string) {
  const hay = `${p.title} ${p.brand} ${p.subtitle} ${categories.find((x) => x.id === p.category_id)!.name} ${p.kind}`.toLowerCase()
  return q.toLowerCase().split(/\s+/).filter(Boolean).every((word) => hay.includes(word))
}

const lowest = (p: ProductRow) => Math.min(...p.skus.map((s) => s.price_cents))

buyerRoutes.get('/search', (c) => {
  const q = (c.req.query('q') ?? '').trim()
  if (q.length > 100) throw new Fail(400, 'QUERY_TOO_LONG', '搜索词不能超过 100 字')
  const page = Math.min(50, Math.max(1, Number(c.req.query('page') ?? 1)))
  const pageSize = Math.min(48, Math.max(1, Number(c.req.query('page_size') ?? 24)))
  let effective = q
  let corrected: string | undefined
  if (q && !onSale().some((p) => matches(p, q))) {
    const key = Object.keys(SYNONYMS).find((k) => q.includes(k))
    if (key) corrected = effective = q.replace(key, SYNONYMS[key])
  }
  const base = onSale().filter((p) => !effective || matches(p, effective))
  const cat = c.req.query('category_id')
  const kind = c.req.query('kind')
  const brand = c.req.query('brand')
  const min = c.req.query('price_min_cents') ? Number(c.req.query('price_min_cents')) : undefined
  const max = c.req.query('price_max_cents') ? Number(c.req.query('price_max_cents')) : undefined
  const rating = c.req.query('rating_min') ? Number(c.req.query('rating_min')) : undefined
  const filtered = base.filter(
    (p) =>
      (!cat || p.category_id === cat) &&
      (!kind || p.kind === kind) &&
      (!brand || p.brand === brand) &&
      (min === undefined || lowest(p) >= min) &&
      (max === undefined || lowest(p) < max) &&
      (rating === undefined || p.rating >= rating) &&
      (c.req.query('in_stock') !== 'true' || p.skus.some((s) => s.stock.available > 0)) &&
      (c.req.query('free_shipping') !== 'true' || lowest(p) >= 9900),
  )
  const sort = c.req.query('sort') ?? 'relevance'
  const sorted = [...filtered].sort((a, b) => {
    if (sort === 'sales') return b.sales - a.sales
    if (sort === 'price_asc') return lowest(a) - lowest(b)
    if (sort === 'price_desc') return lowest(b) - lowest(a)
    if (sort === 'newest') return b.created_at.localeCompare(a.created_at)
    return b.rating * 1000 + Math.log(b.sales + 1) - (a.rating * 1000 + Math.log(a.sales + 1))
  })
  const tally = (rows: ProductRow[], key: (p: ProductRow) => string) => {
    const map = new Map<string, number>()
    for (const p of rows) map.set(key(p), (map.get(key(p)) ?? 0) + 1)
    return [...map]
  }
  const ranges: [number, number | undefined][] = [[0, 9900], [9900, 29900], [29900, 59900], [59900, undefined]]
  return c.json({
    items: sorted.slice((page - 1) * pageSize, page * pageSize).map(toCard),
    total: sorted.length,
    page,
    page_size: pageSize,
    corrected_query: corrected,
    facets: {
      categories: tally(base, (p) => p.category_id).map(([id, n]) => ({ id, name: categories.find((x) => x.id === id)!.name, count: n })),
      brands: tally(base.filter((p) => !cat || p.category_id === cat), (p) => p.brand).map(([name, n]) => ({ name, count: n })).sort((a, b) => b.count - a.count).slice(0, 12),
      price_ranges: ranges.map(([lo, hi]) => ({ min_cents: lo, max_cents: hi, count: base.filter((p) => lowest(p) >= lo && (hi === undefined || lowest(p) < hi)).length })),
    },
    degraded: faults.search === 'degraded' ? ['semantic'] : undefined,
  })
})

buyerRoutes.get('/search/suggest', (c) => {
  const q = (c.req.query('q') ?? '').trim().toLowerCase()
  if (!q) return c.json({ items: [] })
  const words = new Set<string>()
  for (const p of onSale()) {
    if (p.kind.includes(q)) words.add(p.kind)
    if (p.brand.toLowerCase().startsWith(q)) words.add(p.brand)
    if (p.title.toLowerCase().includes(q)) words.add(p.title)
  }
  return c.json({ items: [...words].slice(0, 8) })
})

buyerRoutes.get('/search/hot', (c) => c.json({ items: ['降噪耳机', '登机箱', '移动电源', '手冲咖啡', '露营灯', '保温壶', '收纳袋', '充电器'] }))

/* ---------------- 商品与店铺（B-PROD、B-SHOP） ---------------- */

function couponView(t: (typeof couponTemplates)[number]): CouponTemplate {
  const { total: _total, used: _used, valid_from: _from, status: _status, ...rest } = t
  return { ...rest, claimed: claimedCount(t.id) }
}

function visibleProduct(id: string) {
  const row = product(id)
  if (!row || row.status !== 'on_sale') throw new Fail(404, 'NOT_FOUND', '商品不存在或已下架')
  return row
}

buyerRoutes.post('/products/:id/views', (c) => c.body(null, 204))

buyerRoutes.get('/products/:id', (c) => {
  const row = visibleProduct(c.req.param('id'))
  const who = viewer(c)
  if (who) recordView(row.id)
  const detail: ProductDetail & { restock_alerts: string[] } = {
    id: row.id,
    title: row.title,
    brand: row.brand,
    subtitle: row.subtitle,
    description: row.description,
    images: [row.image],
    category: { id: row.category_id, name: categories.find((x) => x.id === row.category_id)!.name },
    highlights: row.highlights,
    attributes: Object.entries(row.attributes).map(([name, value]) => ({ name, value: name === '产地' ? ORIGIN_NAME[value] : value })),
    spec_dims: row.spec_dims.map((name) => ({ name, values: [...new Set(row.skus.map((s) => s.spec[name]))] })),
    skus: row.skus.map(toSku),
    rating: row.rating,
    review_count: row.review_count,
    sales_label: toCard(row).sales_label,
    shop: shopBrief(row.shop_id),
    coupons: couponTemplates.filter((t) => t.status === 'active' && (t.issuer === 'platform' || t.shop_id === row.shop_id)).map(couponView),
    flash_sale: flashInfoFor(row.id),
    favorited: Boolean(who) && favorites.has(row.id),
    data_notice: dataNotice(row.id),
    restock_alerts: who ? row.skus.filter((s) => restockAlerts.has(s.id)).map((s) => s.id) : [],
  }
  return c.json(detail)
})

function reviewSummary(productId: string) {
  const rows = reviews.filter((r) => r.product_id === productId)
  const star = (n: number) => rows.filter((r) => r.rating === n).length
  return {
    average: Number((rows.reduce((s, r) => s + r.rating, 0) / rows.length).toFixed(1)),
    count: rows.length,
    star_counts: { '1': star(1), '2': star(2), '3': star(3), '4': star(4), '5': star(5) },
    tags: [
      { label: '做工好', count: rows.filter((r) => r.content.includes('做工') || r.content.includes('质感')).length },
      { label: '包装用心', count: rows.filter((r) => r.content.includes('包装')).length },
      { label: '性价比高', count: rows.filter((r) => r.content.includes('性价比')).length },
    ].filter((t) => t.count > 0),
  }
}

buyerRoutes.get('/products/:id/reviews', (c) => {
  const row = visibleProduct(c.req.param('id'))
  const filter = c.req.query('filter') ?? 'all'
  const list = reviews
    .filter((r) => r.product_id === row.id)
    .filter((r) => filter === 'all' || (filter === 'with_images' && r.images.length > 0) || (filter === 'positive' && r.rating >= 4) || (filter === 'negative' && r.rating <= 2))
    .sort((a, b) => b.created_at.localeCompare(a.created_at))
    .map(({ id, rating, content, spec, author, created_at, images, reply }): Review => ({ id, rating, content, spec, author, created_at, images, reply }))
  return c.json({ ...cursorPage(list, c.req.query('cursor'), 10), summary: reviewSummary(row.id) })
})

buyerRoutes.post('/products/compare', async (c) => {
  const input = await body<{ spu_ids?: string[] }>(c)
  const ids = [...new Set(input.spu_ids ?? [])]
  if (ids.length < 2 || ids.length > 4) throw new Fail(400, 'INVALID_ARGUMENT', '请选择 2–4 件商品进行对比')
  const rows = ids.map(visibleProduct)
  return c.json({ products: rows.map(toCard), rows: compareRows(rows) })
})

function visibleShop(id: string) {
  const row = shop(id)
  if (!row || row.status !== 'active') throw new Fail(404, 'NOT_FOUND', '店铺不存在')
  return row
}

buyerRoutes.get('/shops/:id', (c) => {
  const row = visibleShop(c.req.param('id'))
  const detail: Shop & { coupons: CouponTemplate[] } = {
    ...shopBrief(row.id),
    intro: row.intro,
    product_count: onSale().filter((p) => p.shop_id === row.id).length,
    opened_at: row.opened_at,
    followed: Boolean(viewer(c)) && followedShops.has(row.id),
    coupons: couponTemplates.filter((t) => t.status === 'active' && t.shop_id === row.id).map(couponView),
  }
  return c.json(detail)
})

buyerRoutes.get('/shops/:id/products', (c) => {
  const row = visibleShop(c.req.param('id'))
  const q = (c.req.query('q') ?? '').trim()
  const sort = c.req.query('sort') ?? 'sales'
  const list = onSale()
    .filter((p) => p.shop_id === row.id && (!q || matches(p, q)))
    .sort((a, b) => (sort === 'newest' ? b.created_at.localeCompare(a.created_at) : sort === 'price_asc' ? lowest(a) - lowest(b) : b.sales - a.sales))
  return c.json(cursorPage(list.map(toCard), c.req.query('cursor'), 12))
})

buyerRoutes.put('/me/followed-shops/:id', auth, (c) => {
  followedShops.add(visibleShop(c.req.param('id')).id)
  return c.json({ followed: true })
})
buyerRoutes.delete('/me/followed-shops/:id', auth, (c) => {
  followedShops.delete(c.req.param('id'))
  return c.json({ followed: false })
})

buyerRoutes.put('/me/favorites/:id', auth, (c) => {
  const row = visibleProduct(c.req.param('id'))
  if (!favorites.has(row.id)) favorites.set(row.id, { at: now(), price_cents: lowest(row) })
  return c.json({ favorited: true })
})
buyerRoutes.delete('/me/favorites/:id', auth, (c) => {
  favorites.delete(c.req.param('id'))
  return c.json({ favorited: false })
})
buyerRoutes.get('/me/favorites', auth, (c) => {
  const list = [...favorites.entries()]
    .sort((a, b) => b[1].at.localeCompare(a[1].at))
    .map(([id, saved]) => {
      const row = product(id)!
      const drop = saved.price_cents - lowest(row)
      return { product: toCard(row), saved_at: saved.at, price_drop_cents: drop > 0 ? drop : undefined, available: row.status === 'on_sale' }
    })
  return c.json(cursorPage(list, c.req.query('cursor'), 20))
})

buyerRoutes.get('/me/history', auth, (c) => {
  const list = history.map((h) => ({ product: toCard(product(h.spu_id)!), viewed_at: h.at, available: product(h.spu_id)!.status === 'on_sale' }))
  return c.json(cursorPage(list, c.req.query('cursor'), 20))
})
buyerRoutes.delete('/me/history', auth, async (c) => {
  const input = await body<{ spu_ids?: string[] }>(c)
  if (input.spu_ids) {
    for (const id of input.spu_ids) {
      const index = history.findIndex((h) => h.spu_id === id)
      if (index >= 0) history.splice(index, 1)
    }
  } else {
    history.length = 0
  }
  return c.body(null, 204)
})

buyerRoutes.put('/me/restock-alerts/:sku', auth, (c) => {
  const found = sku(c.req.param('sku'))
  if (!found) throw new Fail(404, 'NOT_FOUND', '规格不存在')
  if (found.sku.stock.available > 0) throw new Fail(422, 'IN_STOCK', '这个规格现在有货，可以直接购买')
  restockAlerts.add(found.sku.id)
  return c.json({ subscribed: true })
})

/* ---------------- 营销（B-MKT） ---------------- */

buyerRoutes.get('/coupons/available', (c) => {
  const shopId = c.req.query('shop_id') ?? (c.req.query('spu_id') ? visibleProduct(c.req.query('spu_id')!).shop_id : undefined)
  return c.json({ items: couponTemplates.filter((t) => t.status === 'active' && (t.issuer === 'platform' || t.shop_id === shopId)).map(couponView) })
})

buyerRoutes.get('/coupons/center', (c) => c.json(cursorPage(couponTemplates.filter((t) => t.status === 'active').map(couponView), c.req.query('cursor'), 20)))

buyerRoutes.post('/coupons/:id/claims', auth, (c) => {
  const row = claimCoupon(c.req.param('id'))
  return c.json({ id: row.id, template: couponView(template(row.template_id)), status: row.status, expires_at: row.expires_at } satisfies UserCoupon, 201)
})

buyerRoutes.get('/me/coupons', auth, (c) => {
  const status = c.req.query('status') ?? 'unused'
  if (!['unused', 'used', 'expired'].includes(status)) throw new Fail(400, 'INVALID_ARGUMENT', 'status 不合法')
  for (const u of userCoupons) if (u.status === 'unused' && u.expires_at < now()) u.status = 'expired'
  const group = (s: string) => userCoupons.filter((u) => (s === 'unused' ? u.status === 'unused' || u.status === 'locked' : u.status === s))
  const list = group(status).map((u): UserCoupon => ({ id: u.id, template: couponView(template(u.template_id)), status: u.status, expires_at: u.expires_at }))
  return c.json({ ...cursorPage(list, c.req.query('cursor'), 20), counts: { unused: group('unused').length, used: group('used').length, expired: group('expired').length } })
})

function quoteItems(input: { items?: QuoteItem[] }) {
  if (!input.items?.length || input.items.length > 50) throw new Fail(400, 'INVALID_ARGUMENT', '请提供 1–50 个商品')
  for (const item of input.items) {
    if (typeof item.sku_id !== 'string' || !Number.isInteger(item.quantity) || item.quantity < 1 || item.quantity > 99) throw new Fail(400, 'INVALID_ARGUMENT', '商品或数量不合法')
  }
  return input.items.map((i) => ({ sku_id: i.sku_id, quantity: i.quantity }))
}

/** 价格试算（B-MKT-05）：after_coupon_cents 为“券后预估”（商品金额减全部优惠，不含运费），由服务端给出。 */
buyerRoutes.post('/pricing/quote', auth, async (c) => {
  const q = quote(quoteItems(await body<{ items?: QuoteItem[] }>(c)))
  return c.json({ ...q, after_coupon_cents: q.price.items_cents - q.price.shop_discount_cents - q.price.platform_discount_cents })
})

/* ---------------- 购物车（B-CART） ---------------- */

const maxQuantity = (available: number) => Math.min(10, Math.max(1, available))

function cartView(notice?: string): Cart & { notice?: string } {
  const lines: CartLine[] = cart.map((row) => {
    const found = sku(row.sku_id)!
    const invalid = found.product.status !== 'on_sale' ? 'off_shelf' : found.sku.stock.available <= 0 ? 'out_of_stock' : undefined
    const delta = found.sku.price_cents - row.price_at_add
    return {
      sku_id: row.sku_id,
      product_id: found.product.id,
      title: found.product.title,
      image: found.product.image,
      spec_label: specLabel(found.sku.spec),
      price_cents: found.sku.price_cents,
      price_changed_cents: delta !== 0 ? delta : undefined,
      quantity: row.quantity,
      max_quantity: maxQuantity(found.sku.stock.available),
      selected: !invalid && row.selected,
      stock_state: stockState(found.sku.stock),
      invalid_reason: invalid,
    }
  })
  const valid = lines.filter((l) => !l.invalid_reason)
  const shopOf = (l: CartLine) => product(l.product_id)!.shop_id
  const selected = valid.filter((l) => l.selected)
  const q = selected.length ? quote(selected.map((l) => ({ sku_id: l.sku_id, quantity: l.quantity }))) : undefined
  return {
    groups: [...new Set(valid.map(shopOf))].map((shopId) => {
      const shopLines = valid.filter((l) => shopOf(l) === shopId)
      const amount = shopLines.filter((l) => l.selected).reduce((s, l) => s + l.price_cents * l.quantity, 0)
      const t = couponTemplates.filter((x) => x.status === 'active' && x.shop_id === shopId).sort((a, b) => a.threshold_cents - b.threshold_cents)[0]
      const hint = t && (amount >= t.threshold_cents ? `已满足「${t.title}」` : `「${t.title}」还差 ¥${((t.threshold_cents - amount) / 100).toFixed(2)}`)
      return { shop: shopBrief(shopId), lines: shopLines, coupon_hint: hint }
    }),
    invalid: lines.filter((l) => l.invalid_reason),
    summary: { ...(q?.price ?? { items_cents: 0, shop_discount_cents: 0, platform_discount_cents: 0, shipping_cents: 0, payable_cents: 0 }), selected_count: selected.reduce((s, l) => s + l.quantity, 0) },
    notice,
  }
}

buyerRoutes.get('/cart', auth, (c) => c.json(cartView()))
buyerRoutes.get('/cart/count', auth, (c) => c.json({ count: cart.length }))

buyerRoutes.post('/cart/items', auth, async (c) => {
  const input = await body<{ sku_id?: string; quantity?: number }>(c)
  const quantity = input.quantity ?? 1
  if (!input.sku_id || !Number.isInteger(quantity) || quantity < 1 || quantity > 99) throw new Fail(400, 'INVALID_ARGUMENT', '商品或数量不合法')
  const found = sku(input.sku_id)
  if (!found || found.product.status !== 'on_sale') throw new Fail(422, 'ITEM_UNAVAILABLE', '商品已下架', { sku_ids: [input.sku_id] })
  if (found.sku.stock.available <= 0) throw new Fail(422, 'INVENTORY_INSUFFICIENT', '这个规格暂时缺货', { sku_ids: [input.sku_id] })
  const max = maxQuantity(found.sku.stock.available)
  const existing = cart.find((row) => row.sku_id === input.sku_id)
  if (!existing && cart.length >= 120) throw new Fail(422, 'CART_FULL', '购物车最多 120 种商品，先清理一下吧')
  const wanted = (existing?.quantity ?? 0) + quantity
  const next = Math.min(wanted, max)
  if (existing) Object.assign(existing, { quantity: next, selected: true })
  else cart.unshift({ sku_id: input.sku_id, quantity: next, selected: true, price_at_add: found.sku.price_cents, added_at: now() })
  return c.json({ count: cart.length, quantity: next, notice: next < wanted ? `最多可买 ${max} 件，已按上限加入` : undefined }, 201)
})

buyerRoutes.patch('/cart/items/:sku', auth, async (c) => {
  const row = cart.find((r) => r.sku_id === c.req.param('sku'))
  if (!row) throw new Fail(404, 'NOT_FOUND', '购物车里没有这件商品')
  const input = await body<{ quantity?: number; selected?: boolean; sku_id?: string }>(c)
  if (input.sku_id && input.sku_id !== row.sku_id) {
    const target = sku(input.sku_id)
    if (!target || target.product.id !== sku(row.sku_id)!.product.id) throw new Fail(400, 'INVALID_ARGUMENT', '只能换成同一商品的其他规格')
    if (target.sku.stock.available <= 0) throw new Fail(422, 'INVENTORY_INSUFFICIENT', '这个规格暂时缺货')
    const max = maxQuantity(target.sku.stock.available)
    const merged = cart.find((r) => r.sku_id === input.sku_id)
    if (merged) {
      merged.quantity = Math.min(max, merged.quantity + row.quantity)
      cart.splice(cart.indexOf(row), 1)
    } else {
      Object.assign(row, { sku_id: input.sku_id, quantity: Math.min(max, row.quantity), price_at_add: target.sku.price_cents })
    }
    return c.json(cartView(merged ? '已更换规格，并与购物车中相同规格合并' : '已更换规格'))
  }
  let notice: string | undefined
  if (input.quantity !== undefined) {
    if (!Number.isInteger(input.quantity) || input.quantity < 1) throw new Fail(400, 'INVALID_ARGUMENT', '数量至少为 1')
    const max = maxQuantity(sku(row.sku_id)!.sku.stock.available)
    row.quantity = Math.min(input.quantity, max)
    if (row.quantity < input.quantity) notice = `「${sku(row.sku_id)!.product.title}」最多可买 ${max} 件，已调整为 ${max} 件`
  }
  if (input.selected !== undefined) row.selected = input.selected
  return c.json(cartView(notice))
})

buyerRoutes.delete('/cart/items', auth, async (c) => {
  const input = await body<{ sku_ids?: string[] }>(c)
  if (!input.sku_ids?.length) throw new Fail(400, 'INVALID_ARGUMENT', '请选择要删除的商品')
  for (const id of input.sku_ids) {
    const index = cart.findIndex((r) => r.sku_id === id)
    if (index >= 0) cart.splice(index, 1)
  }
  return c.json(cartView())
})

buyerRoutes.post('/cart/select', auth, async (c) => {
  const input = await body<{ selected?: boolean; shop_id?: string }>(c)
  if (typeof input.selected !== 'boolean') throw new Fail(400, 'INVALID_ARGUMENT', '缺少 selected')
  for (const row of cart) if (!input.shop_id || sku(row.sku_id)!.product.shop_id === input.shop_id) row.selected = input.selected
  return c.json(cartView())
})

buyerRoutes.delete('/cart/invalid', auth, (c) => {
  const invalid = new Set(cartView().invalid.map((l) => l.sku_id))
  for (let i = cart.length - 1; i >= 0; i--) if (invalid.has(cart[i].sku_id)) cart.splice(i, 1)
  return c.json(cartView())
})

/* ---------------- 结算与下单（B-CHK） ---------------- */

buyerRoutes.post('/checkout/sessions', auth, async (c) => {
  const input = await body<{ source?: 'cart' | 'buy_now'; items?: QuoteItem[]; address_id?: string }>(c)
  let items: QuoteItem[]
  if (input.source === 'buy_now') {
    items = quoteItems(input)
    for (const item of items) {
      const found = sku(item.sku_id)
      if (!found || found.product.status !== 'on_sale') throw new Fail(422, 'ITEM_UNAVAILABLE', '商品已下架', { sku_ids: [item.sku_id] })
      if (found.sku.stock.available <= 0) throw new Fail(422, 'INVENTORY_INSUFFICIENT', '这个规格暂时缺货', { sku_ids: [item.sku_id] })
      const max = maxQuantity(found.sku.stock.available)
      if (item.quantity > max) throw new Fail(422, 'QUANTITY_EXCEEDED', `最多可买 ${max} 件`)
    }
  } else if (input.source === 'cart') {
    items = cartView().groups.flatMap((g) => g.lines.filter((l) => l.selected).map((l) => ({ sku_id: l.sku_id, quantity: l.quantity })))
  } else {
    throw new Fail(400, 'INVALID_ARGUMENT', 'source 只能是 cart 或 buy_now')
  }
  return c.json(checkoutView(createCheckout(items, input.source, input.address_id)), 201)
})

buyerRoutes.get('/checkout/sessions/:id', auth, (c) => c.json(checkoutView(getCheckout(c.req.param('id')))))

buyerRoutes.patch('/checkout/sessions/:id', auth, async (c) => {
  const input = await body<CheckoutPatch & { version?: string }>(c)
  if (!input.version) throw new Fail(400, 'INVALID_ARGUMENT', '缺少 version')
  if (input.remarks && Object.values(input.remarks).some((r) => r.length > 200)) throw new Fail(400, 'INVALID_ARGUMENT', '留言不能超过 200 字', { fields: { remark: '过长' } })
  return c.json(checkoutView(updateCheckout(c.req.param('id'), input.version, input)))
})

function tradeView(tradeNo: string) {
  const t = trade(tradeNo)
  return {
    trade_no: t.trade_no,
    pay_cents: t.pay_cents,
    pay_deadline: t.pay_deadline,
    status: t.status,
    orders: t.order_nos.map((no) => ({ order_no: no, shop_name: shop(order(no).shop_id).name, pay_cents: order(no).pay_cents })),
  }
}

function placedView(tradeNo: string) {
  const view = tradeView(tradeNo)
  return { trade_no: view.trade_no, orders: view.orders, pay_amount_cents: view.pay_cents, pay_deadline: view.pay_deadline }
}

buyerRoutes.post('/orders', auth, async (c) => {
  const key = c.req.header('Idempotency-Key')!
  const input = await body<{ checkout_session_id?: string; version?: string }>(c)
  if (!input.checkout_session_id || !input.version) throw new Fail(400, 'INVALID_ARGUMENT', '缺少结算信息')
  const fault = faults.place_order
  faults.place_order = undefined
  if (fault === 'timeout_before_commit') throw new Fail(504, 'OUTCOME_UNKNOWN', '下单结果暂时未知，正在确认', undefined, true)
  const t = placeOrder(input.checkout_session_id, input.version, key)
  if (fault === 'timeout_after_commit') throw new Fail(504, 'OUTCOME_UNKNOWN', '下单结果暂时未知，正在确认', undefined, true)
  return c.json(placedView(t.trade_no), 201)
})

buyerRoutes.get('/orders/by-request/:key', auth, (c) => {
  const tradeNo = tradeByIdempotency.get(c.req.param('key'))
  return c.json(tradeNo ? { status: 'created', trade: placedView(tradeNo) } : { status: 'not_found' })
})

/* ---------------- 支付（B-PAY） ---------------- */

const CHANNELS = [
  { id: 'mockpay_wallet', label: '模拟钱包', description: '余额支付，即时到账' },
  { id: 'mockpay_card', label: '模拟银行卡', description: '尾号 6612 的储蓄卡' },
]

buyerRoutes.get('/trades/:no/cashier', auth, (c) => {
  sweepExpired()
  const view = tradeView(c.req.param('no'))
  if (view.status === 'closed') throw new Fail(422, 'TRADE_CLOSED', '订单已超时关闭，库存与优惠券已释放', { trade_no: view.trade_no })
  if (view.status === 'paid') throw new Fail(422, 'TRADE_ALREADY_PAID', '订单已经支付过了', { trade_no: view.trade_no })
  return c.json({ ...view, channels: CHANNELS })
})

buyerRoutes.post('/trades/:no/payments', auth, async (c) => {
  const input = await body<{ channel?: string }>(c)
  if (!CHANNELS.some((ch) => ch.id === input.channel)) throw new Fail(400, 'INVALID_ARGUMENT', '请选择支付方式')
  const fault = faults.pay
  faults.pay = undefined
  const p = startPayment(c.req.param('no'), input.channel!)
  if (fault === 'timeout_after_commit') throw new Fail(504, 'OUTCOME_UNKNOWN', '支付通道响应超时，正在确认', undefined, true)
  return c.json({ trade_no: p.trade_no, status: p.status, payment_no: p.payment_no, redirect_url: `/api/buyer/v1/_mock/paychannel/${p.payment_no}` }, 201)
})

/** 支付结果：本地支付单仍在支付中、而通道已付款超过 4 秒（模拟环境缩短）时，主动查询通道补偿丢失的回调。 */
buyerRoutes.get('/trades/:no/payment-status', auth, (c) => {
  sweepExpired()
  const t = trade(c.req.param('no'))
  const latest = [...payments.values()].filter((p) => p.trade_no === t.trade_no).at(-1)
  if (latest?.status === 'paying' && Date.now() - (channelPaid.get(latest.payment_no) ?? Infinity) >= 4000) paymentSucceeded(latest.payment_no)
  const status = t.status === 'paid' ? 'succeeded' : t.status === 'closed' ? 'closed' : (latest?.status ?? 'created')
  return c.json({ trade_no: t.trade_no, status, payment_no: latest?.payment_no, pay_cents: t.pay_cents, first_order_no: t.order_nos[0] })
})

/* ---------------- 订单（B-ORD、B-LOG） ---------------- */

function aftersaleBadge(o: OrderRow): AftersaleBadge {
  if (aftersales.some((a) => a.order_no === o.order_no && ACTIVE_AS.includes(a.status))) return 'in_progress'
  const refunded = o.lines.filter((l) => l.refunded_cents > 0)
  if (!refunded.length) return 'none'
  return o.lines.every((l) => l.refunded_cents >= l.pay_cents) ? 'refunded' : 'partially_refunded'
}

const canReview = (o: OrderRow) => o.status === 'completed' && Date.now() - new Date(o.completed_at!).getTime() < 15 * 86400_000 && o.lines.some((l) => !l.reviewed)

function orderLine(o: OrderRow, l: OrderRow['lines'][number]): OrderLine & { aftersale_no?: string } {
  const active = aftersales.some((a) => a.line_id === l.id && ACTIVE_AS.includes(a.status))
  return {
    id: l.id,
    sku_id: l.sku_id,
    product_id: l.product_id,
    title: l.title,
    image: l.image,
    spec_label: l.spec_label,
    price_cents: l.price_cents,
    quantity: l.quantity,
    pay_cents: l.pay_cents,
    refundable: !active && eligibility(l.id).types.length > 0,
    reviewed: o.status !== 'completed' || l.reviewed,
    aftersale_no: aftersales.filter((a) => a.line_id === l.id).at(-1)?.as_no,
  }
}

function orderSummary(o: OrderRow): OrderSummary {
  const actions: OrderSummary['actions'] = []
  if (o.status === 'pending_payment') actions.push('pay', 'cancel')
  if (o.status === 'paid') actions.push('remind', 'aftersale', 'rebuy')
  if (o.status === 'shipped') actions.push('track', 'confirm', 'aftersale')
  if (o.status === 'completed') {
    if (canReview(o)) actions.push('review')
    actions.push('track', 'aftersale', 'rebuy', 'delete')
  }
  if (o.status === 'closed') actions.push('rebuy', 'delete')
  return {
    order_no: o.order_no,
    trade_no: o.trade_no,
    shop: shopBrief(o.shop_id),
    status: o.status,
    aftersale: aftersaleBadge(o),
    lines: o.lines.map((l) => orderLine(o, l)),
    pay_cents: o.pay_cents,
    created_at: o.created_at,
    pay_deadline: o.status === 'pending_payment' ? o.pay_deadline : undefined,
    actions,
  }
}

function mine(c: Context, orderNo: string) {
  const o = order(orderNo)
  if (o.buyer_id !== subject(c) || o.deleted) throw new Fail(404, 'NOT_FOUND', '订单不存在')
  return o
}

buyerRoutes.get('/orders', auth, (c) => {
  sweepExpired()
  const status = c.req.query('status') ?? 'all'
  const list = orders
    .filter((o) => o.buyer_id === subject(c) && !o.deleted)
    .filter((o) => status === 'all' || (status === 'to_review' ? canReview(o) : status === 'aftersale' ? aftersaleBadge(o) === 'in_progress' : o.status === status))
    .sort((a, b) => b.created_at.localeCompare(a.created_at))
  /** 同一交易单内待付款的多张店铺单合并为一个条目，统一付款。 */
  const entries: { key: string; trade_no: string; merged: boolean; pay_cents: number; pay_deadline?: string; orders: OrderSummary[] }[] = []
  for (const o of list) {
    const existing = o.status === 'pending_payment' ? entries.find((e) => e.merged && e.trade_no === o.trade_no) : undefined
    if (existing) existing.orders.push(orderSummary(o))
    else if (o.status === 'pending_payment') entries.push({ key: o.trade_no, trade_no: o.trade_no, merged: true, pay_cents: trade(o.trade_no).pay_cents, pay_deadline: o.pay_deadline, orders: [orderSummary(o)] })
    else entries.push({ key: o.order_no, trade_no: o.trade_no, merged: false, pay_cents: o.pay_cents, orders: [orderSummary(o)] })
  }
  return c.json(cursorPage(entries, c.req.query('cursor'), 10))
})

buyerRoutes.get('/orders/:no', auth, (c) => {
  sweepExpired()
  const o = mine(c, c.req.param('no'))
  const shopDiscount = o.discount_cents - o.platform_subsidy_cents
  const t = trade(o.trade_no)
  const detail: OrderDetail & { close_reason?: string; closed_at?: string; trade_pay_cents: number; trade_order_count: number } = {
    ...orderSummary(o),
    address: o.address,
    price: { items_cents: o.items_cents, shop_discount_cents: shopDiscount, platform_discount_cents: o.platform_subsidy_cents, shipping_cents: o.shipping_cents, payable_cents: o.pay_cents },
    discounts: o.lines.filter((l) => l.price_cents * l.quantity > l.pay_cents).map((l) => ({ label: l.title, amount_cents: l.price_cents * l.quantity - l.pay_cents })),
    remark: o.remark,
    paid_at: o.paid_at,
    shipped_at: o.shipped_at,
    completed_at: o.completed_at,
    auto_confirm_at: o.status === 'shipped' ? o.auto_confirm_at : undefined,
    shipment: o.shipment,
    timeline: o.timeline,
    close_reason: o.close_reason,
    closed_at: o.closed_at,
    trade_pay_cents: t.pay_cents,
    trade_order_count: t.order_nos.length,
  }
  return c.json(detail)
})

buyerRoutes.get('/orders/:no/tracking', auth, (c) => {
  const o = mine(c, c.req.param('no'))
  if (!o.shipment) throw new Fail(404, 'NOT_FOUND', '商家还没有发货，暂无物流信息')
  return c.json(o.shipment)
})

buyerRoutes.post('/orders/:no/cancel', auth, async (c) => {
  const o = mine(c, c.req.param('no'))
  const input = await body<{ reason?: string }>(c)
  closeTrade(o.trade_no, input.reason ? `买家取消：${input.reason.slice(0, 50)}` : '买家取消')
  return c.json(orderSummary(o))
})

buyerRoutes.post('/orders/:no/remind-ship', auth, (c) => {
  const o = mine(c, c.req.param('no'))
  if (o.status !== 'paid') throw new Fail(409, 'CONFLICT', '订单状态已变化，请刷新', { current_status: o.status })
  const last = remindedAt.get(o.order_no)
  if (last && Date.now() - last < 86400_000) throw new Fail(422, 'REMIND_TOO_FREQUENT', '今天已经提醒过商家了，明天可以再提醒')
  remindedAt.set(o.order_no, Date.now())
  return c.json({ reminded: true })
})

buyerRoutes.post('/orders/:no/confirm-receipt', auth, (c) => {
  const o = mine(c, c.req.param('no'))
  confirmReceipt(o.order_no)
  return c.json(orderSummary(o))
})

buyerRoutes.post('/orders/:no/rebuy', auth, (c) => {
  const o = mine(c, c.req.param('no'))
  const added: string[] = []
  const skipped: string[] = []
  for (const l of o.lines) {
    const found = sku(l.sku_id)!
    if (found.product.status !== 'on_sale' || found.sku.stock.available <= 0) {
      skipped.push(l.title)
      continue
    }
    const max = maxQuantity(found.sku.stock.available)
    const existing = cart.find((r) => r.sku_id === l.sku_id)
    if (existing) Object.assign(existing, { quantity: Math.min(max, existing.quantity + l.quantity), selected: true })
    else cart.unshift({ sku_id: l.sku_id, quantity: Math.min(max, l.quantity), selected: true, price_at_add: found.sku.price_cents, added_at: now() })
    added.push(l.title)
  }
  return c.json({ added, skipped, count: cart.length })
})

buyerRoutes.delete('/orders/:no', auth, (c) => {
  const o = mine(c, c.req.param('no'))
  if (o.status !== 'completed' && o.status !== 'closed') throw new Fail(409, 'CONFLICT', '只有已完成或已关闭的订单可以删除', { current_status: o.status })
  o.deleted = true
  return c.body(null, 204)
})

/* ---------------- 售后与评价（B-AS、B-REV） ---------------- */

function aftersaleView(a: (typeof aftersales)[number]): Aftersale & { merchant_claim?: string; ruling?: string; description?: string } {
  const { order: o, line } = lineOf(a.line_id)
  const actions: Aftersale['actions'] = []
  if (['requested', 'approved', 'returning'].includes(a.status)) actions.push('cancel')
  if (a.status === 'returning') actions.push('ship_return')
  if (a.status === 'rejected') actions.push('escalate')
  return {
    as_no: a.as_no,
    order_no: a.order_no,
    line: orderLine(o, line),
    shop: shopBrief(a.shop_id),
    type: a.type,
    status: a.status,
    reason: a.reason,
    description: a.description,
    quantity: a.quantity,
    amount_cents: a.amount_cents,
    created_at: a.created_at,
    deadline_at: ACTIVE_AS.includes(a.status) ? a.deadline_at : undefined,
    return_address: a.return_address,
    return_waybill: a.return_waybill,
    merchant_claim: a.merchant_claim,
    ruling: a.ruling,
    logs: [...a.logs].reverse(),
    actions,
  }
}

function mineAftersale(c: Context, asNo: string) {
  const a = aftersale(asNo)
  mine(c, a.order_no)
  return a
}

function mineLine(c: Context, lineId: string | undefined) {
  if (!lineId) throw new Fail(400, 'INVALID_ARGUMENT', '缺少 order_item_id')
  const found = lineOf(lineId)
  mine(c, found.order.order_no)
  return found
}

buyerRoutes.get('/aftersale/eligibility', auth, (c) => {
  const { order: o, line } = mineLine(c, c.req.query('order_item_id'))
  const active = aftersales.find((a) => a.line_id === line.id && ACTIVE_AS.includes(a.status))
  return c.json({ ...eligibility(line.id), line: orderLine(o, line), order_no: o.order_no, order_status: o.status, active_as_no: active?.as_no })
})

buyerRoutes.post('/aftersales', auth, async (c) => {
  const input = await body<{ order_item_id?: string; type?: AftersaleType; reason?: string; quantity?: number; amount_cents?: number; description?: string }>(c)
  const fields: Record<string, string> = {}
  if (input.type !== 'refund_only' && input.type !== 'return_refund') fields.type = '请选择售后类型'
  if (!input.reason) fields.reason = '请选择原因'
  if (!Number.isInteger(input.quantity) || input.quantity! < 1) fields.quantity = '数量不合法'
  if (!Number.isInteger(input.amount_cents)) fields.amount_cents = '金额不合法'
  if ((input.description ?? '').length > 500) fields.description = '说明不能超过 500 字'
  if (Object.keys(fields).length) throw new Fail(400, 'INVALID_ARGUMENT', '请检查售后信息', { fields })
  const { line } = mineLine(c, input.order_item_id)
  const row = createAftersale({ order_item_id: line.id, type: input.type!, reason: input.reason!, quantity: input.quantity!, amount_cents: input.amount_cents!, description: input.description?.trim() || undefined })
  return c.json(aftersaleView(row), 201)
})

buyerRoutes.get('/aftersales', auth, (c) => {
  const status = c.req.query('status') ?? 'all'
  const list = aftersales
    .filter((a) => order(a.order_no).buyer_id === subject(c))
    .filter((a) => status === 'all' || (status === 'active' ? ACTIVE_AS.includes(a.status) : !ACTIVE_AS.includes(a.status)))
    .sort((a, b) => b.created_at.localeCompare(a.created_at))
    .map(aftersaleView)
  return c.json(cursorPage(list, c.req.query('cursor'), 10))
})

buyerRoutes.get('/aftersales/:no', auth, (c) => c.json(aftersaleView(mineAftersale(c, c.req.param('no')))))

buyerRoutes.post('/aftersales/:no/return-shipment', auth, async (c) => {
  const a = mineAftersale(c, c.req.param('no'))
  const input = await body<{ carrier?: string; waybill_no?: string }>(c)
  if (!input.carrier || !/^[A-Za-z0-9]{8,20}$/.test(input.waybill_no ?? '')) throw new Fail(400, 'INVALID_ARGUMENT', '请选择快递公司并填写 8–20 位运单号', { fields: { waybill_no: '格式不正确' } })
  aftersaleOps.shipReturn(a, `${input.carrier} ${input.waybill_no}`)
  return c.json(aftersaleView(a))
})

buyerRoutes.post('/aftersales/:no/cancel', auth, (c) => {
  const a = mineAftersale(c, c.req.param('no'))
  aftersaleOps.cancel(a)
  return c.json(aftersaleView(a))
})

buyerRoutes.post('/aftersales/:no/escalate', auth, async (c) => {
  const a = mineAftersale(c, c.req.param('no'))
  const input = await body<{ note?: string }>(c)
  if (!input.note?.trim() || input.note.length > 500) throw new Fail(400, 'INVALID_ARGUMENT', '请说明申请平台介入的理由（500 字以内）', { fields: { note: '必填' } })
  aftersaleOps.escalate(a, input.note.trim())
  return c.json(aftersaleView(a))
})

buyerRoutes.get('/reviews/eligibility', auth, (c) => {
  const { order: o, line } = mineLine(c, c.req.query('order_item_id'))
  const deadline = o.completed_at ? new Date(new Date(o.completed_at).getTime() + 15 * 86400_000).toISOString() : undefined
  return c.json({ line: orderLine(o, line), order_no: o.order_no, shop: shopBrief(o.shop_id), allowed: o.status === 'completed' && !line.reviewed && Boolean(deadline && deadline > now()), reviewed: line.reviewed, deadline, submission_available: true })
})

buyerRoutes.post('/reviews', auth, async (c) => {
  const input = await body<{ order_item_id?: string; rating?: number; content?: string; anonymous?: boolean }>(c)
  if (!Number.isInteger(input.rating) || input.rating! < 1 || input.rating! > 5) throw new Fail(400, 'INVALID_ARGUMENT', '请先打分', { fields: { rating: '必填' } })
  const content = input.content?.trim() ?? ''
  if (content.length < 5 || content.length > 500) throw new Fail(400, 'INVALID_ARGUMENT', '评价内容需 5–500 字', { fields: { content: '长度不符' } })
  const { order: o, line } = mineLine(c, input.order_item_id)
  if (!canReview(o) && !line.reviewed) throw new Fail(422, 'REVIEW_NOT_ALLOWED', '订单完成后 15 天内可以评价')
  if (line.reviewed) throw new Fail(409, 'REVIEW_EXISTS', '这件商品已经评价过了')
  line.reviewed = true
  const author = input.anonymous ? '匿名用户' : accounts.find((a) => a.subject === subject(c))!.nickname
  const row = { id: nextId('RV'), product_id: line.product_id, line_id: line.id, rating: input.rating!, content, spec: line.spec_label, author, created_at: now(), images: [] }
  reviews.unshift(row)
  return c.json({ id: row.id, status: 'published' }, 201)
})

/* ---------------- 秒杀（B-FS） ---------------- */

buyerRoutes.get('/flash-sales', (c) => c.json({ sessions: flashView(viewer(c)), server_time: now() }))
buyerRoutes.get('/flash-sales/reservations/:id', auth, (c) => c.json(reservation(subject(c), c.req.param('id'))))
buyerRoutes.post('/flash-sales/:id/tokens', auth, async (c) => {
  const input = await body<{ address_id?: string }>(c)
  return c.json(issueFlashToken(subject(c), c.req.param('id'), input.address_id), 201)
})
buyerRoutes.post('/flash-sales/:id/orders', auth, async (c) => {
  const input = await body<{ token?: string }>(c)
  if (!input.token) throw new Fail(400, 'INVALID_ARGUMENT', '缺少抢购令牌')
  return c.json(submitFlash(subject(c), c.req.param('id'), input.token), 202)
})

/* ---------------- 消息与个人中心（B-MSG、B-ME） ---------------- */

buyerRoutes.get('/messages', auth, (c) => {
  const type = c.req.query('type') ?? 'all'
  const list = messages.filter((m) => type === 'all' || m.type === type)
  return c.json({ ...cursorPage(list, c.req.query('cursor'), 20), unread: messages.filter((m) => !m.read).length })
})

buyerRoutes.post('/messages/read', auth, async (c) => {
  const input = await body<{ ids?: string[]; all?: boolean; type?: string }>(c)
  if (!input.all && !input.ids?.length) throw new Fail(400, 'INVALID_ARGUMENT', '请指定要标记的消息')
  for (const m of messages) if (input.all ? !input.type || input.type === 'all' || m.type === input.type : input.ids!.includes(m.id)) m.read = true
  return c.json({ unread: messages.filter((m) => !m.read).length })
})

/** 用户通知流（简化）：未读数或待确认预览数变化时推送 counts 事件，顶栏铃铛据此刷新。 */
buyerRoutes.get('/events', auth, (c) => {
  const who = subject(c)
  let seq = Number(c.req.header('Last-Event-ID') ?? 0)
  return streamSSE(c, async (stream) => {
    let last = ''
    while (!stream.aborted) {
      const unread = messages.filter((m) => !m.read).length
      const pending = [...proposals.values()].filter((p) => p.owner === who && p.status === 'pending').length
      const state = `${unread}:${pending}:${messages.length}`
      if (state !== last) {
        last = state
        seq += 1
        await stream.writeSSE({ id: String(seq), event: 'counts', data: JSON.stringify({ type: 'counts', unread_messages: unread, pending_proposals: pending }) })
      }
      await stream.sleep(2000)
    }
  })
})

buyerRoutes.get('/me/overview', auth, (c) => {
  sweepExpired()
  const who = subject(c)
  const mineOrders = orders.filter((o) => o.buyer_id === who && !o.deleted)
  return c.json({
    profile: profile(who),
    order_counts: {
      pending_payment: new Set(mineOrders.filter((o) => o.status === 'pending_payment').map((o) => o.trade_no)).size,
      paid: mineOrders.filter((o) => o.status === 'paid').length,
      shipped: mineOrders.filter((o) => o.status === 'shipped').length,
      to_review: mineOrders.filter(canReview).length,
      aftersale: aftersales.filter((a) => order(a.order_no).buyer_id === who && ACTIVE_AS.includes(a.status)).length,
    },
    coupon_count: userCoupons.filter((u) => u.status === 'unused').length,
    favorite_count: favorites.size,
    history_count: history.length,
    unread_messages: messages.filter((m) => !m.read).length,
    pending_proposals: [...proposals.values()].filter((p) => p.owner === who && p.status === 'pending').length,
  })
})
