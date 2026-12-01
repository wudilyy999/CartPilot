import type { Context, MiddlewareHandler } from 'hono'
import { Hono } from 'hono'
import type {
  AdminCategory,
  AdminDashboard,
  AdminMe,
  AdminMerchantRow,
  AdminOrderRow,
  AdminWithdrawalRow,
  ArbitrationCase,
  AuditQueueItem,
  Campaign,
  MerchantApplicationRow,
  ModelRoute,
  SettlementBatch,
} from '@cartpilot/contracts'
import { issueToken, requireAuth } from '../auth'
import { Fail, body, pageParams, paginate } from '../http'
import { categories, product, products, shop, shops, sku, specLabel, toCard } from '../store/catalog'
import { historyOrders, phoneFingerprint } from '../store/ops-history'
import { licenseObjects } from '../store/merchant-extra'
import {
  ALL_PERMISSIONS,
  AUDIT_REJECT_TEMPLATES,
  AVAILABLE_MODELS,
  COMMISSION_PLANS,
  RUN_LABELS,
  agentRuns,
  aiMetrics,
  aiSwitches,
  alerts,
  applicationDecisions,
  arbitrationSeeds,
  audit,
  auditLogs,
  auditSubmissions,
  blocklist,
  categoryNodes,
  commissions,
  deadLetters,
  evalCandidates,
  evalRuns,
  evalSuiteRows,
  evalSuites,
  flashMeta,
  fullReductions,
  jobs,
  login,
  minuteSeries,
  modelRoutes,
  mqTopics,
  opsSwitches,
  outbox,
  permissionTree,
  permissionsOf,
  rateLimits,
  reconciliation,
  riskEvents,
  riskRules,
  roles,
  settlementBatches,
  staff,
  staffById,
  startEval,
  toRole,
  toStaff,
  violations,
  type StaffRow,
} from '../store/ops'
import {
  ACTIVE_AS,
  aftersaleOps,
  aftersales,
  applications,
  couponTemplates,
  decideApplication,
  decideWithdrawal,
  flashRegistrations,
  flashSessions,
  ledgerEntries,
  lineOf,
  merchantAccounts,
  nextId,
  now,
  orders,
  settleShop,
  withdrawals,
} from '../store/trade'

/**
 * 运营网关 /api/admin/v1（docs/platform/06）。
 * 令牌形如 demo-admin-{staff_id}.{会话版本}；权限点在每个接口上校验；所有写操作经 write() 记审计（成功与失败都记）。
 */
export const adminRoutes = new Hono()

const me = (c: Context) => c.get('staff' as never) as StaffRow
const ip = (c: Context) => c.req.header('X-Forwarded-For') ?? '127.0.0.1'

/** 校验会话版本：账号停用或角色权限变更后旧令牌失效。 */
const session: MiddlewareHandler = async (c, next) => {
  const [id, version] = (c.get('subject' as never) as string).split('.')
  const row = staff.find((s) => s.id === id)
  if (!row || row.status !== 'active' || String(row.session_version) !== version) throw new Fail(401, 'UNAUTHENTICATED', '登录已失效，请重新登录')
  c.set('staff' as never, row as never)
  await next()
}

function can(permission: string): MiddlewareHandler {
  return async (c, next) => {
    if (!permissionsOf(me(c)).includes(permission)) throw new Fail(403, 'PERMISSION_DENIED', '没有执行此操作的权限', { permission })
    await next()
  }
}

/** 写操作：执行并记录审计（失败也记录后再抛出）。 */
async function write<T>(c: Context, permission: string, target: string, summary: string, work: () => T) {
  try {
    const result = work()
    audit(me(c).name, permission, target, summary, 'succeeded', ip(c))
    return result
  } catch (error) {
    audit(me(c).name, permission, target, `${summary}（失败：${(error as Error).message}）`, 'failed', ip(c))
    throw error
  }
}

function required(value: string | undefined, label: string) {
  const text = value?.trim()
  if (!text) throw new Fail(400, 'INVALID_ARGUMENT', `请填写${label}`, { fields: { [label]: 'required' } })
  if (text.length > 500) throw new Fail(400, 'INVALID_ARGUMENT', `${label}不能超过 500 字`)
  return text
}

const yuan = (cents: number) => `¥${(cents / 100).toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`
const categoryName = (id: string) => categories.find((x) => x.id === id)?.name ?? id

/* ---------------- 账号 A-AUTH ---------------- */

adminRoutes.post('/auth/sessions', async (c) => {
  const input = await body<{ username?: string; password?: string; totp?: string }>(c)
  const row = login(required(input.username, '账号'), required(input.password, '密码'), required(input.totp, '动态口令'))
  return c.json({ ...issueToken('admin', `${row.id}.${row.session_version}`), expires_in: 600 }, 201)
})

adminRoutes.use('*', requireAuth('admin'), session)

adminRoutes.delete('/auth/sessions/current', (c) => c.body(null, 204))

adminRoutes.get('/me', (c) => {
  const row = me(c)
  return c.json({ staff: { id: row.id, name: row.name, title: row.title }, permissions: permissionsOf(row) } satisfies AdminMe)
})

/* ---------------- 看板 A-DASH-01 ---------------- */

adminRoutes.get('/dashboard/realtime', can('dashboard:view'), (c) => {
  const series = minuteSeries()
  const minutesToday = (Date.now() / 60_000 + 480) % 1440
  const live = flashSessions[0]
  const total = live.items.reduce((sum, i) => sum + i.total, 0)
  const sold = live.items.reduce((sum, i) => sum + i.total - i.remaining, 0)
  const meta = flashMeta.get(live.id)!
  meta.requests += 40 + Math.round(Math.random() * 60)
  const realGmv = orders.filter((o) => o.paid_at?.slice(0, 10) === now().slice(0, 10)).reduce((sum, o) => sum + o.pay_cents, 0)
  const hourGmv = series.reduce((sum, m) => sum + m.gmv_cents, 0)
  const hourOrders = series.reduce((sum, m) => sum + m.orders, 0)
  const result: AdminDashboard = {
    gmv_today_cents: Math.round((hourGmv * minutesToday) / 60 * 0.82) + realGmv,
    orders_today: Math.round((hourOrders * minutesToday) / 60 * 0.82),
    pay_success_rate: 0.962,
    aftersale_rate: 0.031,
    minute_series: series,
    flash_live: { session: live.title, requests: meta.requests, passed: meta.passed, sold, total },
    health: [
      { service: 'buyer-gateway', error_rate: 0.0012, p99_ms: 182, status: 'ok' },
      { service: 'order', error_rate: 0.0008, p99_ms: 96, status: 'ok' },
      { service: 'payment', error_rate: 0.0021, p99_ms: 240, status: 'ok' },
      { service: 'inventory', error_rate: 0.0004, p99_ms: 41, status: 'ok' },
      { service: 'settlement', error_rate: 0.014, p99_ms: 920, status: 'warn' },
      { service: 'search', error_rate: 0.0031, p99_ms: 310, status: 'ok' },
      { service: 'agent', error_rate: 0.009, p99_ms: 7_400, status: 'ok' },
      { service: 'llm-gateway', error_rate: 0.018, p99_ms: 11_200, status: 'warn' },
    ],
    mq: {
      backlog: mqTopics.reduce((sum, t) => sum + t.backlog, 0),
      dead_letters: deadLetters.filter((d) => d.status === 'open').length,
      outbox_pending: outbox.reduce((sum, o) => sum + o.pending, 0),
      outbox_oldest_s: Math.max(...outbox.map((o) => o.oldest_s)),
    },
    alerts,
  }
  return c.json(result)
})

/* ---------------- 商家 A-MER ---------------- */

adminRoutes.get('/merchants/applications', can('merchant:application:view'), (c) => {
  const status = c.req.query('status') ?? 'pending_review'
  const { page, pageSize } = pageParams(c)
  const rows = applications
    .filter((a) => a.status !== 'draft' && (status === 'all' || a.status === status))
    .map((a) => ({ id: a.id, entity_name: a.entity_name, shop_name: a.shop_name, entity_type: a.entity_type, categories: a.categories.map(categoryName), submitted_at: a.submitted_at!, status: a.status as MerchantApplicationRow['status'], risk_flags: a.risk_flags }) satisfies MerchantApplicationRow)
  return c.json({ ...paginate(rows, page, pageSize), commission_plans: COMMISSION_PLANS })
})

adminRoutes.get('/merchants/applications/:id', can('merchant:application:view'), (c) => {
  const row = applications.find((a) => a.id === c.req.param('id'))
  if (!row || row.status === 'draft') throw new Fail(404, 'NOT_FOUND', '入驻申请不存在')
  return c.json({ ...row, category_names: row.categories.map(categoryName), decision: applicationDecisions.get(row.id) })
})

adminRoutes.get('/merchants/applications/:id/licenses/:key', can('merchant:application:view'), (c) => {
  const key = c.req.param('key')
  const row = applications.find((a) => a.id === c.req.param('id'))
  const file = licenseObjects.get(key)
  if (!row || row.status === 'draft' || String(row.version) !== c.req.query('version') || !row.license_images.includes(key) || file?.staff !== row.applicant)
    throw new Fail(404, 'NOT_FOUND', '资质图片不存在')
  return c.json({ content_type: file.content_type, base64: file.base64 })
})

