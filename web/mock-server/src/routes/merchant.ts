import { posix } from 'node:path'
import type { Context } from 'hono'
import { Hono } from 'hono'
import { streamSSE } from 'hono/streaming'
import type {
  AftersaleAdvice,
  AftersaleBadge,
  CouponKind,
  FlashRegistration,
  InventoryRow,
  LedgerEntry,
  MerchantAftersaleRow,
  MerchantOrderDetail,
  MerchantOrderRow,
  MerchantProductEdit,
  MerchantProductRow,
  MerchantReviewRow,
  OnboardingApplication,
  ShopCouponRow,
  ShopStaff,
  StaffRole,
  StockLedgerEntry,
} from '@cartpilot/contracts'
import { issueToken, requireAuth } from '../auth'
import { Fail, body, cursorPage, imageIdempotency, paginate, pageParams } from '../http'
import { agentState, automations } from '../store/agent'
import { categories, product, products, shop, shops, sku, specLabel, type ProductRow, type SkuRow } from '../store/catalog'
import {
  ACTIVE_AS,
  aftersale,
  aftersaleOps,
  aftersales,
  applications,
  couponTemplates,
  flashRegistrations,
  ledger,
  ledgerEntries,
  lineOf,
  merchantAccounts,
  nextId,
  now,
  order,
  orders,
  requestWithdrawal,
  reviews,
  shipOrder,
  shopEvents,
  withdrawals,
  type AftersaleRow,
  type ApplicationRow,
  type OrderRow,
} from '../store/trade'
import {
  PERMISSIONS,
  captchas,
  categoryAttributes,
  couponScopes,
  currentShop,
  dailyStat,
  draftSuggestions,
  draftTasks,
  licenseObjects,
  exportTasks,
  merchantNotes,
  newCaptcha,
  pendingRevisions,
  permissionsOf,
  platformNotices,
  priceLogs,
  productImages,
  productShippingTemplate,
  productStat,
  pushMerchantMessage,
  readMessages,
  receiverPhones,
  registrationSessions,
  returnAddresses,
  revealAudits,
  shanghaiDate,
  shippingTemplates,
  shopMessages,
  shopProfiles,
  staffAccounts,
  statements,
  uploadedObjects,
  type ShippingTemplateRow,
} from '../store/merchant-extra'
import { agentRoutes } from './agent'
import { aftersaleInsight, overdueRisk, restockInsight, shipDeadline, shipInsight, slowInsight } from '../store/merchant-insight'

/** 商家网关 /api/merchant/v1（docs/platform/05）。员工身份来自令牌，店铺与角色来自“选择店铺”后的会话。 */
export const merchantRoutes = new Hono<{ Variables: { uploadOwner: { staffId: string; shopId: string } } }>()

const yuan = (cents: number) => `¥${(cents / 100).toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`
const text = (value: unknown, field: string, max = 200) => {
  if (typeof value !== 'string' || !value.trim()) throw new Fail(400, 'INVALID_ARGUMENT', `请填写${field}`, { fields: { [field]: '必填' } })
  if (value.length > max) throw new Fail(400, 'INVALID_ARGUMENT', `${field}不能超过 ${max} 字`, { fields: { [field]: '过长' } })
  return value.trim()
}
const int = (value: unknown, field: string, min: number, max: number) => {
  if (typeof value !== 'number' || !Number.isInteger(value) || value < min || value > max) throw new Fail(400, 'INVALID_ARGUMENT', `${field}应为 ${min}–${max} 之间的整数`, { fields: { [field]: '超出范围' } })
  return value
}

/* ---------------- 身份与权限 ---------------- */

function staffOf(c: Context) {
  const id = c.get('subject' as never) as string
  const found = staffAccounts.find((s) => s.id === id)
  if (!found) throw new Fail(401, 'UNAUTHENTICATED', '请先登录')
  return found
}

/** 当前员工、店铺与角色；未选择店铺时拒绝。 */
function who(c: Context) {
  const staff = staffOf(c)
  const shopId = currentShop.get(staff.id)
  const membership = staff.memberships.find((m) => m.shop_id === shopId)
  if (!shopId || !membership) throw new Fail(403, 'SHOP_NOT_SELECTED', '请先选择要管理的店铺')
  return { staff, shopId, role: membership.role }
}

function need(c: Context, permission: string) {
  const me = who(c)
  if (!PERMISSIONS[permission].includes(me.role)) throw new Fail(403, 'PERMISSION_DENIED', '当前角色没有这项操作的权限', { permission })
  return me
}

/** 演示用：响应头带出验证码文本，方便自动化验证；真实网关不会返回。 */
merchantRoutes.get('/auth/captcha', (c) => {
  const captcha = newCaptcha()
  c.header('X-Mock-Captcha-Code', captchas.get(captcha.captcha_id)!.code)
  return c.json(captcha)
})

merchantRoutes.post('/auth/sessions', async (c) => {
  const input = await body<{ account?: string; password?: string; captcha_id?: string; captcha_code?: string }>(c)
  const captcha = captchas.get(input.captcha_id ?? '')
  captchas.delete(input.captcha_id ?? '')
  if (!captcha || captcha.expires < Date.now()) throw new Fail(422, 'CAPTCHA_EXPIRED', '验证码已过期，请换一张')
  if (captcha.code !== (input.captcha_code ?? '').trim().toUpperCase()) throw new Fail(422, 'CAPTCHA_INVALID', '验证码不正确，请换一张重新输入')
  const staff = staffAccounts.find((s) => s.account === input.account && s.password === input.password)
  if (!staff) throw new Fail(422, 'CREDENTIALS_INVALID', '账号或密码不正确')
  staff.last_login_at = now()
  currentShop.delete(staff.id)
  return c.json({
    session: issueToken('merchant', staff.id),
    staff: { id: staff.id, name: staff.name },
    shops: staff.memberships.map((m) => ({ id: m.shop_id, name: shop(m.shop_id).name, role: m.role })),
  }, 201)
})

merchantRoutes.use('/*', async (c, next) => {
  const path = c.req.path
  if (path.endsWith('/auth/captcha') || (path.endsWith('/auth/sessions') && c.req.method === 'POST') || (path.includes('/uploads/objects/') && c.req.method === 'GET')) return next()
  return requireAuth('merchant')(c, next)
})

merchantRoutes.post('/auth/sessions/shop', async (c) => {
  const staff = staffOf(c)
  const input = await body<{ shop_id?: string }>(c)
  const membership = staff.memberships.find((m) => m.shop_id === input.shop_id)
  if (!membership) throw new Fail(403, 'PERMISSION_DENIED', '你不是这家店铺的员工')
  if (shop(membership.shop_id).status !== 'active') throw new Fail(422, 'SHOP_FROZEN', '店铺已被冻结，暂时无法管理')
  currentShop.set(staff.id, membership.shop_id)
  return c.json({ session: issueToken('merchant', staff.id), shop_id: membership.shop_id, role: membership.role })
})

merchantRoutes.delete('/auth/sessions/current', (c) => {
  currentShop.delete(staffOf(c).id)
  return c.body(null, 204)
})

merchantRoutes.get('/me', (c) => {
  const { staff, shopId, role } = who(c)
  const row = shop(shopId)
  return c.json({
    staff: { id: staff.id, name: staff.name, role },
    shop: { id: row.id, name: row.name, wordmark: row.wordmark, status: row.status === 'active' ? 'active' : 'frozen' },
    shops: staff.memberships.map((m) => ({ id: m.shop_id, name: shop(m.shop_id).name, role: m.role })),
    permissions: permissionsOf(role),
  })
})

/** 登录后未选店铺时使用：返回员工信息与可选店铺（入驻页、店铺选择页）。 */
merchantRoutes.get('/me/staff', (c) => {
  const staff = staffOf(c)
  return c.json({ id: staff.id, name: staff.name, shops: staff.memberships.map((m) => ({ id: m.shop_id, name: shop(m.shop_id).name, role: m.role })), current_shop_id: currentShop.get(staff.id) })
})

/* ---------------- 入驻 ---------------- */

function application(c: Context, id: string) {
  const row = applications.find((a) => a.id === id && a.applicant === staffOf(c).id)
  if (!row) throw new Fail(404, 'NOT_FOUND', '入驻申请不存在')
  return row
}

const toApplication = ({ risk_flags: _r, applicant: _a, ...rest }: ApplicationRow): OnboardingApplication => rest

const APPLICATION_FIELDS = ['entity_type', 'entity_name', 'credit_code', 'legal_person', 'contact_name', 'contact_phone', 'shop_name', 'categories', 'license_images'] as const

merchantRoutes.get('/onboarding/applications/current', (c) => {
  const row = applications.find((a) => a.applicant === staffOf(c).id)
  return c.json({ application: row ? toApplication(row) : null })
})

merchantRoutes.post('/onboarding/applications', async (c) => {
  const staff = staffOf(c)
  if (applications.some((a) => a.applicant === staff.id)) throw new Fail(409, 'CONFLICT', '你已经有一份入驻申请，请继续填写')
  const input = await body<Partial<OnboardingApplication>>(c)
  if (input.entity_type !== 'company' && input.entity_type !== 'individual') throw new Fail(400, 'INVALID_ARGUMENT', '请选择主体类型', { fields: { entity_type: '必填' } })
  const row: ApplicationRow = {
    id: nextId('APP'),
    status: 'draft',
    version: 1,
    entity_type: input.entity_type,
    entity_name: text(input.entity_name, '主体名称', 60),
    credit_code: text(input.credit_code, '统一社会信用代码', 18).toUpperCase(),
    legal_person: text(input.legal_person, '法定代表人', 20),
    contact_name: text(input.contact_name, '联系人', 20),
    contact_phone: text(input.contact_phone, '联系电话', 20),
    shop_name: '',
    categories: [],
    license_images: [],
    risk_flags: [],
    applicant: staff.id,
  }
  applications.push(row)
  return c.json(toApplication(row), 201)
})

merchantRoutes.put('/onboarding/applications/:id', async (c) => {
  const row = application(c, c.req.param('id'))
  const input = await body<Partial<OnboardingApplication>>(c)
  if (row.status !== 'draft' && row.status !== 'rejected') throw new Fail(409, 'CONFLICT', '申请正在审核或已通过，不能修改', { current_status: row.status })
  if (input.version !== row.version) throw new Fail(412, 'VERSION_MISMATCH', '申请已在其他地方修改，请刷新后再保存', { current_version: row.version })
  if (input.categories?.some((id) => !categories.some((cat) => cat.id === id))) throw new Fail(400, 'INVALID_ARGUMENT', '经营类目不存在', { fields: { categories: '不存在' } })
  for (const image of input.license_images ?? []) assertImage(image)
  for (const field of APPLICATION_FIELDS) if (input[field] !== undefined) Object.assign(row, { [field]: input[field] })
  row.credit_code = row.credit_code.toUpperCase()
  row.version += 1
  return c.json(toApplication(row))
})

merchantRoutes.post('/onboarding/applications/:id/submit', async (c) => {
  const row = application(c, c.req.param('id'))
  const input = await body<{ version?: number }>(c)
  if (input.version !== row.version) throw new Fail(412, 'VERSION_MISMATCH', '申请已在其他地方修改，请刷新后再提交', { current_version: row.version })
  if (row.status !== 'draft' && row.status !== 'rejected') throw new Fail(409, 'CONFLICT', '申请已提交', { current_status: row.status })
  const missing: Record<string, string> = {}
  if (!/^[0-9A-HJ-NPQRTUWXY]{2}\d{6}[0-9A-HJ-NPQRTUWXY]{10}$/.test(row.credit_code)) missing.credit_code = '统一社会信用代码应为 18 位'
  if (!row.shop_name) missing.shop_name = '请填写店铺名称'
  if (row.categories.length === 0) missing.categories = '至少选择一个经营类目'
  if (row.license_images.length === 0) missing.license_images = '请上传营业执照'
  if (Object.keys(missing).length) throw new Fail(400, 'INVALID_ARGUMENT', Object.values(missing)[0], { fields: missing })
  if (applications.some((a) => a.id !== row.id && a.credit_code === row.credit_code && (a.status === 'pending_review' || a.status === 'approved'))) {
    throw new Fail(422, 'CREDIT_CODE_TAKEN', '该统一社会信用代码已有有效店铺或正在审核的申请')
  }
  row.status = 'pending_review'
  row.reject_reason = undefined
  row.submitted_at = now()
  row.version += 1
  return c.json(toApplication(row))
})