adminRoutes.post('/merchants/applications/:id/decision', can('merchant:application:decide'), async (c) => {
  const id = c.req.param('id')
  const input = await body<{ decision?: 'approve' | 'reject'; reason?: string; commission_plan?: string; categories?: string[] }>(c)
  if (input.decision !== 'approve' && input.decision !== 'reject') throw new Fail(400, 'INVALID_ARGUMENT', '请选择通过或驳回')
  if (input.decision === 'approve' && !COMMISSION_PLANS.some((p) => p.id === input.commission_plan)) throw new Fail(400, 'INVALID_ARGUMENT', '请选择佣金方案')
  const reason = input.decision === 'reject' ? required(input.reason, '驳回原因') : undefined
  const row = await write(c, 'merchant:application:decide', `入驻申请 ${id}`, input.decision === 'approve' ? `通过，佣金方案 ${input.commission_plan}` : `驳回：${reason}`, () => {
    const decided = decideApplication(id, input.decision!, reason)
    if (input.decision === 'approve') applicationDecisions.set(id, { plan: input.commission_plan!, categories: input.categories?.length ? input.categories : decided.categories, actor: me(c).name, time: now() })
    return decided
  })
  return c.json(row)
})

function merchantRow(shopId: string): AdminMerchantRow {
  const s = shop(shopId)
  const own = products.filter((p) => p.shop_id === shopId)
  const live = orders.filter((o) => o.shop_id === shopId && o.status !== 'closed')
  const hist = historyOrders.filter((o) => o.shop_id === shopId && o.status !== 'closed')
  return {
    shop_id: s.id,
    name: s.name,
    status: s.status,
    categories: [...new Set(own.map((p) => categoryName(p.category_id)))],
    gmv_30d_cents: live.reduce((sum, o) => sum + o.pay_cents, 0) + hist.reduce((sum, o) => sum + o.pay_cents, 0) * 37,
    orders_30d: live.length + hist.length * 37,
    refund_rate: Number((0.012 + (s.name.length % 5) * 0.007).toFixed(3)),
    rating: s.rating,
    violations: violations[s.id]?.length ?? 0,
    opened_at: s.opened_at,
  }
}

adminRoutes.get('/merchants', can('merchant:view'), (c) => {
  const q = c.req.query('q')?.trim()
  const status = c.req.query('status')
  const { page, pageSize } = pageParams(c)
  const rows = shops.filter((s) => (!q || s.name.includes(q) || s.id.includes(q)) && (!status || s.status === status)).map((s) => merchantRow(s.id))
  return c.json(paginate(rows, page, pageSize))
})

adminRoutes.get('/merchants/:shopId', can('merchant:view'), (c) => {
  const shopId = c.req.param('shopId')
  if (!shops.some((s) => s.id === shopId)) throw new Fail(404, 'NOT_FOUND', '商家不存在')
  const account = merchantAccounts.get(shopId)!
  const row = merchantRow(shopId)
  return c.json({
    ...row,
    intro: shop(shopId).intro,
    product_count: products.filter((p) => p.shop_id === shopId).length,
    on_sale_count: products.filter((p) => p.shop_id === shopId && p.status === 'on_sale').length,
    account: { pending_cents: account.pending, available_cents: account.available, frozen_cents: account.frozen },
    active: { orders: orders.filter((o) => o.shop_id === shopId && ['pending_payment', 'paid', 'shipped'].includes(o.status)).length, aftersales: aftersales.filter((a) => a.shop_id === shopId && ACTIVE_AS.includes(a.status)).length },
    violation_records: violations[shopId] ?? [],
    trend: Array.from({ length: 14 }, (_, i) => ({ date: new Date(Date.now() - (13 - i) * 86400_000 + 8 * 3600_000).toISOString().slice(5, 10), gmv_cents: Math.round((row.gmv_30d_cents / 30) * (0.75 + 0.5 * Math.abs(Math.sin(i * 0.7 + shopId.length)))) })),
  })
})

adminRoutes.post('/merchants/:shopId/freeze', can('merchant:freeze'), async (c) => {
  const s = shop(c.req.param('shopId'))
  const reason = required((await body<{ reason?: string }>(c)).reason, '冻结原因')
  await write(c, 'merchant:freeze', `商家 ${s.name}`, `冻结：${reason}`, () => {
    if (s.status !== 'active') throw new Fail(409, 'CONFLICT', '商家当前不是营业状态', { current_status: s.status })
    s.status = 'frozen'
  })
  return c.json(merchantRow(s.id))
})

adminRoutes.post('/merchants/:shopId/unfreeze', can('merchant:freeze'), async (c) => {
  const s = shop(c.req.param('shopId'))
  const reason = required((await body<{ reason?: string }>(c)).reason, '解冻原因')
  await write(c, 'merchant:freeze', `商家 ${s.name}`, `解冻：${reason}`, () => {
    if (s.status !== 'frozen') throw new Fail(409, 'CONFLICT', '商家当前不是冻结状态', { current_status: s.status })
    s.status = 'active'
  })
  return c.json(merchantRow(s.id))
})

adminRoutes.post('/merchants/:shopId/terminate', can('merchant:terminate'), async (c) => {
  const s = shop(c.req.param('shopId'))
  const reason = required((await body<{ reason?: string }>(c)).reason, '清退原因')
  await write(c, 'merchant:terminate', `商家 ${s.name}`, `清退：${reason}`, () => {
    if (s.status === 'terminated') throw new Fail(409, 'CONFLICT', '商家已清退', { current_status: s.status })
    const account = merchantAccounts.get(s.id)!
    const funds = account.pending + account.available + account.frozen
    const blockers = [
      ...(orders.some((o) => o.shop_id === s.id && ['pending_payment', 'paid', 'shipped'].includes(o.status)) ? ['有进行中的订单'] : []),
      ...(aftersales.some((a) => a.shop_id === s.id && ACTIVE_AS.includes(a.status)) ? ['有进行中的售后'] : []),
      ...(funds > 0 ? [`有未结清资金 ${yuan(funds)}`] : []),
    ]
    if (blockers.length) throw new Fail(422, 'TERMINATE_BLOCKED', `暂不能清退：${blockers.join('、')}`, { blockers })
    s.status = 'terminated'
  })
  return c.json(merchantRow(s.id))
})

/* ---------------- 商品与类目 A-PROD / A-CAT ---------------- */

adminRoutes.get('/products/audit-queue', can('product:audit'), (c) => {
  const risk = c.req.query('risk')
  const { page, pageSize } = pageParams(c)
  const previewOn = aiSwitches.find((s) => s.key === 'product_audit')!.enabled
  const rows = auditSubmissions
    .filter((s) => s.status === 'pending' && (!risk || s.ai_review.risk === risk))
    .map((s) => ({ spu_id: s.spu_id, title: s.title, image: s.image, shop_name: shop(s.shop_id).name, category: categoryName(s.category_id), price_range: s.price_range, submitted_at: s.submitted_at, ai_review: previewOn ? s.ai_review : { risk: 'low' as const, findings: [] } }) satisfies AuditQueueItem)
  return c.json({ ...paginate(rows, page, pageSize), reject_templates: AUDIT_REJECT_TEMPLATES, degraded: previewOn ? undefined : ['product_audit'] })
})

adminRoutes.post('/products/audit', can('product:audit'), async (c) => {
  const input = await body<{ spu_ids?: string[]; decision?: 'approve' | 'reject'; template?: string; note?: string }>(c)
  if (!input.spu_ids?.length || input.spu_ids.length > 50) throw new Fail(400, 'INVALID_ARGUMENT', '请选择 1–50 件商品')
  if (input.decision !== 'approve' && input.decision !== 'reject') throw new Fail(400, 'INVALID_ARGUMENT', '请选择通过或驳回')
  const reason = input.decision === 'reject' ? `${required(input.template, '驳回原因')}${input.note?.trim() ? '：' + input.note.trim() : ''}` : undefined
  const results = await write(c, 'product:audit', `商品 ${input.spu_ids.join('、')}`, input.decision === 'approve' ? '审核通过' : `驳回：${reason}`, () =>
    input.spu_ids!.map((id) => {
      const row = auditSubmissions.find((s) => s.spu_id === id)
      if (!row) return { spu_id: id, ok: false, message: '商品不存在' }
      if (row.status !== 'pending') return { spu_id: id, ok: false, message: '已被其他审核员处理' }
      row.status = input.decision === 'approve' ? 'approved' : 'rejected'
      row.reject_reason = reason
      row.disagreement = (input.decision === 'approve') === (row.ai_review.risk === 'high')
      return { spu_id: id, ok: true, disagreement: row.disagreement }
    }),
  )
  return c.json({ results })
})

adminRoutes.get('/products', can('product:view'), (c) => {
  const q = c.req.query('q')?.trim()
  const shopId = c.req.query('shop_id')
  const status = c.req.query('status')
  const { page, pageSize } = pageParams(c)
  const rows = products
    .filter((p) => (!q || p.title.includes(q) || p.id === q || p.brand.includes(q)) && (!shopId || p.shop_id === shopId) && (!status || p.status === status))
    .map((p) => ({ spu_id: p.id, title: p.title, image: p.image, brand: p.brand, shop_id: p.shop_id, shop_name: shop(p.shop_id).name, category: categoryName(p.category_id), price_cents: toCard(p).price_cents, stock: p.skus.reduce((sum, s) => sum + s.stock.available, 0), sales: p.sales, status: p.status, reason: p.reject_reason, updated_at: p.updated_at }))
  return c.json({ ...paginate(rows, page, pageSize), shops: shops.map((s) => ({ id: s.id, name: s.name })) })
})