/* ---------------- 上传（预签名，模拟对象存储） ---------------- */

const IMAGE_TYPES: Record<string, number[]> = { 'image/jpeg': [0xff, 0xd8, 0xff], 'image/png': [0x89, 0x50, 0x4e, 0x47], 'image/webp': [0x52, 0x49, 0x46, 0x46] }
const OBJECT_URL = '/api/merchant/v1/uploads/objects/'

merchantRoutes.post('/onboarding/licenses', async (c) => {
  const type = c.req.header('Content-Type') ?? ''
  const bytes = new Uint8Array(await c.req.arrayBuffer())
  if (!bytes.length || bytes.length > 5 * 1024 * 1024) throw new Fail(422, 'UPLOAD_TOO_LARGE', '图片大小不合法')
  if (!IMAGE_TYPES[type]?.every((b, i) => bytes[i] === b)) throw new Fail(422, 'UPLOAD_TYPE_INVALID', '文件内容不是声明的图片格式')
  const key = crypto.randomUUID()
  licenseObjects.set(key, { staff: staffOf(c).id, content_type: type, base64: Buffer.from(bytes).toString('base64') })
  return c.json({ key }, 201)
})

merchantRoutes.get('/onboarding/licenses/:key', (c) => {
  const row = licenseObjects.get(c.req.param('key'))
  if (!row || row.staff !== staffOf(c).id) throw new Fail(404, 'NOT_FOUND', '资质图片不存在')
  return c.json({ content_type: row.content_type, base64: row.base64 })
})

merchantRoutes.use('/uploads/*', async (c, next) => {
  if (c.req.method === 'GET') return next()
  const { staff, role, shopId } = who(c)
  if (shop(shopId).status !== 'active' || !['products.edit', 'shop.manage'].some((p) => PERMISSIONS[p].includes(role))) {
    throw new Fail(403, 'PERMISSION_DENIED', '当前店铺或角色不能上传图片')
  }
  c.set('uploadOwner', { staffId: staff.id, shopId })
  return imageIdempotency(c, next, `merchant:${staff.id}:${shopId}`)
})

merchantRoutes.post('/uploads/presign', async (c) => {
  const { staffId, shopId } = c.get('uploadOwner')
  const input = await body<{ content_type?: string; size?: number }>(c)
  if (!input.content_type || !Object.hasOwn(IMAGE_TYPES, input.content_type)) throw new Fail(422, 'UPLOAD_TYPE_INVALID', '只支持 JPG、PNG、WebP 图片')
  if (typeof input.size !== 'number' || !Number.isInteger(input.size) || input.size <= 0 || input.size > 5 * 1024 * 1024) throw new Fail(422, 'UPLOAD_TOO_LARGE', '图片不能超过 5 MB')
  const key = shopId + '-' + crypto.randomUUID().replaceAll('-', '')
  uploadedObjects.set(key, { content_type: input.content_type, size: input.size, shop_id: shopId, staff_id: staffId, expires: Date.now() + 300_000 })
  return c.json({ object_key: key, upload_url: `/api/merchant/v1/uploads/content/${key}`, method: 'PUT', headers: { 'Content-Type': input.content_type }, url: OBJECT_URL + key }, 201)
})

merchantRoutes.put('/uploads/content/:key', async (c) => {
  const { staffId, shopId } = c.get('uploadOwner')
  const row = uploadedObjects.get(c.req.param('key'))
  if (!row || row.shop_id !== shopId || row.staff_id !== staffId || row.expires <= Date.now()) throw new Fail(404, 'NOT_FOUND', '上传地址无效')
  const bytes = new Uint8Array(await c.req.arrayBuffer())
  if (row.bytes) throw new Fail(409, 'CONFLICT', '图片已经写入')
  if (bytes.length !== row.size || c.req.header('Content-Type') !== row.content_type || !IMAGE_TYPES[row.content_type].every((b, i) => bytes[i] === b)) {
    throw new Fail(422, 'UPLOAD_INVALID', '图片内容、大小或格式与上传申请不符')
  }
  row.bytes = bytes
  row.expires = Date.now() + 86_400_000
  return c.json({ object_key: c.req.param('key'), size: bytes.length }, 201)
})

merchantRoutes.get('/uploads/objects/:key', (c) => {
  const row = uploadedObjects.get(c.req.param('key'))
  if (!row?.bytes) throw new Fail(404, 'NOT_FOUND', '文件不存在')
  return c.body(row.bytes.slice().buffer, 200, { 'Content-Type': row.content_type, 'Cache-Control': 'public, max-age=31536000, immutable' })
})

/** 图片引用：目录内置图片键，或已上传成功的对象 URL（保存时服务端校验对象存在）。 */
function assertImage(image: string, shopId?: string) {
  if (shopId) {
    const row = image.startsWith(OBJECT_URL) ? uploadedObjects.get(image.slice(OBJECT_URL.length)) : undefined
    if (row?.bytes && row.shop_id === shopId) return
    if (/^(?:[A-Za-z0-9_-]+|placeholder\/[A-Za-z0-9_-]+|(?:img\/|\/products\/|\/media\/)(?:[A-Za-z0-9_-]+\/)*[A-Za-z0-9_.-]+\.(?:jpe?g|png|webp))$/i.test(image)) return
    if (/^https?:\/\//i.test(image) && !/[\\\s]/.test(image) && URL.canParse(image)) {
      const url = new URL(image)
      try {
        const decoded = decodeURIComponent(url.pathname)
        const path = posix.normalize('/' + decoded)
        if (!url.username && !url.password && !/[%\\]/.test(decoded) && path !== '/api' && !path.startsWith('/api/')) return
      } catch (error) {
        if (!(error instanceof URIError)) throw error
      }
    }
    throw new Fail(400, 'INVALID_ARGUMENT', '请选择本店已上传的图片或有效的历史图片')
  }
  const key = image.startsWith(OBJECT_URL) ? image.slice(OBJECT_URL.length) : undefined
  if (key ? !uploadedObjects.get(key)?.bytes : !/^[a-z-]+$/.test(image)) throw new Fail(422, 'IMAGE_NOT_FOUND', '有图片没有上传成功，请重新上传', { image })
}

/* ---------------- 工作台 ---------------- */

const shopOrders = (shopId: string) => orders.filter((o) => o.shop_id === shopId)
const shopProducts = (shopId: string) => products.filter((p) => p.shop_id === shopId)
const lowSkus = (shopId: string) => shopProducts(shopId).filter((p) => p.status === 'on_sale').flatMap((p) => p.skus.filter((s) => s.stock.available <= s.stock.alert_threshold))
const dayFraction = () => ((Date.now() + 8 * 3600_000) % 86400_000) / 86400_000

merchantRoutes.get('/dashboard/today', (c) => {
  const { shopId } = need(c, 'dashboard.view')
  const fraction = dayFraction()
  const t = dailyStat(shopId, shanghaiDate(), fraction)
  const y = dailyStat(shopId, shanghaiDate(1), fraction)
  const change = (a: number, b: number) => (b === 0 ? 0 : Number(((a - b) / b).toFixed(4)))
  const conversion = (s: { orders: number; visitors: number }) => (s.visitors === 0 ? 0 : Number((s.orders / s.visitors).toFixed(4)))
  return c.json({
    today: {
      pay_cents: t.pay_cents,
      orders: t.orders,
      visitors: t.visitors,
      conversion: conversion(t),
      compare: { pay_cents: change(t.pay_cents, y.pay_cents), orders: change(t.orders, y.orders), visitors: change(t.visitors, y.visitors), conversion: change(conversion(t), conversion(y)) },
    },
    trend: Array.from({ length: 14 }, (_, i) => {
      const s = dailyStat(shopId, shanghaiDate(13 - i), i === 13 ? fraction : 1)
      return { date: s.date, pay_cents: s.pay_cents, orders: s.orders }
    }),
    notices: platformNotices,
    updated_at: now(),
  })
})

merchantRoutes.get('/dashboard/todos', (c) => {
  const { shopId, role } = need(c, 'dashboard.view')
  const list = shopOrders(shopId)
  const can = (permission: string) => PERMISSIONS[permission].includes(role)
  const mineAs = aftersales.filter((a) => a.shop_id === shopId)
  const todos = [
    can('orders.view') && { key: 'to_ship', label: '待发货', count: list.filter((o) => o.status === 'paid').length, link: '/orders?status=paid', urgent: false },
    can('orders.view') && { key: 'ship_overdue', label: '即将超时发货', count: list.filter(overdueRisk).length, link: '/orders?status=paid&overdue=1', urgent: true },
    can('aftersale.view') && { key: 'aftersale', label: '待处理售后', count: mineAs.filter((a) => a.status === 'requested' || a.status === 'returned').length, link: '/aftersale', urgent: mineAs.some((a) => a.status === 'requested' && a.deadline_at && new Date(a.deadline_at).getTime() - Date.now() < 12 * 3600_000) },
    can('inventory.view') && { key: 'stock_low', label: '库存预警', count: lowSkus(shopId).length, link: '/inventory?low_only=1', urgent: false },
    can('products.view') && { key: 'rejected', label: '审核驳回', count: shopProducts(shopId).filter((p) => p.status === 'rejected').length, link: '/products?status=rejected', urgent: false },
    can('finance.view') && { key: 'withdraw_review', label: '提现审核中', count: withdrawals.filter((w) => w.shop_id === shopId && w.status === 'pending_review').length, link: '/finance?tab=withdrawals', urgent: false },
  ].filter(Boolean)
  return c.json({ todos })
})

/**
 * 主动提示（M-AG-07）：工作台汇总四类，订单、售后、库存、商品页各看自己那一类。
 * 每类同时要求对应页面的查看权限与经营助手权限；助手不可用时与对话一样返回 503。
 */
const INSIGHTS = {
  ship: { permission: 'orders.view', build: shipInsight },
  aftersale: { permission: 'aftersale.view', build: aftersaleInsight },
  restock: { permission: 'inventory.view', build: restockInsight },
  slow: { permission: 'products.view', build: slowInsight },
} as const
type InsightKind = keyof typeof INSIGHTS
const PAGE_INSIGHTS: Record<string, InsightKind[]> = { dashboard: ['ship', 'aftersale', 'restock', 'slow'], orders: ['ship'], aftersale: ['aftersale'], inventory: ['restock'], products: ['slow'] }

merchantRoutes.get('/agent/insights', (c) => {
  const { shopId, role } = need(c, 'assistant.use')
  const kinds = PAGE_INSIGHTS[c.req.query('page') ?? '']
  if (!kinds) throw new Fail(400, 'INVALID_ARGUMENT', 'page 只能是 dashboard、orders、aftersale、inventory 或 products')
  if (!agentState.available) throw new Fail(503, 'DEGRADED', '助手暂时不可用，其他功能不受影响', { feature: 'agent' })
  const items = kinds.filter((k) => PERMISSIONS[INSIGHTS[k].permission].includes(role)).flatMap((k) => INSIGHTS[k].build(shopId) ?? [])
  return c.json({ items })
})

/* ---------------- 类目 ---------------- */

/** 类目与属性模板是平台公开信息；入驻阶段尚无店铺也需要读取。 */
merchantRoutes.get('/categories', (c) => {
  staffOf(c)
  return c.json({ items: categories.map((cat) => ({ id: cat.id, name: cat.name, attributes: categoryAttributes[cat.id] })) })
})

/* ---------------- 商品 ---------------- */

function ownProduct(shopId: string, id: string) {
  const row = product(id)
  if (!row || row.shop_id !== shopId) throw new Fail(404, 'NOT_FOUND', '商品不存在')
  return row
}

function productRow(p: ProductRow): MerchantProductRow & { pending_review: boolean; sku_count: number } {
  const prices = p.skus.map((s) => s.price_cents)
  const min = Math.min(...prices)
  const max = Math.max(...prices)
  return {
    id: p.id,
    title: p.title,
    image: p.image,
    category: categories.find((cat) => cat.id === p.category_id)!.name,
    price_range: min === max ? yuan(min) : `${yuan(min)} – ${yuan(max)}`,
    stock: p.skus.reduce((s, x) => s + x.stock.available, 0),
    sales: p.sales,
    status: p.status,
    reject_reason: p.reject_reason,
    updated_at: p.updated_at,
    pending_review: pendingRevisions.has(p.id),
    sku_count: p.skus.length,
  }
}

function productEdit(p: ProductRow): MerchantProductEdit & { reject_reason?: string; pending_review?: { title: string; category_id: string; submitted_at: string } } {
  const revision = pendingRevisions.get(p.id)
  return {
    id: p.id,
    version: p.version,
    title: p.title,
    brand: p.brand,
    category_id: p.category_id,
    subtitle: p.subtitle,
    description: p.description,
    images: productImages.get(p.id) ?? [p.image],
    attributes: p.attributes,
    spec_dims: p.spec_dims.map((name) => ({ name, values: [...new Set(p.skus.map((s) => s.spec[name]))] })),
    skus: p.skus.map((s) => ({ id: s.id, spec: s.spec, price_cents: s.price_cents, stock: s.stock.available, code: s.code })),
    shipping_template_id: productShippingTemplate.get(p.id)!,
    status: p.status,
    reject_reason: p.reject_reason,
    pending_review: revision && { title: revision.title, category_id: revision.category_id, submitted_at: revision.submitted_at },
  }
}

merchantRoutes.get('/products', (c) => {
  const { shopId } = need(c, 'products.view')
  const { page, pageSize } = pageParams(c)
  const status = c.req.query('status')
  const q = c.req.query('q')?.trim()
  const mine = shopProducts(shopId)
  const counts = Object.fromEntries(['on_sale', 'in_warehouse', 'auditing', 'rejected', 'taken_down', 'draft'].map((s) => [s, mine.filter((p) => p.status === s).length]))
  const list = mine
    .filter((p) => (!status || p.status === status) && (!q || p.title.includes(q) || p.id === q || p.skus.some((s) => s.code === q)))
    .sort((a, b) => b.updated_at.localeCompare(a.updated_at))
    .map(productRow)
  return c.json({ ...paginate(list, page, pageSize), counts })
})

/** 批量改价需要的规格列表。 */
merchantRoutes.get('/products/skus', (c) => {
  const { shopId } = need(c, 'products.view')
  const ids = (c.req.query('ids') ?? '').split(',').filter(Boolean)
  const items = ids.flatMap((id) => {
    const p = ownProduct(shopId, id)
    return p.skus.map((s) => ({ sku_id: s.id, product_id: p.id, title: p.title, spec_label: specLabel(s.spec), price_cents: s.price_cents }))
  })
  return c.json({ items })
})

merchantRoutes.get('/products/:id', (c) => {
  const { shopId } = need(c, 'products.view')
  return c.json(productEdit(ownProduct(shopId, c.req.param('id'))))
})

/** 校验编辑数据：类目、属性取值、规格组合唯一、价格范围、运费模板、图片。必填属性在提交审核或修改在售商品时校验。 */
function validateEdit(shopId: string, input: Partial<MerchantProductEdit>, requireAttributes: boolean) {
  const title = text(input.title, '商品标题', 60)
  const category = categories.find((cat) => cat.id === input.category_id)
  if (!category) throw new Fail(400, 'INVALID_ARGUMENT', '请选择类目', { fields: { category_id: '必填' } })
  const template = categoryAttributes[category.id]
  const attributes = input.attributes ?? {}
  const fields: Record<string, string> = {}
  for (const attr of template) {
    const value = attributes[attr.name]
    if (!value) {
      if (attr.required && requireAttributes) fields[`attributes.${attr.name}`] = `${attr.name}为必填`
      continue
    }
    const values = attr.input_type === 'multi_select' ? value.split(',') : [value]
    if (attr.options && values.some((v) => !attr.options!.includes(v))) fields[`attributes.${attr.name}`] = `${attr.name}的取值不在可选范围内`
  }
  for (const name of Object.keys(attributes)) if (!template.some((a) => a.name === name)) fields[`attributes.${name}`] = `类目没有「${name}」属性`
  const dims = input.spec_dims ?? []
  if (dims.length === 0 || dims.length > 3) fields.spec_dims = '规格维度为 1–3 个'
  const skus = input.skus ?? []
  if (skus.length === 0) fields.skus = '至少需要一个规格'
  const seen = new Set<string>()
  for (const [i, s] of skus.entries()) {
    const key = dims.map((d) => s.spec[d.name] ?? '').join('|')
    if (dims.some((d) => !s.spec[d.name] || !d.values.includes(s.spec[d.name]))) fields[`skus.${i}.spec`] = '规格取值不完整'
    if (seen.has(key)) fields[`skus.${i}.spec`] = '规格组合重复'
    seen.add(key)
    if (!Number.isInteger(s.price_cents) || s.price_cents < 1 || s.price_cents > 100_000_000) fields[`skus.${i}.price_cents`] = '价格应在 0.01 – 1,000,000 元之间'
    if (!Number.isInteger(s.stock) || s.stock < 0 || s.stock > 999_999) fields[`skus.${i}.stock`] = '库存应为 0 – 999,999 的整数'
  }
  if (!shippingTemplates.get(shopId)!.some((t) => t.id === input.shipping_template_id)) fields.shipping_template_id = '请选择运费模板'
  const images = input.images ?? []
  if (images.length === 0 || images.length > 9) fields.images = '请上传 1–9 张商品图'
  if (Object.keys(fields).length) throw new Fail(400, 'INVALID_ARGUMENT', Object.values(fields)[0], { fields })
  for (const image of images) assertImage(image, shopId)
  return { title, category_id: category.id, attributes, dims, skus, images }
}

function applySkus(row: ProductRow, skus: MerchantProductEdit['skus'], operator: string) {
  const next: SkuRow[] = skus.map((s, i) => {
    const existing = s.id ? row.skus.find((x) => x.id === s.id) : undefined
    if (existing) {
      if (existing.price_cents !== s.price_cents) priceLogs.push({ sku_id: existing.id, before: existing.price_cents, after: s.price_cents, time: now(), operator })
      const delta = s.stock - existing.stock.available
      if (delta !== 0) ledger.push({ id: nextId('LG'), sku_id: existing.id, time: now(), biz_type: 'adjust', biz_no: nextId('ED'), delta_available: delta, delta_reserved: 0, operator, reason: '商品编辑调整库存' })
      return { ...existing, spec: s.spec, price_cents: s.price_cents, code: s.code || existing.code, stock: { ...existing.stock, available: s.stock } }
    }
    const id = `${row.id}-N${Date.now().toString(36)}${i}`.toUpperCase()
    return { id, product_id: row.id, spec: s.spec, price_cents: s.price_cents, code: s.code || id, stock: { available: s.stock, reserved: 0, sold: 0, alert_threshold: 10 } }
  })
  const removed = row.skus.filter((s) => !next.some((n) => n.id === s.id))
  if (removed.some((s) => s.stock.reserved > 0)) throw new Fail(422, 'SKU_HAS_RESERVED', '有规格存在未支付订单的预占库存，暂不能删除')
  row.skus = next
}

merchantRoutes.post('/products', async (c) => {
  const { shopId, staff } = need(c, 'products.edit')
  const input = await body<Partial<MerchantProductEdit>>(c)
  const v = validateEdit(shopId, input, false)
  const id = nextId('SPU')
  const row: ProductRow = {
    id,
    title: v.title,
    brand: shop(shopId).wordmark,
    category_id: v.category_id,
    shop_id: shopId,
    subtitle: input.subtitle ?? '',
    description: input.description ?? '',
    highlights: [],
    attributes: v.attributes,
    spec_dims: v.dims.map((d) => d.name),
    skus: [],
    rating: 0,
    review_count: 0,
    sales: 0,
    image: v.images[0],
    kind: '其他',
    status: 'draft',
    created_at: now(),
    updated_at: now(),
    version: 1,
  }
  applySkus(row, v.skus.map(({ id: _id, ...s }) => s), staff.name)
  products.push(row)
  productImages.set(id, v.images)
  productShippingTemplate.set(id, input.shipping_template_id!)
  return c.json(productEdit(row), 201)
})

merchantRoutes.put('/products/:id', async (c) => {
  const { shopId, staff } = need(c, 'products.edit')
  const row = ownProduct(shopId, c.req.param('id'))
  const input = await body<Partial<MerchantProductEdit>>(c)
  if (input.version !== row.version) throw new Fail(412, 'VERSION_MISMATCH', '商品已在其他地方修改，请刷新后再保存', { current_version: row.version })
  if (row.status === 'auditing') throw new Fail(409, 'CONFLICT', '商品正在审核，审核结束后再修改', { current_status: row.status })
  const live = row.status === 'on_sale'
  const v = validateEdit(shopId, input, live)
  const images = productImages.get(row.id) ?? [row.image]
  const needsReview = live && (v.title !== row.title || v.category_id !== row.category_id || v.images.join() !== images.join())
  applySkus(row, v.skus, staff.name)
  if (needsReview) {
    pendingRevisions.set(row.id, { title: v.title, category_id: v.category_id, images: v.images, submitted_at: now() })
  } else {
    row.title = v.title
    row.category_id = v.category_id
    row.image = v.images[0]
    productImages.set(row.id, v.images)
  }
  row.subtitle = input.subtitle ?? ''
  row.description = input.description ?? ''
  row.attributes = v.attributes
  row.spec_dims = v.dims.map((d) => d.name)
  productShippingTemplate.set(row.id, input.shipping_template_id!)
  row.updated_at = now()
  row.version += 1
  return c.json(productEdit(row))
})

merchantRoutes.post('/products/:id/submit', async (c) => {
  const { shopId } = need(c, 'products.edit')
  const row = ownProduct(shopId, c.req.param('id'))
  const input = await body<{ version?: number }>(c)
  if (input.version !== row.version) throw new Fail(412, 'VERSION_MISMATCH', '商品已在其他地方修改，请刷新后再提交', { current_version: row.version })
  if (row.status !== 'draft' && row.status !== 'rejected') throw new Fail(409, 'CONFLICT', '只有草稿或被驳回的商品可以提交审核', { current_status: row.status })
  validateEdit(shopId, productEdit(row), true)
  row.status = 'auditing'
  row.reject_reason = undefined
  row.updated_at = now()
  row.version += 1
  return c.json(productEdit(row))
})

type BatchResult = { id: string; ok: boolean; code?: string; message?: string }

function batch<T>(items: unknown, limit: number) {
  if (!Array.isArray(items) || items.length === 0 || items.length > limit) throw new Fail(400, 'INVALID_ARGUMENT', `每次处理 1–${limit} 条`)
  return items as T[]
}

function shelve(shopId: string, ids: string[], to: 'on_sale' | 'in_warehouse'): BatchResult[] {
  return ids.map((id) => {
    const row = product(id)
    if (!row || row.shop_id !== shopId) return { id, ok: false, code: 'NOT_FOUND', message: '商品不存在' }
    if (row.status === to) return { id, ok: true }
    if (to === 'on_sale' && row.status !== 'in_warehouse') return { id, ok: false, code: 'NOT_APPROVED', message: '审核通过的商品才能上架' }
    if (to === 'on_sale' && row.skus.every((s) => s.stock.available === 0)) return { id, ok: false, code: 'OUT_OF_STOCK', message: '没有可售库存' }
    if (to === 'in_warehouse' && row.status !== 'on_sale') return { id, ok: false, code: 'NOT_ON_SALE', message: '商品不在售' }
    row.status = to
    row.updated_at = now()
    row.version += 1
    return { id, ok: true }
  })
}