adminRoutes.post('/products/:spuId/takedown', can('product:takedown'), async (c) => {
  const p = product(c.req.param('spuId'))
  if (!p) throw new Fail(404, 'NOT_FOUND', '商品不存在')
  const reason = required((await body<{ reason?: string }>(c)).reason, '下架原因')
  await write(c, 'product:takedown', `商品 ${p.id} ${p.title}`, `强制下架：${reason}`, () => {
    if (p.status !== 'on_sale') throw new Fail(409, 'CONFLICT', '商品当前不在售', { current_status: p.status })
    Object.assign(p, { status: 'taken_down', reject_reason: reason, updated_at: now() })
  })
  return c.json({ spu_id: p.id, status: p.status })
})

adminRoutes.post('/products/:spuId/restore', can('product:takedown'), async (c) => {
  const p = product(c.req.param('spuId'))
  if (!p) throw new Fail(404, 'NOT_FOUND', '商品不存在')
  const reason = required((await body<{ reason?: string }>(c)).reason, '恢复原因')
  await write(c, 'product:takedown', `商品 ${p.id} ${p.title}`, `恢复上架：${reason}`, () => {
    if (p.status !== 'taken_down') throw new Fail(409, 'CONFLICT', '商品不是违规下架状态', { current_status: p.status })
    Object.assign(p, { status: 'on_sale', reject_reason: undefined, updated_at: now() })
  })
  return c.json({ spu_id: p.id, status: p.status })
})

function categoryTree(): AdminCategory[] {
  return categories.map((l1) => {
    const rate = commissions.get(l1.id)!.rate_bp
    const children = categoryNodes.filter((n) => n.parent_id === l1.id).map((l2) => ({
      id: l2.id,
      name: l2.name,
      parent_id: l1.id,
      level: 2 as const,
      commission_rate_bp: rate,
      product_count: 0,
      children: categoryNodes.filter((n) => n.parent_id === l2.id).map((l3) => ({ id: l3.id, name: l3.name, parent_id: l2.id, level: 3 as const, commission_rate_bp: rate, product_count: 0, attributes: l3.attributes })),
    }))
    return { id: l1.id, name: l1.name, level: 1 as const, commission_rate_bp: rate, product_count: products.filter((p) => p.category_id === l1.id).length, children }
  })
}

adminRoutes.get('/categories', can('category:view'), (c) => c.json({ items: categoryTree(), commission_history: Object.fromEntries([...commissions].map(([id, v]) => [id, v.history])) }))

adminRoutes.post('/categories', can('category:edit'), async (c) => {
  const input = await body<{ name?: string; parent_id?: string }>(c)
  const name = required(input.name, '类目名称')
  const parentLevel = categories.some((x) => x.id === input.parent_id) ? 1 : categoryNodes.find((n) => n.id === input.parent_id)?.level
  if (!parentLevel) throw new Fail(400, 'INVALID_ARGUMENT', '请选择上级类目')
  if (parentLevel === 3) throw new Fail(422, 'CATEGORY_DEPTH_EXCEEDED', '类目最多三级')
  const node = await write(c, 'category:edit', `类目 ${name}`, `新增 ${parentLevel + 1} 级类目`, () => {
    const row = { id: nextId('cat-'), name, parent_id: input.parent_id!, level: (parentLevel + 1) as 2 | 3, attributes: [] }
    categoryNodes.push(row)
    return row
  })
  return c.json(node, 201)
})

adminRoutes.put('/categories/:id', can('category:edit'), async (c) => {
  const node = categoryNodes.find((n) => n.id === c.req.param('id'))
  if (!node) throw new Fail(404, 'NOT_FOUND', '类目不存在（一级类目由目录服务维护）')
  const name = required((await body<{ name?: string }>(c)).name, '类目名称')
  await write(c, 'category:edit', `类目 ${node.name}`, `重命名为 ${name}`, () => (node.name = name))
  return c.json(node)
})

adminRoutes.get('/categories/:id/attributes', can('category:view'), (c) => {
  const node = categoryNodes.find((n) => n.id === c.req.param('id') && n.level === 3)
  if (!node) throw new Fail(404, 'NOT_FOUND', '只有三级类目有属性模板')
  return c.json({ items: node.attributes })
})

adminRoutes.put('/categories/:id/attributes', can('category:edit'), async (c) => {
  const node = categoryNodes.find((n) => n.id === c.req.param('id') && n.level === 3)
  if (!node) throw new Fail(404, 'NOT_FOUND', '只有三级类目有属性模板')
  const items = (await body<{ items?: typeof node.attributes }>(c)).items ?? []
  for (const item of items) {
    if (!item.name?.trim()) throw new Fail(400, 'INVALID_ARGUMENT', '属性名不能为空')
    if ((item.input_type === 'select' || item.input_type === 'multi_select') && !item.options?.length) throw new Fail(400, 'INVALID_ARGUMENT', `「${item.name}」需要至少一个可选值`)
  }
  if (new Set(items.map((i) => i.name.trim())).size !== items.length) throw new Fail(400, 'INVALID_ARGUMENT', '属性名不能重复')
  await write(c, 'category:edit', `类目 ${node.name} 属性模板`, `保存 ${items.length} 个属性`, () => (node.attributes = items))
  return c.json({ items: node.attributes })
})

adminRoutes.put('/categories/:id/commission', can('category:edit'), async (c) => {
  const id = c.req.param('id')
  const entry = commissions.get(id)
  if (!entry) throw new Fail(404, 'NOT_FOUND', '佣金按一级类目配置')
  const input = await body<{ rate_bp?: number; reason?: string }>(c)
  if (!Number.isInteger(input.rate_bp) || input.rate_bp! < 0 || input.rate_bp! > 3000) throw new Fail(400, 'INVALID_ARGUMENT', '佣金比例须在 0%–30% 之间')
  const reason = required(input.reason, '调整原因')
  await write(c, 'category:edit', `类目 ${categoryName(id)} 佣金`, `${entry.rate_bp / 100}% → ${input.rate_bp! / 100}%：${reason}`, () => {
    entry.rate_bp = input.rate_bp!
    entry.history.unshift({ rate_bp: input.rate_bp!, effective_at: now(), actor: me(c).name })
  })
  return c.json(entry)
})

/* ---------------- 营销 A-MKT ---------------- */

function campaigns(): Campaign[] {
  const coupons = couponTemplates.filter((t) => t.issuer === 'platform').map((t): Campaign => ({
    id: t.id,
    kind: 'platform_coupon',
    title: t.title,
    period: { from: t.valid_from, to: t.valid_to },
    status: t.status === 'active' ? 'live' : t.status === 'scheduled' ? 'scheduled' : 'stopped',
    metrics: [
      { label: '已领', value: `${Math.round(t.total * (1 - t.remaining_ratio)).toLocaleString('zh-CN')} / ${t.total.toLocaleString('zh-CN')}` },
      { label: '核销', value: t.used.toLocaleString('zh-CN') },
      { label: '每人限领', value: `${t.per_user_limit} 张` },
    ],
  }))
  const reductions = fullReductions.map((f): Campaign => ({
    id: f.id,
    kind: 'full_reduction',
    title: f.title,
    period: { from: f.from, to: f.to },
    status: f.status,
    metrics: [
      { label: '档位', value: f.tiers.map((t) => `满${t.threshold_cents / 100}减${t.off_cents / 100}`).join(' / ') },
      { label: '参与店铺', value: String(f.joined_shops) },
      { label: '订单', value: f.orders.toLocaleString('zh-CN') },
    ],
  }))
  const flash = flashSessions.map((s): Campaign => {
    const regs = flashRegistrations.filter((r) => r.session_id === s.id)
    return {
      id: s.id,
      kind: 'flash_session',
      title: s.title,
      period: { from: s.starts_at, to: s.ends_at },
      status: new Date(s.starts_at).getTime() > Date.now() ? 'scheduled' : new Date(s.ends_at).getTime() < Date.now() ? 'ended' : 'live',
      metrics: [
        { label: '商品', value: String(s.items.length) },
        { label: '活动库存', value: s.items.reduce((sum, i) => sum + i.total, 0).toLocaleString('zh-CN') },
        { label: '待审报名', value: String(regs.filter((r) => r.status === 'pending').length) },
      ],
      warmup: flashMeta.get(s.id)!.warmup,
    }
  })
  return [...flash, ...reductions, ...coupons]
}

adminRoutes.get('/campaigns', can('marketing:view'), (c) => c.json({ items: campaigns() }))