merchantRoutes.post('/products/batch/on-shelf', async (c) => {
  const { shopId } = need(c, 'products.edit')
  return c.json({ results: shelve(shopId, batch<string>((await body<{ ids?: string[] }>(c)).ids, 200), 'on_sale') })
})

merchantRoutes.post('/products/batch/off-shelf', async (c) => {
  const { shopId } = need(c, 'products.edit')
  return c.json({ results: shelve(shopId, batch<string>((await body<{ ids?: string[] }>(c)).ids, 200), 'in_warehouse') })
})

merchantRoutes.post('/products/batch/price', async (c) => {
  const { shopId, staff } = need(c, 'products.edit')
  const items = batch<{ sku_id: string; price_cents: number }>((await body<{ items?: unknown }>(c)).items, 500)
  const results: BatchResult[] = items.map((item) => {
    const found = sku(item.sku_id)
    if (!found || found.product.shop_id !== shopId) return { id: item.sku_id, ok: false, code: 'NOT_FOUND', message: '规格不存在' }
    if (!Number.isInteger(item.price_cents) || item.price_cents < 1 || item.price_cents > 100_000_000) return { id: item.sku_id, ok: false, code: 'INVALID_ARGUMENT', message: '价格应在 0.01 – 1,000,000 元之间' }
    if (found.sku.price_cents !== item.price_cents) {
      priceLogs.push({ sku_id: found.sku.id, before: found.sku.price_cents, after: item.price_cents, time: now(), operator: staff.name })
      found.sku.price_cents = item.price_cents
      found.product.updated_at = now()
      found.product.version += 1
    }
    return { id: item.sku_id, ok: true }
  })
  return c.json({ results })
})

function startExport(shopId: string, kind: 'products' | 'orders', rows: string[][]) {
  const id = nextId('EX')
  const task = { id, shop_id: shopId, kind, status: 'running' as 'running' | 'succeeded', created_at: now(), csv: undefined as string | undefined }
  exportTasks.set(id, task)
  setTimeout(() => {
    task.csv = '\uFEFF' + rows.map((r) => r.map((v) => `"${v.replaceAll('"', '""')}"`).join(',')).join('\n')
    task.status = 'succeeded'
    pushMerchantMessage(shopId, 'platform', `${kind === 'products' ? '商品' : '订单'}导出已完成`, `共 ${rows.length - 1} 行，可在这里下载。`, `/exports/${id}`)
  }, 1500)
  return { task_id: id, status: task.status }
}

merchantRoutes.post('/products/export', async (c) => {
  const { shopId } = need(c, 'products.view')
  const input = await body<{ status?: string }>(c)
  const rows = shopProducts(shopId).filter((p) => !input.status || p.status === input.status).flatMap((p) => p.skus.map((s) => [p.id, p.title, specLabel(s.spec), s.code, (s.price_cents / 100).toFixed(2), String(s.stock.available), p.status]))
  return c.json(startExport(shopId, 'products', [['商品ID', '标题', '规格', '编码', '价格（元）', '可售库存', '状态'], ...rows]), 202)
})

merchantRoutes.get('/exports/:id', (c) => {
  const { shopId } = who(c)
  const task = exportTasks.get(c.req.param('id'))
  if (!task || task.shop_id !== shopId) throw new Fail(404, 'NOT_FOUND', '导出任务不存在')
  return c.json({ task_id: task.id, kind: task.kind, status: task.status, created_at: task.created_at, download_url: task.csv ? `/api/merchant/v1/exports/${task.id}/file` : undefined })
})

merchantRoutes.get('/exports/:id/file', (c) => {
  const { shopId } = who(c)
  const task = exportTasks.get(c.req.param('id'))
  if (!task?.csv || task.shop_id !== shopId) throw new Fail(404, 'NOT_FOUND', '文件还没生成')
  return c.body(task.csv, 200, { 'Content-Type': 'text/csv; charset=utf-8', 'Content-Disposition': `attachment; filename="${task.kind}-${task.id}.csv"` })
})

/* ---------------- 库存 ---------------- */

function inventoryRow(p: ProductRow, s: SkuRow): InventoryRow {
  return { sku_id: s.id, product_id: p.id, title: p.title, image: p.image, spec_label: specLabel(s.spec), available: s.stock.available, reserved: s.stock.reserved, sold: s.stock.sold, alert_threshold: s.stock.alert_threshold }
}

function ownSku(shopId: string, skuId: string) {
  const found = sku(skuId)
  if (!found || found.product.shop_id !== shopId) throw new Fail(404, 'NOT_FOUND', '规格不存在')
  return found
}

/** 库存调整的领域幂等：以幂等键作为流水业务号（唯一索引 (biz_type, biz_no) 的模拟）。 */
const adjustmentByKey = new Map<string, string>()

merchantRoutes.get('/inventory', (c) => {
  const { shopId } = need(c, 'inventory.view')
  const { page, pageSize } = pageParams(c)
  const q = c.req.query('q')?.trim()
  const lowOnly = c.req.query('low_only') === '1' || c.req.query('low_only') === 'true'
  const list = shopProducts(shopId)
    .filter((p) => p.status !== 'draft' && (!q || p.title.includes(q) || p.skus.some((s) => s.code === q)))
    .flatMap((p) => p.skus.filter((s) => !lowOnly || s.stock.available <= s.stock.alert_threshold).map((s) => inventoryRow(p, s)))
  return c.json({ ...paginate(list, page, pageSize), low_count: lowSkus(shopId).length })
})

merchantRoutes.post('/inventory/adjustments', async (c) => {
  const { shopId, staff } = need(c, 'inventory.adjust')
  const key = c.req.header('Idempotency-Key')!
  const input = await body<{ sku_id?: string; delta?: number; reason?: string }>(c)
  const found = ownSku(shopId, input.sku_id ?? '')
  const done = adjustmentByKey.get(`${shopId}:${key}`)
  if (done) return c.json({ ledger_id: done, item: inventoryRow(found.product, found.sku) })
  const delta = int(input.delta, '调整数量', -999_999, 999_999)
  if (delta === 0) throw new Fail(400, 'INVALID_ARGUMENT', '调整数量不能为 0', { fields: { delta: '不能为 0' } })
  const reason = text(input.reason, '调整原因', 100)
  if (found.sku.stock.available + delta < 0) throw new Fail(422, 'INVENTORY_INSUFFICIENT', `可售库存只有 ${found.sku.stock.available} 件，不能减少 ${-delta} 件`, { available: found.sku.stock.available })
  found.sku.stock.available += delta
  const entry = { id: nextId('LG'), sku_id: found.sku.id, time: now(), biz_type: 'adjust' as const, biz_no: key, delta_available: delta, delta_reserved: 0, operator: staff.name, reason }
  ledger.push(entry)
  adjustmentByKey.set(`${shopId}:${key}`, entry.id)
  return c.json({ ledger_id: entry.id, item: inventoryRow(found.product, found.sku) }, 201)
})

merchantRoutes.get('/inventory/:sku_id/ledger', (c) => {
  const { shopId } = need(c, 'inventory.view')
  const found = ownSku(shopId, c.req.param('sku_id'))
  const list: StockLedgerEntry[] = ledger.filter((l) => l.sku_id === found.sku.id).reverse().map(({ sku_id: _s, ...rest }) => rest)
  return c.json(cursorPage(list, c.req.query('cursor')))
})

merchantRoutes.put('/inventory/:sku_id/alert-threshold', async (c) => {
  const { shopId } = need(c, 'inventory.adjust')
  const found = ownSku(shopId, c.req.param('sku_id'))
  found.sku.stock.alert_threshold = int((await body<{ alert_threshold?: number }>(c)).alert_threshold, '预警阈值', 0, 99_999)
  return c.json(inventoryRow(found.product, found.sku))
})

/* ---------------- 订单 ---------------- */

function ownOrder(shopId: string, orderNo: string) {
  const row = order(orderNo)
  if (row.shop_id !== shopId) throw new Fail(404, 'NOT_FOUND', '订单不存在')
  return row
}

function aftersaleBadge(o: OrderRow): AftersaleBadge {
  if (aftersales.some((a) => a.order_no === o.order_no && ACTIVE_AS.includes(a.status))) return 'in_progress'
  const refunded = o.lines.reduce((s, l) => s + l.refunded_cents, 0)
  if (refunded === 0) return 'none'
  return refunded >= o.lines.reduce((s, l) => s + l.pay_cents, 0) ? 'refunded' : 'partially_refunded'
}

const maskName = (name: string) => name[0] + '*'.repeat(Math.max(1, name.length - 1))

function orderRow(o: OrderRow): MerchantOrderRow {
  return {
    order_no: o.order_no,
    status: o.status,
    aftersale: aftersaleBadge(o),
    buyer_masked: `${maskName(o.address.receiver)} · 尾号 ${o.address.phone_masked.slice(-4)}`,
    item_summary: o.lines.length > 1 ? `${o.lines[0].title} 等 ${o.lines.length} 件商品` : `${o.lines[0].title} · ${o.lines[0].spec_label}`,
    image: o.lines[0].image,
    quantity: o.lines.reduce((s, l) => s + l.quantity, 0),
    pay_cents: o.pay_cents,
    paid_at: o.paid_at,
    created_at: o.created_at,
    ship_deadline: o.status === 'paid' ? shipDeadline(o) : undefined,
    overdue_risk: overdueRisk(o),
  }
}

function orderDetail(o: OrderRow) {
  const active = aftersales.find((a) => a.order_no === o.order_no && ACTIVE_AS.includes(a.status))
  const detail: MerchantOrderDetail = {
    order_no: o.order_no,
    trade_no: o.trade_no,
    status: o.status,
    aftersale: aftersaleBadge(o),
    lines: o.lines.map((l) => ({ id: l.id, sku_id: l.sku_id, product_id: l.product_id, title: l.title, image: l.image, spec_label: l.spec_label, price_cents: l.price_cents, quantity: l.quantity, pay_cents: l.pay_cents, refundable: l.pay_cents > l.refunded_cents, reviewed: l.reviewed })),
    receiver: { name: maskName(o.address.receiver), phone_masked: o.address.phone_masked, address_masked: `${o.address.region} ${o.address.detail.slice(0, 4)}****` },
    remark: o.remark,
    price: {
      items_cents: o.items_cents,
      shop_discount_cents: o.discount_cents - o.platform_subsidy_cents,
      platform_discount_cents: o.platform_subsidy_cents,
      shipping_cents: o.shipping_cents,
      payable_cents: o.pay_cents,
      commission_cents: o.commission_cents,
      platform_subsidy_cents: o.platform_subsidy_cents,
      settle_cents: o.pay_cents + o.platform_subsidy_cents - o.commission_cents,
    },
    shipment: o.shipment,
    timeline: o.timeline,
    created_at: o.created_at,
  }
  return {
    ...detail,
    paid_at: o.paid_at,
    refunded_cents: o.lines.reduce((s, l) => s + l.refunded_cents, 0),
    notes: merchantNotes.get(o.order_no) ?? [],
    active_aftersale: active && { as_no: active.as_no, type: active.type, status: active.status },
    ship_deadline: o.status === 'paid' ? shipDeadline(o) : undefined,
    overdue_risk: overdueRisk(o),
    close_reason: o.close_reason,
    carriers: CARRIERS,
  }
}

function filterOrders(c: Context, shopId: string) {
  const status = c.req.query('status')
  const q = c.req.query('q')?.trim()
  const from = c.req.query('from')
  const to = c.req.query('to')
  const overdue = c.req.query('overdue') === '1'
  return shopOrders(shopId)
    .filter((o) => !status || o.status === status)
    .filter((o) => !overdue || overdueRisk(o))
    .filter((o) => !from || o.created_at >= from)
    .filter((o) => !to || o.created_at <= to)
    .filter((o) => !q || o.order_no.includes(q) || o.address.phone_masked.endsWith(q) || o.lines.some((l) => l.title.includes(q)))
    .sort((a, b) => b.created_at.localeCompare(a.created_at))
}