adminRoutes.post('/campaigns/coupons', can('marketing:edit'), async (c) => {
  const input = await body<{ title?: string; kind?: 'full_reduction' | 'discount'; threshold_cents?: number; value?: number; total?: number; per_user_limit?: number; valid_from?: string; valid_to?: string }>(c)
  const title = required(input.title, '券名称')
  if (input.kind !== 'full_reduction' && input.kind !== 'discount') throw new Fail(400, 'INVALID_ARGUMENT', '请选择券类型')
  if (!Number.isInteger(input.threshold_cents) || input.threshold_cents! < 0) throw new Fail(400, 'INVALID_ARGUMENT', '门槛金额不正确')
  if (input.kind === 'full_reduction' && (!Number.isInteger(input.value) || input.value! <= 0 || input.value! >= input.threshold_cents!)) throw new Fail(400, 'INVALID_ARGUMENT', '减免金额须大于 0 且小于门槛')
  if (input.kind === 'discount' && (!Number.isInteger(input.value) || input.value! < 50 || input.value! > 99)) throw new Fail(400, 'INVALID_ARGUMENT', '折扣须在 50–99 之间（85 表示 85 折）')
  if (!Number.isInteger(input.total) || input.total! <= 0 || !Number.isInteger(input.per_user_limit) || input.per_user_limit! <= 0) throw new Fail(400, 'INVALID_ARGUMENT', '发行量与每人限领须为正整数')
  if (!input.valid_from || !input.valid_to || input.valid_from >= input.valid_to) throw new Fail(400, 'INVALID_ARGUMENT', '有效期不正确')
  const row = await write(c, 'marketing:edit', `平台券 ${title}`, `创建，发行 ${input.total} 张，平台承担成本`, () => {
    const t = { id: nextId('ct-'), issuer: 'platform' as const, kind: input.kind!, title, threshold_cents: input.threshold_cents!, value: input.value!, valid_to: input.valid_to!, remaining_ratio: 1, claimed: 0, per_user_limit: input.per_user_limit!, total: input.total!, used: 0, valid_from: input.valid_from!, status: (input.valid_from! > now() ? 'scheduled' : 'active') as 'scheduled' | 'active' }
    couponTemplates.push(t)
    return t
  })
  return c.json(row, 201)
})

adminRoutes.post('/campaigns/full-reduction', can('marketing:edit'), async (c) => {
  const input = await body<{ title?: string; tiers?: { threshold_cents: number; off_cents: number }[]; from?: string; to?: string }>(c)
  const title = required(input.title, '活动名称')
  if (!input.tiers?.length || input.tiers.some((t) => !Number.isInteger(t.threshold_cents) || !Number.isInteger(t.off_cents) || t.off_cents <= 0 || t.off_cents >= t.threshold_cents)) throw new Fail(400, 'INVALID_ARGUMENT', '满减档位不正确')
  if (!input.from || !input.to || input.from >= input.to) throw new Fail(400, 'INVALID_ARGUMENT', '活动时间不正确')
  const row = await write(c, 'marketing:edit', `满减活动 ${title}`, `创建 ${input.tiers.length} 档跨店满减`, () => {
    const r = { id: nextId('fr-'), title, tiers: input.tiers!, from: input.from!, to: input.to!, status: (input.from! > now() ? 'scheduled' : 'live') as 'scheduled' | 'live', joined_shops: 0, orders: 0 }
    fullReductions.unshift(r)
    return r
  })
  return c.json(row, 201)
})

adminRoutes.post('/flash-sales/sessions', can('flash:manage'), async (c) => {
  const input = await body<{ title?: string; starts_at?: string; ends_at?: string; register_deadline?: string }>(c)
  const title = required(input.title, '场次名称')
  if (!input.starts_at || !input.ends_at || !input.register_deadline) throw new Fail(400, 'INVALID_ARGUMENT', '请填写开始、结束与报名截止时间')
  if (!(input.register_deadline < input.starts_at && input.starts_at < input.ends_at)) throw new Fail(400, 'INVALID_ARGUMENT', '须满足：报名截止 < 开始 < 结束')
  if (input.starts_at <= now()) throw new Fail(400, 'INVALID_ARGUMENT', '开始时间必须晚于现在')
  const row = await write(c, 'flash:manage', `秒杀场次 ${title}`, '创建场次', () => {
    const s = { id: nextId('fs-'), title, starts_at: input.starts_at!, ends_at: input.ends_at!, items: [] }
    flashSessions.push(s)
    flashMeta.set(s.id, { register_deadline: input.register_deadline!, warmup: 'not_started', requests: 0, passed: 0 })
    return s
  })
  return c.json(row, 201)
})

adminRoutes.get('/flash-sales/sessions/:id', can('marketing:view'), (c) => {
  const s = flashSessions.find((x) => x.id === c.req.param('id'))
  if (!s) throw new Fail(404, 'NOT_FOUND', '场次不存在')
  const meta = flashMeta.get(s.id)!
  return c.json({
    id: s.id,
    title: s.title,
    starts_at: s.starts_at,
    ends_at: s.ends_at,
    register_deadline: meta.register_deadline,
    warmup: meta.warmup,
    warmup_checked_at: meta.warmup_checked_at,
    items: s.items.map((i) => {
      const found = sku(i.sku_id)!
      return { activity_sku_id: i.activity_sku_id, title: found.product.title, image: found.product.image, spec_label: specLabel(found.sku.spec), flash_price_cents: i.flash_price_cents, price_cents: found.sku.price_cents, total: i.total, remaining: i.remaining }
    }),
    registrations: flashRegistrations.filter((r) => r.session_id === s.id).map((r) => {
      const found = sku(r.sku_id)!
      return { id: r.id, shop_name: shop(r.shop_id).name, title: found.product.title, image: found.product.image, spec_label: specLabel(found.sku.spec), price_cents: found.sku.price_cents, flash_price_cents: r.flash_price_cents, quantity: r.quantity, per_user_limit: r.per_user_limit, status: r.status, reject_reason: r.reject_reason, created_at: r.created_at }
    }),
  })
})

adminRoutes.post('/flash-sales/registrations/:id/decision', can('flash:manage'), async (c) => {
  const r = flashRegistrations.find((x) => x.id === c.req.param('id'))
  if (!r) throw new Fail(404, 'NOT_FOUND', '报名不存在')
  const input = await body<{ decision?: 'approve' | 'reject'; reason?: string }>(c)
  if (input.decision !== 'approve' && input.decision !== 'reject') throw new Fail(400, 'INVALID_ARGUMENT', '请选择通过或驳回')
  const reason = input.decision === 'reject' ? required(input.reason, '驳回原因') : undefined
  await write(c, 'flash:manage', `秒杀报名 ${r.id}`, input.decision === 'approve' ? '通过' : `驳回：${reason}`, () => {
    if (r.status !== 'pending') throw new Fail(409, 'CONFLICT', '报名已被处理', { current_status: r.status })
    const s = flashSessions.find((x) => x.id === r.session_id)!
    if (new Date(s.starts_at).getTime() <= Date.now()) throw new Fail(422, 'SESSION_STARTED', '场次已开始，不能再审核报名')
    r.status = input.decision === 'approve' ? 'approved' : 'rejected'
    r.reject_reason = reason
    if (r.status === 'approved') {
      s.items.push({ activity_sku_id: `fa-${r.sku_id}-${r.id}`, sku_id: r.sku_id, flash_price_cents: r.flash_price_cents, total: r.quantity, remaining: r.quantity, per_user_limit: r.per_user_limit })
      flashMeta.get(s.id)!.warmup = 'not_started'
    }
  })
  return c.json({ id: r.id, status: r.status })
})

adminRoutes.post('/flash-sales/sessions/:id/warmup', can('flash:manage'), async (c) => {
  const s = flashSessions.find((x) => x.id === c.req.param('id'))
  if (!s) throw new Fail(404, 'NOT_FOUND', '场次不存在')
  const meta = flashMeta.get(s.id)!
  await write(c, 'flash:manage', `秒杀场次 ${s.title}`, '手动预热：活动库存写入缓存并重建售罄位图', () => {
    if (new Date(s.ends_at).getTime() < Date.now()) throw new Fail(422, 'SESSION_ENDED', '场次已结束')
    if (s.items.length === 0) throw new Fail(422, 'SESSION_EMPTY', '场次还没有通过审核的商品')
    meta.warmup = 'ready'
    meta.warmup_checked_at = now()
  })
  return c.json({ warmup: meta.warmup, checked_at: meta.warmup_checked_at })
})

adminRoutes.get('/flash-sales/sessions/:id/warmup-status', can('marketing:view'), (c) => {
  const s = flashSessions.find((x) => x.id === c.req.param('id'))
  if (!s) throw new Fail(404, 'NOT_FOUND', '场次不存在')
  const meta = flashMeta.get(s.id)!
  return c.json({
    warmup: meta.warmup,
    checked_at: meta.warmup_checked_at,
    items: s.items.map((i, index) => ({ activity_sku_id: i.activity_sku_id, title: sku(i.sku_id)!.product.title, db_remaining: i.remaining, cache_remaining: meta.warmup === 'not_started' ? null : meta.warmup === 'mismatch' && index === 1 ? i.remaining - 3 : i.remaining })),
  })
})

/* ---------------- 订单与售后 A-ORD / A-AS ---------------- */

const BUYER_PHONE_FP = phoneFingerprint('13812345678')

adminRoutes.get('/orders', can('order:view'), (c) => {
  const q = { order_no: c.req.query('order_no')?.trim(), phone: c.req.query('buyer_phone')?.trim(), shop: c.req.query('shop_id'), from: c.req.query('from'), to: c.req.query('to') }
  const { page, pageSize } = pageParams(c)
  const indexOn = opsSwitches.find((s) => s.key === 'order_index')!.enabled
  if (q.phone && !/^1\d{10}$/.test(q.phone)) throw new Fail(400, 'INVALID_ARGUMENT', '请输入完整的 11 位手机号（按内容指纹检索，不支持模糊匹配）')
  const shopOptions = shops.map((s) => ({ id: s.id, name: s.name }))
  if (!indexOn && !q.order_no) return c.json({ items: [], total: 0, page, page_size: pageSize, degraded: ['order_index'], shops: shopOptions })
  const fp = q.phone ? phoneFingerprint(q.phone) : undefined
  const live = orders.map((o) => ({ order_no: o.order_no, buyer_masked: o.address.phone_masked, buyer_phone_fp: BUYER_PHONE_FP, shop_id: o.shop_id, shop_name: shop(o.shop_id).name, status: o.status, pay_cents: o.pay_cents, created_at: o.created_at }))
  const rows = [...live, ...historyOrders]
    .sort((a, b) => b.created_at.localeCompare(a.created_at))
    .filter((o) => (!q.order_no || o.order_no === q.order_no) && (!fp || o.buyer_phone_fp === fp) && (!q.shop || o.shop_id === q.shop) && (!q.from || o.created_at >= q.from) && (!q.to || o.created_at <= q.to))
    .map(({ order_no, buyer_masked, shop_name, status, pay_cents, created_at }) => ({ order_no, buyer_masked, shop_name, status, pay_cents, created_at }) satisfies AdminOrderRow)
  return c.json({ ...paginate(rows, page, pageSize), degraded: indexOn ? undefined : ['order_index'], shops: shopOptions })
})