merchantRoutes.get('/orders', (c) => {
  const { shopId } = need(c, 'orders.view')
  const { page, pageSize } = pageParams(c)
  const all = shopOrders(shopId)
  const counts = Object.fromEntries(['pending_payment', 'paid', 'shipped', 'completed', 'closed'].map((s) => [s, all.filter((o) => o.status === s).length]))
  const past_due_count = all.filter((o) => o.status === 'paid' && Date.parse(shipDeadline(o)) <= Date.now()).length
  return c.json({ ...paginate(filterOrders(c, shopId).map(orderRow), page, pageSize), counts, overdue_count: all.filter(overdueRisk).length, past_due_count, view_updated_at: new Date(Date.now() - 3000).toISOString() })
})

merchantRoutes.post('/orders/export', async (c) => {
  const { shopId } = need(c, 'orders.export')
  const rows = filterOrders(c, shopId).map((o) => [o.order_no, o.status, o.lines.map((l) => `${l.title}×${l.quantity}`).join('；'), (o.pay_cents / 100).toFixed(2), o.paid_at ?? '', o.shipment?.waybill_no ?? ''])
  return c.json(startExport(shopId, 'orders', [['订单号', '状态', '商品', '实付（元）', '支付时间', '运单号'], ...rows]), 202)
})

merchantRoutes.get('/orders/:no', (c) => {
  const { shopId } = need(c, 'orders.view')
  return c.json(orderDetail(ownOrder(shopId, c.req.param('no'))))
})

const CARRIERS = ['顺丰速运', '中通快递', '京东物流', '圆通速递', '韵达快递', 'EMS']

/** 发货：同一运单号重复提交视为同一次发货（领域幂等）。 */
function ship(shopId: string, orderNo: string, carrier: unknown, waybill: unknown) {
  const o = ownOrder(shopId, orderNo)
  if (typeof carrier !== 'string' || !CARRIERS.includes(carrier)) throw new Fail(400, 'INVALID_ARGUMENT', '请选择承运商', { fields: { carrier: '必填' } })
  if (typeof waybill !== 'string' || !/^[A-Za-z0-9]{8,20}$/.test(waybill.trim())) throw new Fail(400, 'INVALID_ARGUMENT', '运单号为 8–20 位字母或数字', { fields: { waybill_no: '格式不正确' } })
  const no = waybill.trim().toUpperCase()
  if (o.status === 'shipped' && o.shipment?.waybill_no === no) return o
  shipOrder(orderNo, carrier, no)
  return o
}

merchantRoutes.post('/orders/shipments/batch', async (c) => {
  const { shopId } = need(c, 'orders.ship')
  const items = batch<{ order_no: string; carrier: string; waybill_no: string }>((await body<{ items?: unknown }>(c)).items, 100)
  const results: BatchResult[] = items.map((item) => {
    try {
      ship(shopId, item.order_no, item.carrier, item.waybill_no)
      return { id: item.order_no, ok: true }
    } catch (error) {
      if (!(error instanceof Fail)) throw error
      return { id: item.order_no, ok: false, code: error.code, message: error.message }
    }
  })
  return c.json({ results })
})

merchantRoutes.post('/orders/:no/shipment', async (c) => {
  const { shopId } = need(c, 'orders.ship')
  const input = await body<{ carrier?: string; waybill_no?: string }>(c)
  return c.json(orderDetail(ship(shopId, c.req.param('no'), input.carrier, input.waybill_no)))
})

merchantRoutes.post('/orders/:no/receiver-reveal', (c) => {
  const { shopId, staff } = need(c, 'orders.reveal')
  const o = ownOrder(shopId, c.req.param('no'))
  const today = shanghaiDate()
  const used = revealAudits.filter((a) => a.staff_id === staff.id && new Date(new Date(a.time).getTime() + 8 * 3600_000).toISOString().slice(0, 10) === today).length
  if (used >= 50) throw new Fail(429, 'RATE_LIMITED', '今天查看完整收货信息的次数已达 50 次上限')
  revealAudits.push({ staff_id: staff.id, order_no: o.order_no, time: now() })
  return c.json({ name: o.address.receiver, phone: receiverPhones.get(o.order_no) ?? o.address.phone_masked, address: `${o.address.region} ${o.address.detail}`, remaining_today: 49 - used })
})

merchantRoutes.post('/orders/:no/notes', async (c) => {
  const { shopId, staff } = need(c, 'orders.view')
  const o = ownOrder(shopId, c.req.param('no'))
  const note = { text: text((await body<{ text?: string }>(c)).text, '备注', 200), by: staff.name, time: now() }
  merchantNotes.set(o.order_no, [...(merchantNotes.get(o.order_no) ?? []), note])
  return c.json({ notes: merchantNotes.get(o.order_no) }, 201)
})

/* ---------------- 售后 ---------------- */

function ownAftersale(shopId: string, asNo: string) {
  const row = aftersale(asNo)
  if (row.shop_id !== shopId) throw new Fail(404, 'NOT_FOUND', '售后单不存在')
  return row
}

function aftersaleRow(a: AftersaleRow): MerchantAftersaleRow {
  const { line } = lineOf(a.line_id)
  return { as_no: a.as_no, order_no: a.order_no, type: a.type, status: a.status, item_title: `${line.title} · ${line.spec_label}`, image: line.image, amount_cents: a.amount_cents, reason: a.reason, deadline_at: ACTIVE_AS.includes(a.status) ? a.deadline_at : undefined, created_at: a.created_at }
}

function aftersaleActions(a: AftersaleRow) {
  if (a.status === 'requested') return a.type === 'refund_only' ? ['approve_refund', 'reject'] : ['approve_return', 'reject']
  if (a.status === 'returned') return ['confirm_return', 'reject']
  return []
}

function aftersaleDetail(a: AftersaleRow) {
  const { line, order: o } = lineOf(a.line_id)
  return {
    ...aftersaleRow(a),
    description: a.description,
    quantity: a.quantity,
    line: { title: line.title, image: line.image, spec_label: line.spec_label, price_cents: line.price_cents, quantity: line.quantity, pay_cents: line.pay_cents },
    order_status: o.status,
    return_address: a.return_address,
    return_waybill: a.return_waybill,
    merchant_claim: a.merchant_claim,
    ruling: a.ruling,
    logs: a.logs,
    actions: aftersaleActions(a),
  }
}

const AS_GROUPS: Record<string, AftersaleRow['status'][]> = {
  pending: ['requested'],
  returning: ['returning'],
  to_confirm: ['returned'],
  escalated: ['escalated'],
  done: ['refunded', 'rejected', 'closed', 'cancelled', 'approved', 'refunding'],
}

merchantRoutes.get('/aftersales', (c) => {
  const { shopId } = need(c, 'aftersale.view')
  const { page, pageSize } = pageParams(c)
  const group = c.req.query('status')
  const mine = aftersales.filter((a) => a.shop_id === shopId)
  const counts = Object.fromEntries(Object.entries(AS_GROUPS).map(([k, v]) => [k, mine.filter((a) => v.includes(a.status)).length]))
  const deadline = (a: AftersaleRow) => (ACTIVE_AS.includes(a.status) && a.deadline_at ? a.deadline_at : '9')
  const list = mine
    .filter((a) => !group || AS_GROUPS[group].includes(a.status))
    .sort((a, b) => (deadline(a) === deadline(b) ? b.created_at.localeCompare(a.created_at) : deadline(a).localeCompare(deadline(b))))
    .map(aftersaleRow)
  return c.json({ ...paginate(list, page, pageSize), counts })
})

merchantRoutes.get('/aftersales/:as_no', (c) => {
  const { shopId } = need(c, 'aftersale.view')
  return c.json(aftersaleDetail(ownAftersale(shopId, c.req.param('as_no'))))
})

merchantRoutes.post('/aftersales/:as_no/approve', async (c) => {
  const { shopId } = need(c, 'aftersale.decide')
  const row = ownAftersale(shopId, c.req.param('as_no'))
  const input = await body<{ return_address_id?: string }>(c)
  if (row.type === 'return_refund') {
    const address = returnAddresses.get(shopId)!.find((a) => a.id === input.return_address_id)
    if (!address) throw new Fail(400, 'INVALID_ARGUMENT', '请选择退货地址', { fields: { return_address_id: '必填' } })
    aftersaleOps.approve(row, `${address.region} ${address.detail} ${address.receiver} ${address.phone}`)
  } else {
    aftersaleOps.approve(row)
  }
  return c.json(aftersaleDetail(row))
})

merchantRoutes.post('/aftersales/:as_no/reject', async (c) => {
  const { shopId } = need(c, 'aftersale.decide')
  const row = ownAftersale(shopId, c.req.param('as_no'))
  const input = await body<{ reason?: string; evidence?: string[] }>(c)
  const reason = text(input.reason, '拒绝理由', 300)
  if (reason.length < 5) throw new Fail(400, 'INVALID_ARGUMENT', '拒绝理由至少 5 个字，买家会看到这段说明', { fields: { reason: '过短' } })
  for (const image of input.evidence ?? []) assertImage(image)
  aftersaleOps.reject(row, reason)
  return c.json(aftersaleDetail(row))
})

merchantRoutes.post('/aftersales/:as_no/confirm-return', async (c) => {
  const { shopId } = need(c, 'aftersale.decide')
  const row = ownAftersale(shopId, c.req.param('as_no'))
  const input = await body<{ restock?: boolean } | null>(c)
  const restock = input?.restock
  if (typeof restock !== 'boolean') throw new Fail(400, 'INVALID_ARGUMENT', '请选择退货是否回补可售库存')
  aftersaleOps.confirmReturn(row, restock)
  return c.json(aftersaleDetail(row))
})

/* ---------------- 营销：店铺券 ---------------- */

type ShopTemplate = (typeof couponTemplates)[number]

function couponRow(t: ShopTemplate): ShopCouponRow & { product_ids: string[] } {
  const expired = new Date(t.valid_to).getTime() < Date.now()
  return {
    id: t.id,
    title: t.title,
    kind: t.kind,
    threshold_cents: t.threshold_cents,
    value: t.value,
    total: t.total,
    claimed: Math.round(t.total * (1 - t.remaining_ratio)),
    used: t.used,
    per_user_limit: t.per_user_limit,
    valid_from: t.valid_from,
    valid_to: t.valid_to,
    status: t.status === 'stopped' ? 'stopped' : expired ? 'expired' : new Date(t.valid_from).getTime() > Date.now() ? 'scheduled' : 'active',
    product_ids: couponScopes.get(t.id) ?? [],
  }
}

function ownTemplate(shopId: string, id: string) {
  const row = couponTemplates.find((t) => t.id === id && t.issuer === 'shop' && t.shop_id === shopId)
  if (!row) throw new Fail(404, 'NOT_FOUND', '优惠券不存在')
  return row
}

merchantRoutes.get('/coupons/templates', (c) => {
  const { shopId } = need(c, 'marketing.view')
  const { page, pageSize } = pageParams(c)
  const list = couponTemplates.filter((t) => t.issuer === 'shop' && t.shop_id === shopId).map(couponRow).reverse()
  return c.json(paginate(list, page, pageSize))
})

merchantRoutes.post('/coupons/templates', async (c) => {
  const { shopId } = need(c, 'marketing.edit')
  const input = await body<{ title?: string; kind?: CouponKind; threshold_cents?: number; value?: number; total?: number; per_user_limit?: number; valid_from?: string; valid_to?: string; product_ids?: string[] }>(c)
  const title = text(input.title, '券名称', 20)
  if (input.kind !== 'full_reduction' && input.kind !== 'discount') throw new Fail(400, 'INVALID_ARGUMENT', '请选择券类型', { fields: { kind: '必填' } })
  const threshold = int(input.threshold_cents, '使用门槛', 0, 100_000_000)
  const value = input.kind === 'full_reduction' ? int(input.value, '减免金额', 1, 100_000_000) : int(input.value, '折扣', 10, 99)
  if (input.kind === 'full_reduction' && value >= threshold) throw new Fail(400, 'INVALID_ARGUMENT', '减免金额必须小于使用门槛', { fields: { value: '应小于门槛' } })
  const total = int(input.total, '发放量', 1, 1_000_000)
  const perUser = int(input.per_user_limit, '每人限领', 1, 10)
  const from = Date.parse(input.valid_from ?? '')
  const to = Date.parse(input.valid_to ?? '')
  if (Number.isNaN(from) || Number.isNaN(to) || to <= from || to < Date.now()) throw new Fail(400, 'INVALID_ARGUMENT', '请设置有效期：结束时间要晚于开始时间，且晚于现在', { fields: { valid_to: '无效' } })
  for (const id of input.product_ids ?? []) ownProduct(shopId, id)
  const row: ShopTemplate = { id: nextId('CT'), issuer: 'shop', shop_id: shopId, shop_name: shop(shopId).name, kind: input.kind, title, threshold_cents: threshold, value, valid_to: new Date(to).toISOString(), remaining_ratio: 1, claimed: 0, per_user_limit: perUser, total, used: 0, valid_from: new Date(from).toISOString(), status: from > Date.now() ? 'scheduled' : 'active' }
  couponTemplates.push(row)
  couponScopes.set(row.id, input.product_ids ?? [])
  return c.json(couponRow(row), 201)
})

merchantRoutes.post('/coupons/templates/:id/stop', (c) => {
  const { shopId } = need(c, 'marketing.edit')
  const row = ownTemplate(shopId, c.req.param('id'))
  if (row.status === 'stopped') throw new Fail(409, 'CONFLICT', '这张券已经停止发放', { current_status: 'stopped' })
  row.status = 'stopped'
  return c.json(couponRow(row))
})

merchantRoutes.get('/coupons/templates/:id/stats', (c) => {
  const { shopId } = need(c, 'marketing.view')
  const row = couponRow(ownTemplate(shopId, c.req.param('id')))
  const days = Math.max(1, Math.min(14, Math.ceil((Date.now() - Date.parse(row.valid_from)) / 86400_000)))
  const daily = Array.from({ length: days }, (_, i) => {
    const weight = (i + 1) / ((days * (days + 1)) / 2)
    return { date: shanghaiDate(days - 1 - i), claimed: Math.round(row.claimed * weight), used: Math.round(row.used * weight) }
  })
  return c.json({ id: row.id, claimed: row.claimed, used: row.used, use_rate: row.claimed === 0 ? 0 : Number((row.used / row.claimed).toFixed(4)), discount_cents: row.kind === 'full_reduction' ? row.used * row.value : undefined, daily })
})

/* ---------------- 营销：秒杀报名 ---------------- */

function registrationView(r: (typeof flashRegistrations)[number]): FlashRegistration & { session_id: string } {
  const s = registrationSessions().find((x) => x.id === r.session_id)!
  const found = sku(r.sku_id)!
  return {
    id: r.id,
    session_id: r.session_id,
    session: { id: s.id, title: s.title, starts_at: s.starts_at, ends_at: s.ends_at, register_deadline: s.register_deadline },
    sku_label: `${found.product.title} · ${specLabel(found.sku.spec)}`,
    image: found.product.image,
    flash_price_cents: r.flash_price_cents,
    quantity: r.quantity,
    per_user_limit: r.per_user_limit,
    status: r.status,
    reject_reason: r.reject_reason,
  }
}

merchantRoutes.get('/flash-sales/sessions', (c) => {
  const { shopId } = need(c, 'marketing.view')
  return c.json({
    server_time: now(),
    items: registrationSessions().map((s) => ({
      id: s.id,
      title: s.title,
      starts_at: s.starts_at,
      ends_at: s.ends_at,
      register_deadline: s.register_deadline,
      open: Date.parse(s.register_deadline) > Date.now(),
      registered: flashRegistrations.filter((r) => r.session_id === s.id && r.shop_id === shopId).length,
    })),
  })
})

merchantRoutes.get('/flash-sales/skus', (c) => {
  const { shopId } = need(c, 'marketing.edit')
  const { page, pageSize } = pageParams(c)
  const q = (c.req.query('q') ?? '').trim()
  const rows = shopProducts(shopId).filter((p) => p.status === 'on_sale').flatMap((p) => p.skus
    .filter((s) => !q || p.title.includes(q) || specLabel(s.spec).includes(q) || s.id === q || s.code === q)
    .map((s) => ({ sku_id: s.id, title: p.title, spec_label: specLabel(s.spec), price_cents: s.price_cents, available: s.stock.available })))
  return c.json(paginate(rows, page, pageSize))
})

merchantRoutes.get('/flash-sales/registrations', (c) => {
  const { shopId } = need(c, 'marketing.view')
  return c.json({ items: flashRegistrations.filter((r) => r.shop_id === shopId).map(registrationView).reverse() })
})

merchantRoutes.post('/flash-sales/sessions/:id/registrations', async (c) => {
  const { shopId, staff } = need(c, 'marketing.edit')
  const session = registrationSessions().find((s) => s.id === c.req.param('id'))
  if (!session) throw new Fail(404, 'NOT_FOUND', '场次不存在')
  if (Date.parse(session.register_deadline) <= Date.now()) throw new Fail(422, 'REGISTRATION_CLOSED', '这个场次已经截止报名')
  const input = await body<{ sku_id?: string; flash_price_cents?: number; quantity?: number; per_user_limit?: number }>(c)
  const found = ownSku(shopId, input.sku_id ?? '')
  if (found.product.status !== 'on_sale') throw new Fail(422, 'NOT_ON_SALE', '只有在售商品可以报名')
  const price = int(input.flash_price_cents, '秒杀价', 1, found.sku.price_cents - 1)
  const quantity = int(input.quantity, '活动库存', 1, 10_000)
  const perUser = int(input.per_user_limit, '每人限购', 1, 5)
  if (flashRegistrations.some((r) => r.session_id === session.id && r.sku_id === found.sku.id && r.status !== 'rejected')) throw new Fail(409, 'CONFLICT', '这个规格已经报名了该场次')
  if (found.sku.stock.available < quantity) throw new Fail(422, 'INVENTORY_INSUFFICIENT', `可售库存只有 ${found.sku.stock.available} 件`, { available: found.sku.stock.available })
  found.sku.stock.available -= quantity
  const row = { id: nextId('FR'), session_id: session.id, shop_id: shopId, sku_id: found.sku.id, flash_price_cents: price, quantity, per_user_limit: perUser, status: 'pending' as const, created_at: now() }
  ledger.push({ id: nextId('LG'), sku_id: found.sku.id, time: now(), biz_type: 'flash_allocate', biz_no: row.id, delta_available: -quantity, delta_reserved: 0, operator: staff.name, reason: `报名「${session.title}」划拨活动库存` })
  flashRegistrations.push(row)
  return c.json(registrationView(row), 201)
})

/* ---------------- 评价 ---------------- */

function reviewRow(r: (typeof reviews)[number]): MerchantReviewRow & { spec: string } {
  const p = product(r.product_id)!
  return { id: r.id, product_title: p.title, image: p.image, rating: r.rating, content: r.content, author: r.author, created_at: r.created_at, reply: r.reply, appeal_status: r.appeal_status, spec: r.spec }
}

function ownReview(shopId: string, id: string) {
  const row = reviews.find((r) => r.id === id)
  if (!row || product(row.product_id)!.shop_id !== shopId) throw new Fail(404, 'NOT_FOUND', '评价不存在')
  return row
}

merchantRoutes.get('/reviews', (c) => {
  const { shopId } = need(c, 'reviews.view')
  const { page, pageSize } = pageParams(c)
  const rating = c.req.query('rating')
  const replied = c.req.query('replied')
  const mine = reviews.filter((r) => product(r.product_id)!.shop_id === shopId)
  const band = (r: { rating: number }) => (r.rating >= 4 ? 'good' : r.rating === 3 ? 'neutral' : 'bad')
  const list = mine
    .filter((r) => !rating || band(r) === rating)
    .filter((r) => !replied || (replied === '1' ? Boolean(r.reply) : !r.reply && r.appeal_status !== 'accepted'))
    .sort((a, b) => b.created_at.localeCompare(a.created_at))
    .map(reviewRow)
  return c.json({ ...paginate(list, page, pageSize), counts: { all: mine.length, good: mine.filter((r) => band(r) === 'good').length, neutral: mine.filter((r) => band(r) === 'neutral').length, bad: mine.filter((r) => band(r) === 'bad').length, unreplied: mine.filter((r) => !r.reply && r.appeal_status !== 'accepted').length } })
})

merchantRoutes.post('/reviews/:id/reply', async (c) => {
  const { shopId } = need(c, 'reviews.reply')
  const row = ownReview(shopId, c.req.param('id'))
  const content = text((await body<{ content?: string }>(c)).content, '回复内容', 300)
  if (row.appeal_status === 'accepted') throw new Fail(409, 'CONFLICT', '已隐藏的评价无法回复')
  if (row.reply) throw new Fail(409, 'ALREADY_REPLIED', '每条评价只能回复一次')
  row.reply = content
  return c.json(reviewRow(row))
})

merchantRoutes.post('/reviews/:id/appeal', async (c) => {
  const { shopId } = need(c, 'reviews.appeal')
  const row = ownReview(shopId, c.req.param('id'))
  text((await body<{ reason?: string }>(c)).reason, '申诉理由', 300)
  if (row.appeal_status) throw new Fail(409, 'CONFLICT', '这条评价已经申诉过', { current_status: row.appeal_status })
  row.appeal_status = 'pending'
  return c.json(reviewRow(row))
})

/* ---------------- 资金 ---------------- */

function nextMonday() {
  const d = new Date(Date.now() + 8 * 3600_000)
  const add = (8 - d.getUTCDay()) % 7 || 7
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate() + add, 2) - 8 * 3600_000).toISOString()
}

merchantRoutes.get('/finance/account', (c) => {
  const { shopId } = need(c, 'finance.view')
  const account = merchantAccounts.get(shopId)!
  return c.json({ shop_id: shopId, staff_id: staffOf(c).id, pending_cents: account.pending, available_cents: account.available, frozen_cents: account.frozen, next_settlement_at: nextMonday(), bank_masked: '招商银行 尾号 6612', min_withdraw_cents: 10000 })
})

merchantRoutes.get('/finance/ledger', (c) => {
  const { shopId } = need(c, 'finance.view')
  const type = c.req.query('type')
  const list: LedgerEntry[] = ledgerEntries.filter((e) => e.shop_id === shopId && (!type || e.type === type)).slice().reverse().map(({ shop_id: _s, ...rest }) => rest)
  return c.json(cursorPage(list, c.req.query('cursor'), 20))
})

function ownStatement(shopId: string, id: string) {
  const row = statements.find((s) => s.id === id && s.shop_id === shopId)
  if (!row) throw new Fail(404, 'NOT_FOUND', '结算单不存在')
  return row
}

merchantRoutes.get('/finance/statements', (c) => {
  const { shopId } = need(c, 'finance.view')
  const { page, pageSize } = pageParams(c)
  return c.json(paginate(statements.filter((s) => s.shop_id === shopId).map(({ shop_id: _s, ...rest }) => rest), page, pageSize))
})

merchantRoutes.get('/finance/statements/:id', (c) => {
  const { shopId } = need(c, 'finance.view')
  const { shop_id: _s, ...row } = ownStatement(shopId, c.req.param('id'))
  const sample = shopOrders(shopId).filter((o) => o.status === 'completed').slice(0, 8)
  return c.json({
    ...row,
    lines: sample.map((o) => ({ order_no: o.order_no, completed_at: o.completed_at, pay_cents: o.pay_cents, commission_cents: o.commission_cents, refund_cents: o.lines.reduce((s, l) => s + l.refunded_cents, 0), settle_cents: o.pay_cents + o.platform_subsidy_cents - o.commission_cents })),
    lines_note: `明细共 ${row.order_count} 笔，此处展示前 ${sample.length} 笔，完整明细请下载。`,
    download_url: `/api/merchant/v1/finance/statements/${row.id}/file`,
  })
})