adminRoutes.get('/orders/:orderNo', can('order:view'), (c) => {
  const no = c.req.param('orderNo')
  const live = orders.find((o) => o.order_no === no)
  if (live) {
    return c.json({
      order_no: live.order_no, trade_no: live.trade_no, shop_name: shop(live.shop_id).name, buyer_masked: live.address.phone_masked, status: live.status,
      lines: live.lines.map((l) => ({ title: l.title, image: l.image, spec_label: l.spec_label, price_cents: l.price_cents, quantity: l.quantity, pay_cents: l.pay_cents, refunded_cents: l.refunded_cents })),
      items_cents: live.items_cents, discount_cents: live.discount_cents, platform_subsidy_cents: live.platform_subsidy_cents, shipping_cents: live.shipping_cents, pay_cents: live.pay_cents, commission_cents: live.commission_cents,
      region: live.address.region, created_at: live.created_at, timeline: live.timeline, shipment: live.shipment && { carrier: live.shipment.carrier, waybill_no: live.shipment.waybill_no },
      aftersales: aftersales.filter((a) => a.order_no === no).map((a) => ({ as_no: a.as_no, status: a.status, amount_cents: a.amount_cents })),
    })
  }
  const hist = historyOrders.find((o) => o.order_no === no)
  if (!hist) throw new Fail(404, 'NOT_FOUND', '订单不存在')
  const { buyer_phone_fp: _fp, shop_id: _shop, ...rest } = hist
  return c.json({ ...rest, aftersales: [] })
})

function liveArbitration(a: (typeof aftersales)[number]): ArbitrationCase {
  const { line, order: o } = lineOf(a.line_id)
  return {
    as_no: a.as_no, order_no: a.order_no, shop_name: shop(a.shop_id).name, buyer_masked: o.address.phone_masked, item_title: `${line.title} · ${line.spec_label}`, image: line.image, amount_cents: a.amount_cents,
    buyer_claim: `${a.reason}${a.description ? '：' + a.description : ''}`, merchant_claim: a.merchant_claim ?? '商家未补充说明',
    evidence: [{ party: 'buyer', label: '申请说明与凭证' }, { party: 'merchant', label: '拒绝理由' }],
    escalated_at: a.logs.findLast((l) => l.action === '申请平台介入')?.time ?? a.created_at, status: a.status === 'escalated' ? 'pending' : 'ruled', ruling: a.ruling,
  }
}

adminRoutes.get('/aftersale/arbitrations', can('aftersale:view'), (c) => {
  const status = c.req.query('status') ?? 'pending'
  const { page, pageSize } = pageParams(c)
  const live = aftersales.filter((a) => a.status === 'escalated' || a.logs.some((l) => l.actor === 'platform')).map(liveArbitration)
  const rows = [...live, ...arbitrationSeeds.map(({ shop_id, ...rest }) => ({ ...rest, shop_name: shop(shop_id).name }))]
    .filter((r) => status === 'all' || r.status === status)
    .sort((a, b) => a.escalated_at.localeCompare(b.escalated_at))
  return c.json(paginate(rows, page, pageSize))
})

adminRoutes.post('/aftersale/arbitrations/:asNo/ruling', can('aftersale:arbitrate'), async (c) => {
  const asNo = c.req.param('asNo')
  const input = await body<{ decision?: 'buyer_full' | 'buyer_partial' | 'merchant'; amount_cents?: number; reason?: string }>(c)
  if (!['buyer_full', 'buyer_partial', 'merchant'].includes(input.decision ?? '')) throw new Fail(400, 'INVALID_ARGUMENT', '请选择裁决结果')
  const reason = required(input.reason, '裁决理由')
  const live = aftersales.find((a) => a.as_no === asNo)
  const seed = arbitrationSeeds.find((a) => a.as_no === asNo)
  if (!live && !seed) throw new Fail(404, 'NOT_FOUND', '介入单不存在')
  const max = live?.amount_cents ?? seed!.amount_cents
  if (input.decision === 'buyer_partial' && (!Number.isInteger(input.amount_cents) || input.amount_cents! <= 0 || input.amount_cents! >= max)) throw new Fail(400, 'INVALID_ARGUMENT', `部分退款金额须大于 0 且小于 ${yuan(max)}`)
  const label = input.decision === 'merchant' ? '支持商家，售后关闭' : input.decision === 'buyer_full' ? `支持买家，全额退款 ${yuan(max)}` : `支持买家，部分退款 ${yuan(input.amount_cents!)}`
  await write(c, 'aftersale:arbitrate', `售后 ${asNo}`, `${label}：${reason}`, () => {
    if (live) {
      aftersaleOps.rule(live, input.decision === 'merchant' ? 'merchant' : 'buyer', input.decision === 'buyer_partial' ? input.amount_cents : undefined)
      live.logs.push({ time: now(), actor: 'platform', action: '裁决理由', note: reason })
      return
    }
    if (seed!.status !== 'pending') throw new Fail(409, 'CONFLICT', '介入单已裁决', { current_status: seed!.status })
    seed!.status = 'ruled'
    seed!.ruling = label
  })
  return c.json(live ? liveArbitration(live) : seed)
})

/* ---------------- 资金 A-FIN ---------------- */

/** 待审批次由实时商家账户生成：每个有待结算资金的店铺一张结算单，审核时调用 settleShop 转入可提现。 */
function pendingBatch() {
  const statements = [...merchantAccounts.entries()].filter(([, a]) => a.pending > 0).map(([shopId, a]) => {
    const entries = ledgerEntries.filter((e) => e.shop_id === shopId && e.account === 'pending')
    const gross = entries.filter((e) => e.type === 'order_settle').reduce((sum, e) => sum + e.amount_cents, 0)
    const commission = -entries.filter((e) => e.type === 'commission').reduce((sum, e) => sum + e.amount_cents, 0)
    const refund = -entries.filter((e) => e.type === 'refund').reduce((sum, e) => sum + e.amount_cents, 0)
    const adjust = a.pending - (gross - commission - refund)
    return { shop_id: shopId, order_count: entries.filter((e) => e.type === 'order_settle').length, gross_cents: gross + Math.max(0, adjust), commission_cents: commission, refund_cents: refund + Math.max(0, -adjust), subsidy_cents: 0, net_cents: a.pending }
  })
  const today = new Date(Date.now() + 8 * 3600_000).toISOString().slice(0, 10)
  return { id: `SB${today.replaceAll('-', '')}`, period: `${new Date(Date.now() - 7 * 86400_000 + 8 * 3600_000).toISOString().slice(0, 10)} 前完成的订单（T+7）`, status: 'pending_review' as const, created_at: `${today}T03:00:00.000+08:00`, statements }
}

const batchSummary = (b: ReturnType<typeof pendingBatch> | (typeof settlementBatches)[number]): SettlementBatch => ({ id: b.id, period: b.period, shop_count: b.statements.length, net_cents: b.statements.reduce((sum, s) => sum + s.net_cents, 0), status: b.status, created_at: new Date(b.created_at).toISOString() })

adminRoutes.get('/finance/settlement-batches', can('finance:settlement:view'), (c) => {
  const { page, pageSize } = pageParams(c)
  const pending = pendingBatch()
  const pendingRows = pending.statements.length && !settlementBatches.some((b) => b.id === pending.id) ? [batchSummary(pending)] : []
  return c.json(paginate([...pendingRows, ...settlementBatches.map(batchSummary)], page, pageSize))
})

adminRoutes.get('/finance/settlement-batches/:id', can('finance:settlement:view'), (c) => {
  const pending = pendingBatch()
  const b = settlementBatches.find((x) => x.id === c.req.param('id')) ?? (c.req.param('id') === pending.id ? pending : undefined)
  if (!b) throw new Fail(404, 'NOT_FOUND', '结算批次不存在')
  return c.json({ ...batchSummary(b), approved_by: 'approved_by' in b ? b.approved_by : undefined, statements: b.statements.map((s) => ({ ...s, shop_name: shop(s.shop_id).name })) })
})

adminRoutes.post('/finance/settlement-batches/:id/approve', can('finance:settlement:approve'), async (c) => {
  const id = c.req.param('id')
  const settled = settlementBatches.find((x) => x.id === id)
  if (settled) throw new Fail(409, 'CONFLICT', '批次已结算', { current_status: settled.status })
  const pending = pendingBatch()
  if (id !== pending.id || pending.statements.length === 0) throw new Fail(404, 'NOT_FOUND', '结算批次不存在')
  const total = pending.statements.reduce((sum, s) => sum + s.net_cents, 0)
  await write(c, 'finance:settlement:approve', `结算批次 ${id}`, `审核通过：${pending.statements.length} 家商家共 ${yuan(total)} 由待结算转入可提现`, () => {
    for (const s of pending.statements) settleShop(s.shop_id)
    settlementBatches.unshift({ ...pending, status: 'settled', approved_by: me(c).name })
  })
  return c.json(batchSummary(settlementBatches[0]))
})

adminRoutes.get('/finance/withdrawals', can('finance:withdraw:view'), (c) => {
  const status = c.req.query('status')
  const { page, pageSize } = pageParams(c)
  const rows = withdrawals.filter((w) => !status || w.status === status).map((w): AdminWithdrawalRow & { bank_masked: string; reason?: string } => {
    const flags = [
      ...(shop(w.shop_id).status !== 'active' ? ['店铺已冻结'] : []),
      ...(w.amount_cents >= 1_000_000 ? ['单笔 ≥ ¥10,000，需复核'] : []),
      ...(aftersales.some((a) => a.shop_id === w.shop_id && a.status === 'escalated') || arbitrationSeeds.some((a) => a.shop_id === w.shop_id && a.status === 'pending') ? ['有平台介入中的售后'] : []),
    ]
    return { id: w.id, shop_name: shop(w.shop_id).name, amount_cents: w.amount_cents, available_after_cents: merchantAccounts.get(w.shop_id)!.available, status: w.status, created_at: w.created_at, risk_flags: flags, bank_masked: w.bank_masked, reason: w.reason }
  })
  return c.json(paginate(rows, page, pageSize))
})

adminRoutes.post('/finance/withdrawals/:id/decision', can('finance:withdraw:approve'), async (c) => {
  const id = c.req.param('id')
  const input = await body<{ decision?: 'approve' | 'reject'; reason?: string }>(c)
  if (input.decision !== 'approve' && input.decision !== 'reject') throw new Fail(400, 'INVALID_ARGUMENT', '请选择通过或驳回')
  const reason = input.decision === 'reject' ? required(input.reason, '驳回原因') : undefined
  const target = withdrawals.find((w) => w.id === id)
  const row = await write(c, 'finance:withdraw:approve', `提现单 ${id}`, `${input.decision === 'approve' ? '通过' : '驳回'}${target ? ' ' + yuan(target.amount_cents) : ''}${reason ? '：' + reason : ''}`, () => decideWithdrawal(id, input.decision!, reason))
  return c.json(row)
})

adminRoutes.get('/finance/reconciliation', can('finance:reconcile:view'), (c) => {
  const date = c.req.query('date')
  const day = date ? reconciliation.find((d) => d.date === date) : reconciliation[0]
  return c.json({ dates: reconciliation.map((d) => d.date), day: day ?? null })
})

adminRoutes.post('/finance/reconciliation/discrepancies/:id/resolve', can('finance:reconcile:resolve'), async (c) => {
  const d = reconciliation.flatMap((x) => x.discrepancies).find((x) => x.id === c.req.param('id'))
  if (!d) throw new Fail(404, 'NOT_FOUND', '差异不存在')
  const input = await body<{ action?: 'backfill' | 'refund' | 'verified'; reason?: string }>(c)
  const allowed = d.type === 'long' ? ['backfill', 'refund', 'verified'] : ['verified']
  if (!allowed.includes(input.action ?? '')) throw new Fail(400, 'INVALID_ARGUMENT', d.type === 'long' ? '请选择补单、退款或标记为已核实' : '短款与金额不符只能在核实后标记为已核实')
  const reason = required(input.reason, '处理原因')
  const label = { backfill: '补单', refund: '原路退款', verified: '标记为已核实' }[input.action!]
  await write(c, 'finance:reconcile:resolve', `对账差异 ${d.payment_no}`, `${label}：${reason}`, () => {
    if (d.status !== 'open') throw new Fail(409, 'CONFLICT', '差异已处理', { current_status: d.status })
    Object.assign(d, { status: 'resolved', resolution: `${label}：${reason}`, action: input.action, resolved_by: me(c).name, resolved_at: now() })
  })
  return c.json(d)
})

/* ---------------- 风控 A-RISK ---------------- */

adminRoutes.get('/risk/events', can('risk:view'), (c) => {
  const type = c.req.query('type')
  const { page, pageSize } = pageParams(c)
  return c.json(paginate(riskEvents.filter((e) => !type || e.type === type), page, pageSize))
})

adminRoutes.post('/risk/events/:id/dismiss', can('risk:blocklist:edit'), async (c) => {
  const e = riskEvents.find((x) => x.id === c.req.param('id'))
  if (!e) throw new Fail(404, 'NOT_FOUND', '风险事件不存在')
  const reason = required((await body<{ reason?: string }>(c)).reason, '忽略原因')
  await write(c, 'risk:blocklist:edit', `风险事件 ${e.id}`, `忽略：${reason}`, () => {
    if (e.status !== 'open') throw new Fail(409, 'CONFLICT', '事件已处理', { current_status: e.status })
    e.status = 'dismissed'
  })
  return c.json(e)
})

adminRoutes.get('/risk/blocklist', can('risk:view'), (c) => c.json({ items: blocklist.filter((b) => !b.expires_at || b.expires_at > now()) }))

adminRoutes.post('/risk/blocklist', can('risk:blocklist:edit'), async (c) => {
  const input = await body<{ kind?: 'user' | 'device' | 'ip'; value?: string; reason?: string; expires_at?: string; event_id?: string }>(c)
  if (!['user', 'device', 'ip'].includes(input.kind ?? '')) throw new Fail(400, 'INVALID_ARGUMENT', '请选择类型')
  const value = required(input.value, '值')
  if (input.kind === 'ip' && !/^\d{1,3}(\.\d{1,3}){3}(\/\d{1,2})?$/.test(value)) throw new Fail(400, 'INVALID_ARGUMENT', 'IP 格式不正确')
  const reason = required(input.reason, '拉黑原因')
  if (input.expires_at && input.expires_at <= now()) throw new Fail(400, 'INVALID_ARGUMENT', '过期时间必须晚于现在')
  const row = await write(c, 'risk:blocklist:edit', `黑名单 ${input.kind} ${value}`, `加入（${input.expires_at ? '到期 ' + input.expires_at.slice(0, 16) : '永久'}）：${reason}`, () => {
    if (blocklist.some((b) => b.kind === input.kind && b.value === value && (!b.expires_at || b.expires_at > now()))) throw new Fail(409, 'CONFLICT', '已在黑名单中')
    const entry = { id: nextId('bl-'), kind: input.kind!, value, reason, expires_at: input.expires_at, created_by: me(c).name }
    blocklist.unshift(entry)
    const event = riskEvents.find((e) => e.id === input.event_id)
    if (event?.status === 'open') event.status = 'blocked'
    return entry
  })
  return c.json(row, 201)
})

adminRoutes.delete('/risk/blocklist/:id', can('risk:blocklist:edit'), async (c) => {
  const index = blocklist.findIndex((b) => b.id === c.req.param('id'))
  if (index < 0) throw new Fail(404, 'NOT_FOUND', '黑名单条目不存在')
  const entry = blocklist[index]
  await write(c, 'risk:blocklist:edit', `黑名单 ${entry.kind} ${entry.value}`, '移出黑名单', () => blocklist.splice(index, 1))
  return c.body(null, 204)
})

adminRoutes.get('/risk/rules', can('risk:view'), (c) => c.json({ items: riskRules }))

adminRoutes.put('/risk/rules/:key', can('risk:rule:edit'), async (c) => {
  const rule = riskRules.find((r) => r.key === c.req.param('key'))
  if (!rule) throw new Fail(404, 'NOT_FOUND', '规则不存在')
  const input = await body<{ enabled?: boolean; threshold?: number }>(c)
  if (typeof input.enabled !== 'boolean' || !Number.isInteger(input.threshold) || input.threshold! <= 0) throw new Fail(400, 'INVALID_ARGUMENT', '阈值须为正整数')
  await write(c, 'risk:rule:edit', `风控规则 ${rule.key}`, `${rule.enabled ? '开' : '关'} ${rule.threshold}${rule.unit} → ${input.enabled ? '开' : '关'} ${input.threshold}${rule.unit}`, () => Object.assign(rule, { enabled: input.enabled, threshold: input.threshold, updated_by: me(c).name, updated_at: now() }))
  return c.json(rule)
})

/* ---------------- 智能体 A-AI ---------------- */

adminRoutes.get('/ai/metrics', can('ai:view'), (c) => {
  const from = c.req.query('from')
  const days = from ? Math.min(30, Math.max(1, Math.ceil((Date.now() - new Date(from).getTime()) / 86400_000))) : 7
  return c.json(aiMetrics(days))
})

adminRoutes.get('/ai/model-routes', can('ai:view'), (c) => c.json({ items: modelRoutes, models: AVAILABLE_MODELS }))