merchantRoutes.get('/finance/statements/:id/file', (c) => {
  const { shopId } = need(c, 'finance.view')
  const row = ownStatement(shopId, c.req.param('id'))
  const money = (v: number) => (v / 100).toFixed(2)
  const csv = `\uFEFF结算单,周期,订单数,销售额（元）,佣金（元）,退款（元）,补贴（元）,应结（元）\n${row.id},${row.period},${row.order_count},${money(row.gross_cents)},${money(row.commission_cents)},${money(row.refund_cents)},${money(row.subsidy_cents)},${money(row.net_cents)}\n`
  return c.body(csv, 200, { 'Content-Type': 'text/csv; charset=utf-8', 'Content-Disposition': `attachment; filename="statement-${row.id}.csv"` })
})

/** 提现的领域幂等：同店铺同幂等键只生成一张提现单（docs/platform/05 M-FIN-04）。 */
const withdrawalByKey = new Map<string, string>()

merchantRoutes.get('/finance/withdrawals/by-request/:key', (c) => {
  const { shopId } = need(c, 'finance.view')
  const staff = staffOf(c).id
  if (c.req.query('shop_id') !== shopId || c.req.query('staff_id') !== staff)
    throw new Fail(409, 'SHOP_CONTEXT_CHANGED', '账号或店铺已变化，请切回原店铺核对提现')
  const id = withdrawalByKey.get(`${shopId}:${staff}:${c.req.param('key')}`)
  const row = withdrawals.find((v) => v.id === id)
  if (!row) throw new Fail(404, 'NOT_FOUND', '未找到提现申请')
  if (row.amount_cents !== Number(c.req.query('amount_cents'))) throw new Fail(409, 'PAYLOAD_MISMATCH', '原提现金额不一致')
  const { shop_id: _shop, ...view } = row
  return c.json(view)
})

merchantRoutes.post('/finance/withdrawals', async (c) => {
  const { shopId } = need(c, 'finance.withdraw')
  const input = await body<{ amount_cents?: number; shop_id?: string; staff_id?: string }>(c)
  if (input.shop_id !== shopId || input.staff_id !== staffOf(c).id) throw new Fail(409, 'SHOP_CONTEXT_CHANGED', '账号或店铺已变化，请切回原店铺核对提现')
  const key = `${shopId}:${input.staff_id}:${c.req.header('Idempotency-Key')}`
  const done = withdrawalByKey.get(key)
  if (done) {
    const { shop_id: _s, ...row } = withdrawals.find((w) => w.id === done)!
    return c.json(row)
  }
  const amount = int(input.amount_cents, '提现金额', 1, 1_000_000_000)
  if (amount < 10000) throw new Fail(422, 'WITHDRAW_TOO_SMALL', '单次提现不少于 ¥100.00')
  const { shop_id: _s, ...row } = requestWithdrawal(shopId, amount)
  withdrawalByKey.set(key, row.id)
  return c.json(row, 201)
})

merchantRoutes.get('/finance/withdrawals', (c) => {
  const { shopId } = need(c, 'finance.view')
  const { page, pageSize } = pageParams(c)
  return c.json(paginate(withdrawals.filter((w) => w.shop_id === shopId).map(({ shop_id: _s, ...rest }) => rest), page, pageSize))
})

/* ---------------- 经营数据 ---------------- */

function range(c: Context) {
  const to = c.req.query('to') ?? shanghaiDate()
  const from = c.req.query('from') ?? shanghaiDate(29)
  if (!/^\d{4}-\d{2}-\d{2}$/.test(from) || !/^\d{4}-\d{2}-\d{2}$/.test(to) || from > to) throw new Fail(400, 'INVALID_ARGUMENT', '时间范围不正确')
  const days = Math.round((Date.parse(to) - Date.parse(from)) / 86400_000) + 1
  if (days > 92) throw new Fail(400, 'INVALID_ARGUMENT', '时间范围最长 92 天')
  return { from, to, days }
}

merchantRoutes.get('/data/trends', (c) => {
  const { shopId } = need(c, 'data.view')
  const { from, days } = range(c)
  const today = shanghaiDate()
  const items = Array.from({ length: days }, (_, i) => new Date(Date.parse(from) + i * 86400_000).toISOString().slice(0, 10))
    .filter((date) => date <= today)
    .map((date) => {
      const s = dailyStat(shopId, date, date === today ? dayFraction() : 1)
      return { date, pay_cents: s.pay_cents, orders: s.orders, visitors: s.visitors, avg_order_cents: s.orders ? Math.round(s.pay_cents / s.orders) : 0, refund_rate: s.pay_cents ? Number((s.refund_cents / s.pay_cents).toFixed(4)) : 0, refund_cents: s.refund_cents }
    })
  const pay = items.reduce((s, d) => s + d.pay_cents, 0)
  const count = items.reduce((s, d) => s + d.orders, 0)
  const visitors = items.reduce((s, d) => s + d.visitors, 0)
  const refund = items.reduce((s, d) => s + d.refund_cents, 0)
  const share = [0.41, 0.27, 0.14, 0.11]
  const sources = ['搜索', '推荐流', '店铺页', '活动会场'].map((source, i) => ({ source, visitors: Math.round(visitors * share[i]) }))
  return c.json({
    items: items.map(({ refund_cents: _r, ...rest }) => rest),
    summary: { pay_cents: pay, orders: count, avg_order_cents: count ? Math.round(pay / count) : 0, refund_rate: pay ? Number((refund / pay).toFixed(4)) : 0, visitors, conversion: visitors ? Number((count / visitors).toFixed(4)) : 0 },
    sources: [...sources, { source: '助手推荐', visitors: visitors - sources.reduce((s, x) => s + x.visitors, 0) }],
  })
})

merchantRoutes.get('/data/product-ranking', (c) => {
  const { shopId } = need(c, 'data.view')
  const { days } = range(c)
  const by = c.req.query('by') === 'sales' ? 'sales' : 'pay_cents'
  const items = shopProducts(shopId)
    .filter((p) => p.status === 'on_sale')
    .map((p) => ({ product_id: p.id, title: p.title, image: p.image, ...productStat(p.id, days) }))
    .sort((a, b) => b[by] - a[by])
    .slice(0, 10)
  return c.json({ items })
})

/* ---------------- 店铺设置 ---------------- */

function profileView(shopId: string) {
  const row = shop(shopId)
  const profile = shopProfiles.get(shopId)!
  return { id: row.id, name: row.name, wordmark: row.wordmark, intro: row.intro, logo: profile.logo, pending_name: profile.pending_name, rating: row.rating, followers: row.followers, opened_at: row.opened_at }
}

merchantRoutes.get('/shop/profile', (c) => c.json(profileView(need(c, 'dashboard.view').shopId)))

merchantRoutes.put('/shop/profile', async (c) => {
  const { shopId } = need(c, 'shop.manage')
  const input = await body<{ name?: string; intro?: string; logo?: string }>(c)
  const row = shop(shopId)
  const profile = shopProfiles.get(shopId)!
  const name = text(input.name, '店铺名称', 30)
  const intro = text(input.intro, '店铺简介', 200)
  if (input.logo) assertImage(input.logo, shopId)
  if (name !== row.name && shops.some((s) => s.id !== shopId && s.name === name)) throw new Fail(422, 'SHOP_NAME_TAKEN', '店铺名称已被使用')
  row.intro = intro
  profile.logo = input.logo
  profile.pending_name = name !== row.name ? name : undefined
  return c.json(profileView(shopId))
})

merchantRoutes.get('/shop/return-addresses', (c) => c.json({ items: returnAddresses.get(need(c, 'aftersale.view').shopId) }))

function addressInput(input: Record<string, unknown>) {
  return { receiver: text(input.receiver, '收件人', 20), phone: text(input.phone, '联系电话', 20), region: text(input.region, '所在地区', 40), detail: text(input.detail, '详细地址', 80), is_default: input.is_default === true }
}

merchantRoutes.post('/shop/return-addresses', async (c) => {
  const { shopId } = need(c, 'shop.manage')
  const list = returnAddresses.get(shopId)!
  if (list.length >= 10) throw new Fail(422, 'LIMIT_REACHED', '最多保存 10 个退货地址')
  const input = addressInput(await body(c))
  const row = { id: nextId('RA'), ...input, is_default: input.is_default || list.length === 0 }
  if (row.is_default) for (const a of list) a.is_default = false
  list.push(row)
  return c.json(row, 201)
})

merchantRoutes.put('/shop/return-addresses/:id', async (c) => {
  const { shopId } = need(c, 'shop.manage')
  const list = returnAddresses.get(shopId)!
  const row = list.find((a) => a.id === c.req.param('id'))
  if (!row) throw new Fail(404, 'NOT_FOUND', '退货地址不存在')
  const next = addressInput(await body(c))
  if (next.is_default) for (const a of list) a.is_default = false
  Object.assign(row, next, { is_default: next.is_default || row.is_default })
  return c.json(row)
})

merchantRoutes.delete('/shop/return-addresses/:id', (c) => {
  const { shopId } = need(c, 'shop.manage')
  const list = returnAddresses.get(shopId)!
  const index = list.findIndex((a) => a.id === c.req.param('id'))
  if (index === -1) throw new Fail(404, 'NOT_FOUND', '退货地址不存在')
  if (list[index].is_default) throw new Fail(422, 'DEFAULT_ADDRESS', '默认退货地址不能删除，请先把其他地址设为默认')
  list.splice(index, 1)
  return c.body(null, 204)
})

const usedBy = (id: string) => [...productShippingTemplate.values()].filter((v) => v === id).length

function templateInput(input: Partial<ShippingTemplateRow>): Omit<ShippingTemplateRow, 'id'> {
  if (input.charge_by !== 'count' && input.charge_by !== 'weight') throw new Fail(400, 'INVALID_ARGUMENT', '请选择计费方式', { fields: { charge_by: '必填' } })
  return {
    name: text(input.name, '模板名称', 30),
    charge_by: input.charge_by,
    first_unit: int(input.first_unit, '首件/首重', 1, 100),
    first_cents: int(input.first_cents, '首费', 0, 1_000_000),
    extra_unit: int(input.extra_unit, '续件/续重', 1, 100),
    extra_cents: int(input.extra_cents, '续费', 0, 1_000_000),
    free_threshold_cents: input.free_threshold_cents === undefined || input.free_threshold_cents === null ? undefined : int(input.free_threshold_cents, '包邮门槛', 1, 100_000_000),
    excluded_regions: Array.isArray(input.excluded_regions) ? input.excluded_regions.map(String) : [],
  }
}

merchantRoutes.get('/shop/shipping-templates', (c) => {
  const { shopId } = need(c, 'products.view')
  return c.json({ items: shippingTemplates.get(shopId)!.map((t) => ({ ...t, used_by: usedBy(t.id) })) })
})

merchantRoutes.post('/shop/shipping-templates', async (c) => {
  const { shopId } = need(c, 'shop.manage')
  const row = { id: nextId('ST'), ...templateInput(await body(c)) }
  shippingTemplates.get(shopId)!.push(row)
  return c.json({ ...row, used_by: 0 }, 201)
})

merchantRoutes.put('/shop/shipping-templates/:id', async (c) => {
  const { shopId } = need(c, 'shop.manage')
  const row = shippingTemplates.get(shopId)!.find((t) => t.id === c.req.param('id'))
  if (!row) throw new Fail(404, 'NOT_FOUND', '运费模板不存在')
  Object.assign(row, templateInput(await body(c)))
  return c.json({ ...row, used_by: usedBy(row.id) })
})

merchantRoutes.delete('/shop/shipping-templates/:id', (c) => {
  const { shopId } = need(c, 'shop.manage')
  const list = shippingTemplates.get(shopId)!
  const index = list.findIndex((t) => t.id === c.req.param('id'))
  if (index === -1) throw new Fail(404, 'NOT_FOUND', '运费模板不存在')
  const count = usedBy(list[index].id)
  if (count > 0) throw new Fail(409, 'TEMPLATE_IN_USE', `有 ${count} 件商品正在使用这个模板，不能删除`, { used_by: count })
  list.splice(index, 1)
  return c.body(null, 204)
})

function staffView(shopId: string, s: (typeof staffAccounts)[number]): ShopStaff {
  const m = s.memberships.find((x) => x.shop_id === shopId)!
  return { id: s.id, name: s.name, phone_masked: `${s.phone.slice(0, 3)}****${s.phone.slice(7)}`, role: m.role, joined_at: m.joined_at, last_login_at: s.last_login_at }
}