adminRoutes.put('/ai/model-routes/:scene', can('ai:route:edit'), async (c) => {
  const route = modelRoutes.find((r) => r.scene === c.req.param('scene'))
  if (!route) throw new Fail(404, 'NOT_FOUND', '场景不存在')
  const input = await body<Partial<ModelRoute>>(c)
  if (!AVAILABLE_MODELS.includes(input.primary ?? '') || (input.fallback && !AVAILABLE_MODELS.includes(input.fallback))) throw new Fail(400, 'INVALID_ARGUMENT', '模型不在模型网关的可用列表中')
  if (input.fallback === input.primary) throw new Fail(400, 'INVALID_ARGUMENT', '备用模型不能与主模型相同')
  if (!Number.isInteger(input.timeout_ms) || input.timeout_ms! < 1000 || input.timeout_ms! > 120_000) throw new Fail(400, 'INVALID_ARGUMENT', '超时须在 1–120 秒之间')
  if (!Number.isInteger(input.daily_quota_tokens) || input.daily_quota_tokens! <= 0) throw new Fail(400, 'INVALID_ARGUMENT', '日配额须为正整数')
  const before = `${route.primary}/${route.fallback ?? '无'}/${route.timeout_ms}ms/${route.daily_quota_tokens}`
  await write(c, 'ai:route:edit', `模型路由 ${route.scene}`, `${before} → ${input.primary}/${input.fallback ?? '无'}/${input.timeout_ms}ms/${input.daily_quota_tokens}`, () => Object.assign(route, { primary: input.primary, fallback: input.fallback || undefined, timeout_ms: input.timeout_ms, daily_quota_tokens: input.daily_quota_tokens }))
  return c.json(route)
})

adminRoutes.get('/ai/switches', can('ai:view'), (c) => c.json({ items: aiSwitches }))

adminRoutes.put('/ai/switches/:key', can('ai:switch:edit'), async (c) => {
  const sw = aiSwitches.find((s) => s.key === c.req.param('key'))
  if (!sw) throw new Fail(404, 'NOT_FOUND', '开关不存在')
  const input = await body<{ enabled?: boolean; reason?: string }>(c)
  if (typeof input.enabled !== 'boolean') throw new Fail(400, 'INVALID_ARGUMENT', '请指定开或关')
  const reason = required(input.reason, '修改原因')
  await write(c, 'ai:switch:edit', `智能体开关 ${sw.key}`, `${input.enabled ? '开启' : '关闭'}：${reason}`, () => Object.assign(sw, { enabled: input.enabled, auto: false, updated_by: me(c).name, updated_at: now() }))
  return c.json(sw)
})

adminRoutes.get('/ai/runs', can('ai:run:view'), (c) => {
  const q = { actor: c.req.query('actor')?.trim(), status: c.req.query('status'), tool: c.req.query('tool'), from: c.req.query('from'), label: c.req.query('label') }
  const { page, pageSize } = pageParams(c)
  const rows = agentRuns
    .filter((r) => (!q.actor || r.actor.includes(q.actor) || r.id === q.actor) && (!q.status || r.status === q.status) && (!q.from || r.created_at >= q.from) && (!q.label || r.labels.includes(q.label)) && (!q.tool || r.steps.some((s) => s.kind === 'tool' && s.tool === q.tool)))
    .map(({ steps: _steps, model: _model, ...row }) => row)
  return c.json({ ...paginate(rows, page, pageSize), labels: RUN_LABELS, tools: [...new Set(agentRuns.flatMap((r) => r.steps.flatMap((s) => (s.kind === 'tool' ? [s.tool] : []))))] })
})

adminRoutes.get('/ai/runs/:id', can('ai:run:view'), (c) => {
  const run = agentRuns.find((r) => r.id === c.req.param('id'))
  if (!run) throw new Fail(404, 'NOT_FOUND', '运行不存在')
  const tokensIn = run.steps.reduce((sum, s) => sum + (s.kind === 'model' ? s.tokens_in : 0), 0)
  const tokensOut = run.steps.reduce((sum, s) => sum + (s.kind === 'model' ? s.tokens_out : 0), 0)
  return c.json({ ...run, cost_cents: Math.round(tokensIn * 0.0024 + tokensOut * 0.0096), tokens_in: tokensIn, tokens_out: tokensOut, candidates: evalCandidates.filter((e) => e.run_id === run.id), suites: evalSuites.map((s) => ({ id: s.id, name: s.name })), label_options: RUN_LABELS })
})

adminRoutes.post('/ai/runs/:id/label', can('ai:run:label'), async (c) => {
  const run = agentRuns.find((r) => r.id === c.req.param('id'))
  if (!run) throw new Fail(404, 'NOT_FOUND', '运行不存在')
  const input = await body<{ labels?: string[]; note?: string; suite_id?: string }>(c)
  if (!input.labels?.length || input.labels.some((l) => !RUN_LABELS.includes(l))) throw new Fail(400, 'INVALID_ARGUMENT', '请至少选择一个问题标签')
  if (input.suite_id && !evalSuites.some((s) => s.id === input.suite_id)) throw new Fail(400, 'INVALID_ARGUMENT', '评测集不存在')
  await write(c, 'ai:run:label', `运行 ${run.id}`, `标注 ${input.labels.join('、')}${input.suite_id ? '，加入评测候选 ' + input.suite_id : ''}`, () => {
    run.labels = [...new Set([...run.labels, ...input.labels!])]
    if (input.suite_id) evalCandidates.unshift({ run_id: run.id, label: input.labels!.join('、'), note: input.note?.trim() || undefined, suite_id: input.suite_id, created_at: now(), created_by: me(c).name })
  })
  return c.json({ labels: run.labels, candidates: evalCandidates.filter((e) => e.run_id === run.id) })
})

adminRoutes.get('/ai/eval-suites', can('ai:eval:view'), (c) => c.json({ items: evalSuiteRows(), models: AVAILABLE_MODELS, candidates: evalCandidates }))

adminRoutes.post('/ai/eval-suites', can('ai:eval:run'), async (c) => {
  const input = await body<{ name?: string; role?: 'buyer' | 'merchant' | 'platform' }>(c)
  const name = required(input.name, '评测集名称')
  if (!['buyer', 'merchant', 'platform'].includes(input.role ?? '')) throw new Fail(400, 'INVALID_ARGUMENT', '请选择适用角色')
  const row = await write(c, 'ai:eval:run', `评测集 ${name}`, '创建评测集', () => {
    const suite = { id: nextId('es-'), name, role: input.role!, case_count: 0, case_titles: ['候选样本'] }
    evalSuites.push(suite)
    return suite
  })
  return c.json(row, 201)
})

adminRoutes.get('/ai/eval-runs', can('ai:eval:view'), (c) => c.json({ items: evalRuns.map(({ cases: _cases, ...summary }) => summary) }))

adminRoutes.post('/ai/eval-runs', can('ai:eval:run'), async (c) => {
  const input = await body<{ suite_id?: string; model?: string }>(c)
  const row = await write(c, 'ai:eval:run', `评测集 ${input.suite_id}`, `发起评测，模型 ${input.model}`, () => startEval(input.suite_id ?? '', input.model ?? ''))
  return c.json(row, 202)
})

adminRoutes.get('/ai/eval-runs/:id', can('ai:eval:view'), (c) => {
  const row = evalRuns.find((r) => r.id === c.req.param('id'))
  if (!row) throw new Fail(404, 'NOT_FOUND', '评测运行不存在')
  return c.json(row)
})

/* ---------------- 运维 A-OPS ---------------- */

adminRoutes.get('/ops/mq/topics', can('ops:mq:view'), (c) => c.json({ items: mqTopics.map((t) => ({ ...t, dead_letters: deadLetters.filter((d) => d.topic === t.topic && d.group === t.group && d.status === 'open').length })) }))

adminRoutes.get('/ops/mq/dead-letters', can('ops:mq:view'), (c) => {
  const topic = c.req.query('topic')
  const status = c.req.query('status') ?? 'open'
  const { page, pageSize } = pageParams(c)
  const rows = deadLetters.filter((d) => (!topic || d.topic === topic) && (status === 'all' || d.status === status)).map(({ payload: _payload, timeout_once: _t, ...row }) => row)
  return c.json(paginate(rows, page, pageSize))
})

adminRoutes.get('/ops/mq/dead-letters/:id', can('ops:mq:view'), (c) => {
  const d = deadLetters.find((x) => x.id === c.req.param('id'))
  if (!d) throw new Fail(404, 'NOT_FOUND', '死信不存在')
  const { timeout_once: _t, ...row } = d
  return c.json(row)
})

/**
 * 重放：重新投递到原主题。DL-24052 首次重放时投递已发生、但确认超时（504 OUTCOME_UNKNOWN），
 * 前端用同一幂等键重试时由领域侧记录（replayedByKey）返回原结果，演示“结果未知”路径且不会重复投递。
 */
const replayedByKey = new Map<string, string>()
adminRoutes.post('/ops/mq/dead-letters/:id/replay', can('ops:deadletter:handle'), async (c) => {
  const d = deadLetters.find((x) => x.id === c.req.param('id'))
  if (!d) throw new Fail(404, 'NOT_FOUND', '死信不存在')
  const key = c.req.header('Idempotency-Key')!
  if (replayedByKey.get(key) === d.id) return c.json(d)
  const reason = (await body<{ reason?: string }>(c)).reason?.trim()
  await write(c, 'ops:deadletter:handle', `死信 ${d.id}`, `重放到 ${d.topic} / ${d.group}${reason ? '：' + reason : ''}`, () => {
    if (d.status !== 'open') throw new Fail(409, 'CONFLICT', '死信已处理', { current_status: d.status })
    Object.assign(d, { status: 'replayed', handled_by: me(c).name, handled_at: now(), reason })
    replayedByKey.set(key, d.id)
  })
  if (d.timeout_once) {
    d.timeout_once = false
    throw new Fail(504, 'OUTCOME_UNKNOWN', '投递结果确认超时，请用同一请求号确认结果', undefined, true)
  }
  return c.json(d)
})

adminRoutes.post('/ops/mq/dead-letters/:id/discard', can('ops:deadletter:handle'), async (c) => {
  const d = deadLetters.find((x) => x.id === c.req.param('id'))
  if (!d) throw new Fail(404, 'NOT_FOUND', '死信不存在')
  const reason = required((await body<{ reason?: string }>(c)).reason, '丢弃原因')
  await write(c, 'ops:deadletter:handle', `死信 ${d.id}`, `丢弃：${reason}`, () => {
    if (d.status !== 'open') throw new Fail(409, 'CONFLICT', '死信已处理', { current_status: d.status })
    Object.assign(d, { status: 'discarded', handled_by: me(c).name, handled_at: now(), reason })
  })
  return c.json(d)
})

adminRoutes.get('/ops/jobs', can('ops:mq:view'), (c) => c.json({ items: jobs }))
adminRoutes.get('/ops/outbox', can('ops:mq:view'), (c) => c.json({ items: outbox }))

adminRoutes.get('/ops/switches', can('ops:switch:view'), (c) => c.json({ items: opsSwitches }))

adminRoutes.put('/ops/switches/:key', can('ops:switch:edit'), async (c) => {
  const sw = opsSwitches.find((s) => s.key === c.req.param('key'))
  if (!sw) throw new Fail(404, 'NOT_FOUND', '开关不存在')
  const input = await body<{ enabled?: boolean; reason?: string }>(c)
  if (typeof input.enabled !== 'boolean') throw new Fail(400, 'INVALID_ARGUMENT', '请指定开或关')
  const reason = required(input.reason, '修改原因')
  await write(c, 'ops:switch:edit', `降级开关 ${sw.key}`, `${input.enabled ? '恢复' : '降级关闭'}：${reason}`, () => Object.assign(sw, { enabled: input.enabled, auto: false, updated_by: me(c).name, updated_at: now() }))
  return c.json(sw)
})

adminRoutes.get('/ops/rate-limits', can('ops:switch:view'), (c) => c.json({ items: rateLimits }))

adminRoutes.put('/ops/rate-limits/:key', can('ops:ratelimit:edit'), async (c) => {
  const rule = rateLimits.find((r) => r.key === c.req.param('key'))
  if (!rule) throw new Fail(404, 'NOT_FOUND', '限流规则不存在')
  const input = await body<{ limit?: number; reason?: string }>(c)
  if (!Number.isInteger(input.limit) || input.limit! <= 0 || input.limit! > 1_000_000) throw new Fail(400, 'INVALID_ARGUMENT', '阈值须为 1–1,000,000 的整数')
  const reason = required(input.reason, '修改原因')
  await write(c, 'ops:ratelimit:edit', `限流规则 ${rule.key}`, `${rule.limit}/${rule.window} → ${input.limit}/${rule.window}：${reason}`, () => Object.assign(rule, { limit: input.limit, updated_by: me(c).name, updated_at: now() }))
  return c.json(rule)
})

/* ---------------- 系统 A-SYS ---------------- */

adminRoutes.get('/system/staff', can('system:staff:view'), (c) => c.json({ items: staff.map((s) => ({ ...toStaff(s), title: s.title, role_ids: s.role_ids })), roles: roles.map((r) => ({ id: r.id, name: r.name })) }))

adminRoutes.post('/system/staff', can('system:staff:edit'), async (c) => {
  const input = await body<{ name?: string; username?: string; title?: string; role_ids?: string[] }>(c)
  const name = required(input.name, '姓名')
  const username = required(input.username, '登录账号')
  if (!/^[a-z][a-z0-9_.-]{2,31}$/.test(username)) throw new Fail(400, 'INVALID_ARGUMENT', '登录账号须为 3–32 位小写字母、数字或 . _ -，以字母开头')
  if (!input.role_ids?.length || input.role_ids.some((id) => !roles.some((r) => r.id === id))) throw new Fail(400, 'INVALID_ARGUMENT', '请至少选择一个角色')
  const row = await write(c, 'system:staff:edit', `运营账号 ${username}`, `创建，角色 ${input.role_ids.join('、')}`, () => {
    if (staff.some((s) => s.username === username)) throw new Fail(409, 'CONFLICT', '登录账号已存在')
    const s: StaffRow = { id: nextId('st-'), name, username, title: input.title?.trim() || '运营', role_ids: input.role_ids!, roles: [], status: 'active', password: 'voyacart-demo', failed_logins: 0, session_version: 1 }
    staff.push(s)
    return s
  })
  return c.json({ ...toStaff(row), initial_password: 'voyacart-demo' }, 201)
})

adminRoutes.put('/system/staff/:id', can('system:staff:edit'), async (c) => {
  const row = staffById(c.req.param('id'))
  const input = await body<{ name?: string; title?: string; role_ids?: string[] }>(c)
  const name = required(input.name, '姓名')
  if (!input.role_ids?.length || input.role_ids.some((id) => !roles.some((r) => r.id === id))) throw new Fail(400, 'INVALID_ARGUMENT', '请至少选择一个角色')
  await write(c, 'system:staff:edit', `运营账号 ${row.username}`, `角色 ${row.role_ids.join('、')} → ${input.role_ids.join('、')}`, () => {
    if (row.id === me(c).id && row.role_ids.includes('role-super') && !input.role_ids!.includes('role-super')) throw new Fail(422, 'SELF_DEMOTION', '不能移除自己的平台管理员角色')
    const changed = [...row.role_ids].sort().join() !== [...input.role_ids!].sort().join()
    Object.assign(row, { name, title: input.title?.trim() || row.title, role_ids: input.role_ids })
    if (changed && row.id !== me(c).id) row.session_version += 1
  })
  return c.json(toStaff(row))
})

adminRoutes.post('/system/staff/:id/disable', can('system:staff:edit'), async (c) => {
  const row = staffById(c.req.param('id'))
  const reason = required((await body<{ reason?: string }>(c)).reason, '停用原因')
  await write(c, 'system:staff:edit', `运营账号 ${row.username}`, `停用：${reason}`, () => {
    if (row.id === me(c).id) throw new Fail(422, 'SELF_DISABLE', '不能停用自己的账号')
    if (row.status === 'disabled') throw new Fail(409, 'CONFLICT', '账号已停用', { current_status: row.status })
    row.status = 'disabled'
    row.session_version += 1
  })
  return c.json(toStaff(row))
})

adminRoutes.post('/system/staff/:id/enable', can('system:staff:edit'), async (c) => {
  const row = staffById(c.req.param('id'))
  await write(c, 'system:staff:edit', `运营账号 ${row.username}`, '启用', () => {
    if (row.status === 'active') throw new Fail(409, 'CONFLICT', '账号已启用', { current_status: row.status })
    row.status = 'active'
  })
  return c.json(toStaff(row))
})

adminRoutes.get('/system/roles', can('system:staff:view'), (c) => c.json({ items: roles.map(toRole) }))

function validRole(input: { name?: string; description?: string; permissions?: string[] }) {
  const name = required(input.name, '角色名称')
  if (!input.permissions?.length || input.permissions.some((p) => !ALL_PERMISSIONS.includes(p))) throw new Fail(400, 'INVALID_ARGUMENT', '请至少选择一个有效的权限点')
  return { name, description: input.description?.trim() ?? '', permissions: input.permissions }
}

adminRoutes.post('/system/roles', can('system:role:edit'), async (c) => {
  const input = validRole(await body(c))
  const row = await write(c, 'system:role:edit', `角色 ${input.name}`, `创建，${input.permissions.length} 个权限点`, () => {
    if (roles.some((r) => r.name === input.name)) throw new Fail(409, 'CONFLICT', '角色名称已存在')
    const r = { id: nextId('role-'), ...input, staff_count: 0 }
    roles.push(r)
    return r
  })
  return c.json(toRole(row), 201)
})

adminRoutes.put('/system/roles/:id', can('system:role:edit'), async (c) => {
  const role = roles.find((r) => r.id === c.req.param('id'))
  if (!role) throw new Fail(404, 'NOT_FOUND', '角色不存在')
  const input = validRole(await body(c))
  const added = input.permissions.filter((p) => !role.permissions.includes(p))
  const removed = role.permissions.filter((p) => !input.permissions.includes(p))
  await write(c, 'system:role:edit', `角色 ${role.name}`, `新增 ${added.length} 项、移除 ${removed.length} 项权限${removed.length ? '（' + removed.join('、') + '）' : ''}`, () => {
    if (role.id === 'role-super' && removed.length) throw new Fail(422, 'ROLE_LOCKED', '平台管理员角色不能移除权限')
    Object.assign(role, input)
    for (const s of staff.filter((x) => x.role_ids.includes(role.id) && x.id !== me(c).id)) s.session_version += 1
  })
  return c.json(toRole(role))
})

adminRoutes.get('/system/permissions', can('system:staff:view'), (c) => c.json({ items: permissionTree }))

adminRoutes.get('/system/audit-logs', can('system:audit:view'), (c) => {
  const q = { actor: c.req.query('actor')?.trim(), action: c.req.query('action')?.trim(), from: c.req.query('from'), to: c.req.query('to') }
  const { page, pageSize } = pageParams(c)
  const rows = [...auditLogs].sort((a, b) => b.time.localeCompare(a.time)).filter((l) => (!q.actor || l.actor.includes(q.actor)) && (!q.action || l.permission.startsWith(q.action) || l.summary.includes(q.action) || l.target.includes(q.action)) && (!q.from || l.time >= q.from) && (!q.to || l.time <= q.to))
  return c.json(paginate(rows, page, pageSize))
})