const INVITABLE: StaffRole[] = ['operator', 'service', 'finance']

merchantRoutes.get('/shop/staff', (c) => {
  const { shopId } = need(c, 'shop.manage')
  return c.json({ items: staffAccounts.filter((s) => s.memberships.some((m) => m.shop_id === shopId)).map((s) => staffView(shopId, s)) })
})

merchantRoutes.post('/shop/staff', async (c) => {
  const { shopId } = need(c, 'shop.manage')
  const input = await body<{ phone?: string; name?: string; role?: StaffRole }>(c)
  if (!/^1\d{10}$/.test(input.phone ?? '')) throw new Fail(400, 'INVALID_ARGUMENT', '请输入 11 位手机号', { fields: { phone: '格式不正确' } })
  if (!input.role || !INVITABLE.includes(input.role)) throw new Fail(400, 'INVALID_ARGUMENT', '请选择角色（不能邀请店主）', { fields: { role: '必填' } })
  const name = text(input.name, '姓名', 20)
  let account = staffAccounts.find((s) => s.phone === input.phone)
  if (account?.memberships.some((m) => m.shop_id === shopId)) throw new Fail(409, 'CONFLICT', '这位员工已经在店铺中')
  if (!account) {
    account = { id: nextId('STF').toLowerCase(), account: input.phone!, password: 'voyacart', name, phone: input.phone!, memberships: [] }
    staffAccounts.push(account)
  }
  account.memberships.push({ shop_id: shopId, role: input.role, joined_at: now() })
  return c.json(staffView(shopId, account), 201)
})

function shopStaff(shopId: string, id: string) {
  const row = staffAccounts.find((s) => s.id === id && s.memberships.some((m) => m.shop_id === shopId))
  if (!row) throw new Fail(404, 'NOT_FOUND', '员工不存在')
  return row
}

merchantRoutes.put('/shop/staff/:id', async (c) => {
  const { shopId, staff } = need(c, 'shop.manage')
  const row = shopStaff(shopId, c.req.param('id'))
  const input = await body<{ role?: StaffRole }>(c)
  if (row.id === staff.id) throw new Fail(422, 'CANNOT_CHANGE_SELF', '不能修改自己的角色')
  if (!input.role || !INVITABLE.includes(input.role)) throw new Fail(400, 'INVALID_ARGUMENT', '请选择角色', { fields: { role: '必填' } })
  row.memberships.find((m) => m.shop_id === shopId)!.role = input.role
  return c.json(staffView(shopId, row))
})

merchantRoutes.delete('/shop/staff/:id', (c) => {
  const { shopId, staff } = need(c, 'shop.manage')
  const row = shopStaff(shopId, c.req.param('id'))
  if (row.id === staff.id) throw new Fail(422, 'CANNOT_REMOVE_SELF', '店主不能移除自己')
  row.memberships = row.memberships.filter((m) => m.shop_id !== shopId)
  if (currentShop.get(row.id) === shopId) currentShop.delete(row.id)
  return c.body(null, 204)
})

/* ---------------- 消息与通知流 ---------------- */

merchantRoutes.get('/messages', (c) => {
  const { shopId } = need(c, 'messages.view')
  const type = c.req.query('type')
  const list = shopMessages(shopId).map((m) => ({ id: m.id, type: m.type, title: m.title, body: m.body, link: m.link, created_at: m.created_at, read: readMessages.has(`${shopId}:${m.id}`) }))
  const page = cursorPage(list.filter((m) => !type || m.type === type), c.req.query('cursor'), 20)
  return c.json({ ...page, unread: list.filter((m) => !m.read).length })
})

merchantRoutes.post('/messages/read', async (c) => {
  const { shopId } = need(c, 'messages.view')
  const input = await body<{ ids?: string[]; all?: boolean }>(c)
  const ids = input.all ? shopMessages(shopId).map((m) => m.id) : (input.ids ?? [])
  for (const id of ids) readMessages.add(`${shopId}:${id}`)
  return c.json({ unread: shopMessages(shopId).filter((m) => !readMessages.has(`${shopId}:${m.id}`)).length })
})

/**
 * 店铺通知流（M-MSG-02）：事件 ID 为 shopEvents 的序号；带 Last-Event-ID 时从断点之后重放，
 * 首次连接只推送此后的新事件。每 15 秒心跳。
 */
merchantRoutes.get('/events', (c) => {
  const { shopId } = need(c, 'messages.view')
  const header = c.req.header('Last-Event-ID')
  return streamSSE(c, async (stream) => {
    let sent = header ? Number(header) : shopEvents.length
    let beat = Date.now()
    await stream.writeSSE({ id: String(sent), event: 'ready', data: JSON.stringify({ type: 'ready' }) })
    while (!stream.aborted) {
      while (sent < shopEvents.length) {
        const e = shopEvents[sent]
        sent++
        if (e.shop_id !== shopId) continue
        await stream.writeSSE({ id: String(sent), event: e.type, data: JSON.stringify({ type: e.type, ref: e.ref, time: e.time, title: e.type === 'new_order' ? '新订单待发货' : '新的售后申请' }) })
      }
      if (Date.now() - beat > 15_000) {
        await stream.write(': ping\n\n')
        beat = Date.now()
      }
      await stream.sleep(1000)
    }
  })
})

/* ---------------- 商家助手扩展（M-AG-03、M-AG-04、自动化创建）：精确路径先于 /agent 子路由注册 ---------------- */

function assertAgent() {
  if (!agentState.available) throw new Fail(503, 'DEGRADED', '助手暂时不可用，其他功能不受影响', { feature: 'agent' })
}

merchantRoutes.post('/agent/product-drafts', async (c) => {
  const { shopId, staff } = need(c, 'products.edit')
  need(c, 'assistant.use')
  assertAgent()
  const input = await body<{ spu_id?: string; title?: string; category_id?: string; subtitle?: string; description?: string; attributes?: Record<string, string> }>(c)
  const base = input.spu_id ? productEdit(ownProduct(shopId, input.spu_id)) : undefined
  const category = input.category_id ?? base?.category_id ?? ''
  if (!categoryAttributes[category]) throw new Fail(400, 'INVALID_ARGUMENT', '请先选择类目', { fields: { category_id: '必填' } })
  const source = {
    title: text(input.title ?? base?.title, '商品标题', 60),
    category_id: category,
    subtitle: input.subtitle ?? base?.subtitle ?? '',
    description: input.description ?? base?.description ?? '',
    attributes: input.attributes ?? base?.attributes ?? {},
  }
  const id = nextId('PD')
  draftTasks.set(id, { id, shop_id: shopId, staff_id: staff.id, ready_at: Date.now() + 1500, suggestions: draftSuggestions(source) })
  return c.json({ task_id: id, status: 'running' }, 202)
})

merchantRoutes.get('/agent/product-drafts/:id', (c) => {
  const { shopId, staff } = need(c, 'products.edit')
  need(c, 'assistant.use')
  const task = draftTasks.get(c.req.param('id'))
  if (!task || task.shop_id !== shopId || task.staff_id !== staff.id) throw new Fail(404, 'NOT_FOUND', '补全任务不存在')
  if (Date.now() < task.ready_at) return c.json({ task_id: task.id, status: 'running' })
  return c.json({ task_id: task.id, status: 'succeeded', suggestions: task.suggestions, model_label: agentState.model_label })
})

merchantRoutes.get('/agent/aftersale-advice/:as_no', (c) => {
  const { shopId } = need(c, 'aftersale.view')
  assertAgent()
  const row = ownAftersale(shopId, c.req.param('as_no'))
  const { order: o, line } = lineOf(row.line_id)
  const buyerOrders = orders.filter((x) => x.buyer_id === o.buyer_id && x.paid_at)
  const buyerAs = aftersales.filter((a) => buyerOrders.some((x) => x.order_no === a.order_no))
  const rate = buyerOrders.length ? buyerAs.length / buyerOrders.length : 0
  const signed = o.status === 'completed' || Boolean(o.shipment?.events.some((e) => e.status === '已签收'))
  const facts = [
    { label: '订单状态', value: { pending_payment: '待付款', paid: '已付款未发货', shipped: '已发货', completed: '已完成', closed: '已关闭' }[o.status] },
    { label: '物流', value: o.shipment ? `${o.shipment.carrier} ${o.shipment.waybill_no} · ${o.shipment.events[0]?.description ?? '暂无轨迹'}` : '尚未发货' },
    { label: '申请金额', value: `${yuan(row.amount_cents)}（该商品实付 ${yuan(line.pay_cents)}）` },
    { label: '买家历史售后率', value: `${(rate * 100).toFixed(0)}%（${buyerAs.length} / ${buyerOrders.length} 单）` },
    { label: '店铺规则', value: '48 小时未处理仅退款将自动同意；收到退货 7 天未确认将自动确认' },
  ]
  let advice: AftersaleAdvice
  if (row.status === 'returned') {
    advice = { recommendation: 'approve', summary: `买家已寄回（运单 ${row.return_waybill}）。建议签收验货后确认收货并退款；若商品有人为损坏，可拍照后拒绝并写明原因。`, facts }
  } else if (row.type === 'refund_only' && o.status === 'paid') {
    advice = { recommendation: 'approve', summary: '订单还没发货，买家申请仅退款。直接同意可以避免发货后再拦截，处理成本最低。', facts }
  } else if (row.reason === '质量问题' || row.reason === '收到时已损坏') {
    advice = { recommendation: 'approve', summary: `买家反馈「${row.reason}」${row.description ? `：${row.description}` : ''}。建议同意退货退款，收到退货后检测；同批次如有多起同类反馈，需要排查批次问题。`, facts }
  } else if (rate > 0.5 && buyerOrders.length >= 3) {
    advice = { recommendation: 'negotiate', summary: '这位买家的历史售后率偏高。建议先沟通了解具体情况，必要时请其补充凭证。', facts }
  } else if (row.type === 'refund_only' && signed) {
    advice = { recommendation: 'reject', summary: '物流显示买家已签收，但申请的是仅退款。建议拒绝并引导买家改为退货退款。', facts }
  } else {
    advice = { recommendation: 'approve', summary: `原因「${row.reason}」属于常见的无责退货，买家售后记录正常，建议同意并提供退货地址。`, facts }
  }
  return c.json({ ...advice, disclaimer: '由助手根据订单、物流与店铺规则生成，仅供参考，不会自动执行。' })
})

/** 商家自动化创建（M-AG-06 的 POST）；列表、暂停、删除由共用助手接口提供。 */
merchantRoutes.post('/agent/automations', async (c) => {
  const { staff } = need(c, 'assistant.use')
  const input = await body<{ kind?: string; threshold?: number }>(c)
  const rules: Record<string, () => { title: string; rule_label: string }> = {
    stock_low: () => ({ title: '库存预警', rule_label: `任一规格可售 < ${int(input.threshold, '阈值', 1, 9999)} 件` }),
    bad_review: () => ({ title: '差评提醒', rule_label: `评分 ≤ ${int(input.threshold, '星级', 1, 3)} 星时提醒并起草回复` }),
    aftersale_timeout: () => ({ title: '售后即将超时提醒', rule_label: `距处理截止不足 ${int(input.threshold, '小时数', 1, 47)} 小时时提醒` }),
  }
  const rule = rules[input.kind ?? '']
  if (!rule) throw new Fail(400, 'INVALID_ARGUMENT', '请选择提醒类型', { fields: { kind: '必填' } })
  const row = { id: nextId('AU'), owner: staff.id, kind: input.kind as 'stock_low' | 'bad_review' | 'aftersale_timeout', ...rule(), status: 'active' as const, trigger_count: 0, created_at: now(), history: [] }
  automations.unshift(row)
  const { owner: _o, ...rest } = row
  return c.json(rest, 201)
})

/** 助手接口由根负责人维护（routes/agent.ts），请勿在此重复实现。 */
merchantRoutes.route('/agent', agentRoutes('merchant'))
