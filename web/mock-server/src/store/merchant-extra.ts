/**
 * 商家端独有的模拟数据与规则（docs/platform/05）。只新增数据与函数，不改 catalog.ts / trade.ts 已有函数语义。
 * 订单、售后、库存、资金复用 trade.ts 的共享状态，买家下单后商家立即看到同一份数据。
 */
import type { CategoryAttribute, Cents, ShippingTemplate, StaffRole } from '@cartpilot/contracts'
import { categories, product, products, shops, specLabel, type ProductRow, type ProductStatus } from './catalog'
import { aftersaleOps, confirmReceipt, createAftersale, flashSessions, nextId, now, orders, shopEvents, trades, type FlashSessionRow, type OrderRow } from './trade'

const hoursAgo = (h: number) => new Date(Date.now() - h * 3600_000).toISOString()
const daysAgo = (d: number) => hoursAgo(d * 24)

/* ---------------- 员工与权限 ---------------- */

export interface StaffRow {
  id: string
  account: string
  password: string
  name: string
  phone: string
  memberships: { shop_id: string; role: StaffRole; joined_at: string }[]
  last_login_at?: string
}

/** 演示账号统一密码 voyacart。xunchong 对应一条被驳回的入驻申请，newcomer 尚未申请。 */
export const staffAccounts: StaffRow[] = [
  { id: 'm-roamix-owner', account: 'roamix', password: 'voyacart', name: '周屿', phone: '13800000001', memberships: [{ shop_id: 's-roamix', role: 'owner', joined_at: daysAgo(420) }, { shop_id: 's-sonic', role: 'operator', joined_at: daysAgo(120) }], last_login_at: hoursAgo(20) },
  { id: 'm-roamix-ops', account: 'roamix-ops', password: 'voyacart', name: '林禾', phone: '13800000002', memberships: [{ shop_id: 's-roamix', role: 'operator', joined_at: daysAgo(300) }], last_login_at: hoursAgo(3) },
  { id: 'm-roamix-cs', account: 'roamix-cs', password: 'voyacart', name: '宋小雨', phone: '13800000003', memberships: [{ shop_id: 's-roamix', role: 'service', joined_at: daysAgo(210) }], last_login_at: hoursAgo(1) },
  { id: 'm-roamix-fin', account: 'roamix-fin', password: 'voyacart', name: '何嘉', phone: '13800000004', memberships: [{ shop_id: 's-roamix', role: 'finance', joined_at: daysAgo(180) }], last_login_at: hoursAgo(50) },
  { id: 'm-sonic-owner', account: 'sonic', password: 'voyacart', name: '许声', phone: '13800000005', memberships: [{ shop_id: 's-sonic', role: 'owner', joined_at: daysAgo(380) }] },
  { id: 'm-new-3', account: 'xunchong', password: 'voyacart', name: '陈晨', phone: '13500006610', memberships: [] },
  { id: 'm-new-9', account: 'newcomer', password: 'voyacart', name: '陈默', phone: '13900009009', memberships: [] },
]

/** 员工当前选择的店铺（真实系统写在令牌的 shop_id 中，见 docs/platform/03 §3；模拟令牌只含员工 ID）。 */
export const currentShop = new Map<string, string>()

const ALL: StaffRole[] = ['owner', 'operator', 'service', 'finance']

/** 店铺角色权限（docs/platform/02 §5）：店主全部；运营商品、营销、数据；客服订单查看与售后；财务结算与提现。 */
export const PERMISSIONS: Record<string, StaffRole[]> = {
  'dashboard.view': ALL,
  'messages.view': ALL,
  'products.view': ['owner', 'operator'],
  'products.edit': ['owner', 'operator'],
  'inventory.view': ['owner', 'operator'],
  'inventory.adjust': ['owner', 'operator'],
  'orders.view': ['owner', 'service'],
  'orders.ship': ['owner', 'service'],
  'orders.reveal': ['owner', 'service'],
  'orders.export': ['owner'],
  'aftersale.view': ['owner', 'service'],
  'aftersale.decide': ['owner', 'service'],
  'marketing.view': ['owner', 'operator'],
  'marketing.edit': ['owner', 'operator'],
  'reviews.view': ['owner', 'operator', 'service'],
  'reviews.reply': ['owner', 'operator', 'service'],
  'reviews.appeal': ['owner', 'operator'],
  'finance.view': ['owner', 'finance'],
  'finance.withdraw': ['owner', 'finance'],
  'data.view': ['owner', 'operator'],
  'shop.manage': ['owner'],
  'assistant.use': ['owner', 'operator'],
}

export function permissionsOf(role: StaffRole) {
  return Object.entries(PERMISSIONS).filter(([, roles]) => roles.includes(role)).map(([name]) => name)
}

export const captchas = new Map<string, { code: string; expires: number }>()

export function newCaptcha() {
  const code = Array.from({ length: 4 }, () => 'ABCDEFGHJKMNPQRSTUVWXYZ23456789'[Math.floor(Math.random() * 31)]).join('')
  const id = nextId('CP')
  captchas.set(id, { code, expires: Date.now() + 5 * 60_000 })
  const letters = [...code].map((ch, i) => `<text x="${16 + i * 22}" y="${27 + (i % 2 ? -2 : 2)}" transform="rotate(${i % 2 ? 7 : -7} ${16 + i * 22} 22)">${ch}</text>`).join('')
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="112" height="40" viewBox="0 0 112 40"><rect width="112" height="40" rx="9" fill="#eceef2"/><path d="M6 30 C34 8 64 36 106 12" stroke="#a3abb8" stroke-width="1.2" fill="none"/><g font-family="Menlo,monospace" font-size="19" font-weight="600" fill="#3a4150">${letters}</g></svg>`
  return { captcha_id: id, image: `data:image/svg+xml;base64,${Buffer.from(svg).toString('base64')}` }
}

/* ---------------- 类目属性模板 ---------------- */

const ORIGINS = ['CN', 'JP', 'KR', 'DE', 'US', 'ES', 'VN', 'PT', 'SG', 'TW']
const MATERIALS = ['天然材料', '合成聚合物', '金属', '天然纤维', '玻璃', '陶瓷']

export const categoryAttributes: Record<string, CategoryAttribute[]> = Object.fromEntries(
  categories.map((c) => [
    c.id,
    [
      { name: '材质', input_type: 'select', options: MATERIALS, required: true },
      { name: '产地', input_type: 'select', options: ORIGINS, required: true },
      { name: '重量', input_type: 'text', required: ['c-travel', 'c-outdoor', 'c-digital'].includes(c.id) },
      ...(c.id === 'c-digital' ? [{ name: '接口', input_type: 'select' as const, options: ['USB-C', 'Lightning', '蓝牙 5.3', '无'], required: false }] : []),
      ...(c.id === 'c-outdoor' || c.id === 'c-travel' ? [{ name: '适用场景', input_type: 'multi_select' as const, options: ['徒步', '露营', '通勤', '差旅', '登山'], required: false }] : []),
    ],
  ]),
)

/* ---------------- 运费模板、退货地址、店铺资料 ---------------- */

export type ShippingTemplateRow = Omit<ShippingTemplate, 'used_by'>
export interface ReturnAddressRow { id: string; receiver: string; phone: string; region: string; detail: string; is_default: boolean }

export const shippingTemplates = new Map<string, ShippingTemplateRow[]>()
export const productShippingTemplate = new Map<string, string>()
export const returnAddresses = new Map<string, ReturnAddressRow[]>()
export const shopProfiles = new Map<string, { logo?: string; pending_name?: string }>()

for (const { id: shopId } of shops) {
  shippingTemplates.set(shopId, [
    { id: `st-${shopId}-std`, name: '全国包邮（偏远除外）', charge_by: 'count', first_unit: 1, first_cents: 0, extra_unit: 1, extra_cents: 0, excluded_regions: ['新疆', '西藏'] },
    { id: `st-${shopId}-heavy`, name: '大件按重量', charge_by: 'weight', first_unit: 1, first_cents: 1200, extra_unit: 1, extra_cents: 500, free_threshold_cents: 29900, excluded_regions: [] },
    { id: `st-${shopId}-small`, name: '小件按件数', charge_by: 'count', first_unit: 1, first_cents: 800, extra_unit: 1, extra_cents: 200, free_threshold_cents: 9900, excluded_regions: ['新疆', '西藏', '青海'] },
  ])
  returnAddresses.set(shopId, [
    { id: `ra-${shopId}-1`, receiver: '售后中心', phone: '021-60001234', region: '上海市 闵行区', detail: '申长路 988 号 B 座 3 层', is_default: true },
    { id: `ra-${shopId}-2`, receiver: '杭州仓', phone: '0571-88001234', region: '浙江省 杭州市 余杭区', detail: '文一西路 1818 号 2 号库', is_default: false },
  ])
  shopProfiles.set(shopId, {})
}
for (const p of products) {
  const list = shippingTemplates.get(p.shop_id)
  if (list) productShippingTemplate.set(p.id, p.category_id === 'c-home' ? list[1].id : list[0].id)
}

/* ---------------- 商品：待审版本、价格日志、图片、补充状态样例 ---------------- */

/** 已上架商品改标题、类目或图片时生成的待审版本；线上版本继续售卖。 */
export const pendingRevisions = new Map<string, { title: string; category_id: string; images: string[]; submitted_at: string }>()
export const priceLogs: { sku_id: string; before: Cents; after: Cents; time: string; operator: string }[] = []
/** 商品图片列表（第一张即商品主图 image）。 */
export const productImages = new Map<string, string[]>()
/** 上传到模拟对象存储的文件。 */
export const uploadedObjects = new Map<string, { content_type: string; size: number; bytes?: Uint8Array; shop_id: string; staff_id: string; expires: number }>()
export const licenseObjects = new Map<string, { staff: string; content_type: string; base64: string }>()

function cloneProduct(from: string, id: string, title: string, status: ProductStatus, extra: Partial<ProductRow> = {}) {
  const base = product(from)!
  products.push({
    ...base,
    id,
    title,
    attributes: { ...base.attributes },
    highlights: [...base.highlights],
    skus: base.skus.slice(0, 4).map((s, i) => ({ ...s, id: `${id}-${i + 1}`, product_id: id, code: `${id}-${i + 1}`, stock: { available: [40, 12, 0, 66][i], reserved: 0, sold: 0, alert_threshold: 10 } })),
    sales: 0,
    review_count: 0,
    status,
    created_at: daysAgo(4),
    updated_at: hoursAgo(6),
    version: 1,
    ...extra,
  })
  productShippingTemplate.set(id, `st-${base.shop_id}-std`)
}
cloneProduct('R01', 'R33', '徒步登山背包 Pro 加厚背负款', 'auditing')
cloneProduct('R16', 'R34', '户外真空保温壶 大容量 1L', 'rejected', { reject_reason: '主图含有未授权的第三方商标，请更换后重新提交' })
cloneProduct('R13', 'R35', '充电式露营灯 复古款', 'in_warehouse')
cloneProduct('R08', 'R36', '轻薄移动电源 20000mAh', 'taken_down', { reject_reason: '抽检发现标称容量与实测不符，已违规下架' })
cloneProduct('R22', 'R37', '便携钛合金餐具套装', 'draft', { attributes: { 产地: 'CN' }, subtitle: '', description: '' })

/* ---------------- 订单：商家备注、收货信息查看审计、种子订单 ---------------- */

export const merchantNotes = new Map<string, { text: string; by: string; time: string }[]>()
export const revealAudits: { staff_id: string; order_no: string; time: string }[] = []
/** 完整收货手机号（订单行里只保存脱敏值）。 */
export const receiverPhones = new Map<string, string>()

const BUYERS = [
  { id: 'u-2001', receiver: '王一舟', phone: '13611112233', region: '北京市 朝阳区', detail: '望京街道 阜通东大街 6 号 2 号楼 1708' },
  { id: 'u-2002', receiver: '李沐', phone: '18922334455', region: '广东省 深圳市 南山区', detail: '粤海街道 科技南十二路 18 号' },
  { id: 'u-2003', receiver: '赵念', phone: '13755667788', region: '四川省 成都市 武侯区', detail: '天府大道中段 1388 号 美年广场 A 座' },
  { id: 'u-2004', receiver: '孙可', phone: '15899001122', region: '江苏省 南京市 鼓楼区', detail: '中山北路 30 号 806 室' },
  { id: 'u-2005', receiver: '周南', phone: '17766554433', region: '湖北省 武汉市 洪山区', detail: '珞喻路 1037 号 西十二舍' },
]

const at = (iso: string, hours: number) => new Date(new Date(iso).getTime() + hours * 3600_000).toISOString()

function seedShopOrder(index: number, items: [string, number, number][], status: OrderRow['status'], ageHours: number) {
  const b = BUYERS[index % BUYERS.length]
  const created = hoursAgo(ageHours)
  const lines = items.map(([productId, skuIndex, quantity]) => {
    const p = product(productId)!
    const s = p.skus.filter((x) => x.stock.available > quantity)[skuIndex]
    if (status === 'pending_payment') {
      s.stock.available -= quantity
      s.stock.reserved += quantity
    } else if (status !== 'closed') {
      s.stock.available -= quantity
      s.stock.sold += quantity
    }
    return { id: nextId('OL'), sku_id: s.id, product_id: p.id, title: p.title, image: p.image, spec_label: specLabel(s.spec), price_cents: s.price_cents, quantity, pay_cents: s.price_cents * quantity, refunded_cents: 0, reviewed: false }
  })
  const itemsCents = lines.reduce((sum, l) => sum + l.pay_cents, 0)
  const shipping = itemsCents >= 9900 ? 0 : 800
  const no = `O${created.slice(0, 10).replaceAll('-', '')}${String(70000000 + index * 7)}`
  const tradeNo = `T${no.slice(1)}`
  const paidAt = status === 'pending_payment' || status === 'closed' ? undefined : at(created, 0.07)
  const timeline: OrderRow['timeline'] = [{ status: 'pending_payment', time: created }]
  if (paidAt) timeline.push({ status: 'paid', time: paidAt })
  const row: OrderRow = {
    order_no: no,
    trade_no: tradeNo,
    buyer_id: b.id,
    shop_id: 's-roamix',
    status: status === 'completed' ? 'shipped' : status,
    lines,
    items_cents: itemsCents,
    discount_cents: 0,
    platform_subsidy_cents: 0,
    shipping_cents: shipping,
    pay_cents: itemsCents + shipping,
    commission_cents: Math.round(itemsCents * 0.05),
    address: { id: nextId('AD'), receiver: b.receiver, phone_masked: `${b.phone.slice(0, 3)}****${b.phone.slice(7)}`, region: b.region, detail: b.detail, is_default: true },
    remark: index % 4 === 1 ? '麻烦发顺丰，谢谢' : undefined,
    created_at: created,
    pay_deadline: at(created, 0.5),
    paid_at: paidAt,
    timeline,
    deleted: false,
    stock_source: 'normal',
  }
  if (status === 'closed') {
    row.closed_at = row.pay_deadline
    row.close_reason = '超时未支付'
    timeline.push({ status: 'closed', time: row.pay_deadline })
  }
  if (status === 'shipped' || status === 'completed') {
    const shippedAt = at(paidAt!, 20)
    row.shipped_at = shippedAt
    row.auto_confirm_at = at(shippedAt, 240)
    timeline.push({ status: 'shipped', time: shippedAt })
    row.shipment = {
      carrier: index % 2 ? '顺丰速运' : '中通快递',
      waybill_no: `${index % 2 ? 'SF' : 'ZT'}${String(1400000000 + index * 104729)}`,
      events: [
        { time: at(shippedAt, 30), status: '运输中', description: `已到达【${b.region.split(' ')[1]}转运中心】` },
        { time: at(shippedAt, 8), status: '运输中', description: '已离开【上海闵行转运中心】' },
        { time: shippedAt, status: '已揽收', description: '快递员已揽收' },
      ].filter((e) => e.time < now()),
    }
  }
  orders.push(row)
  trades.push({ trade_no: tradeNo, buyer_id: b.id, status: status === 'pending_payment' ? 'pending_payment' : status === 'closed' ? 'closed' : 'paid', pay_cents: row.pay_cents, pay_deadline: row.pay_deadline, order_nos: [no], coupon_ids: [], created_at: created })
  receiverPhones.set(no, b.phone)
  if (status === 'completed') confirmReceipt(no)
  if (paidAt) shopEvents.push({ shop_id: 's-roamix', type: 'new_order', ref: no, time: paidAt })
  return row
}

const seeded = [
  seedShopOrder(1, [['R05', 0, 1]], 'paid', 2),
  seedShopOrder(2, [['R06', 1, 1], ['R04', 0, 2]], 'paid', 5),
  seedShopOrder(3, [['R03', 0, 1]], 'paid', 41),
  seedShopOrder(4, [['R10', 1, 2]], 'paid', 44),
  seedShopOrder(5, [['R23', 0, 1]], 'paid', 9),
  seedShopOrder(6, [['R27', 0, 1]], 'pending_payment', 0.1),
  seedShopOrder(7, [['R14', 0, 2]], 'shipped', 30),
  seedShopOrder(8, [['R01', 0, 1]], 'shipped', 52),
  seedShopOrder(9, [['R25', 0, 1], ['R28', 0, 3]], 'shipped', 70),
  seedShopOrder(10, [['R06', 2, 1]], 'completed', 300),
  seedShopOrder(11, [['R19', 0, 1]], 'completed', 260),
  seedShopOrder(12, [['R08', 0, 1]], 'completed', 200),
  seedShopOrder(13, [['R12', 0, 1]], 'closed', 26),
  seedShopOrder(14, [['R21', 0, 4]], 'completed', 230),
]
shopEvents.sort((a, b) => a.time.localeCompare(b.time))

/* 售后样例：待处理仅退款（阻止发货）、待处理退货退款、买家已寄回待确认（5 小时后到期）。 */
createAftersale({ order_item_id: seeded[4].lines[0].id, type: 'refund_only', reason: '不想要了', quantity: 1, amount_cents: seeded[4].lines[0].pay_cents, description: '拍错了型号' })
createAftersale({ order_item_id: seeded[9].lines[0].id, type: 'return_refund', reason: '质量问题', quantity: 1, amount_cents: seeded[9].lines[0].pay_cents, description: '降噪开启后有持续底噪' })
const returned = createAftersale({ order_item_id: seeded[10].lines[0].id, type: 'return_refund', reason: '商品与描述不符', quantity: 1, amount_cents: seeded[10].lines[0].pay_cents })
aftersaleOps.approve(returned, '上海市 闵行区 申长路 988 号 B 座 3 层 售后中心 021-60001234')
aftersaleOps.shipReturn(returned, 'SF1488862201')
returned.created_at = returned.logs[0].time = hoursAgo(200)
returned.logs[1].time = hoursAgo(190)
returned.logs[2].time = hoursAgo(163)
returned.deadline_at = hoursAgo(-5)

/* 快到处理时限：38 小时前对待发货订单申请的仅退款，到期自动同意，同时挡住了这笔订单发货。 */
const urgent = createAftersale({ order_item_id: seeded[2].lines[0].id, type: 'refund_only', reason: '尺码或规格不合适', quantity: 1, amount_cents: seeded[2].lines[0].pay_cents, description: '想换 24 寸，28 寸太大了' })
urgent.created_at = urgent.logs[0].time = hoursAgo(38)
urgent.deadline_at = hoursAgo(-10)

/* ---------------- 营销：店铺券适用范围、秒杀报名场次 ---------------- */

export const couponScopes = new Map<string, string[]>()

/**
 * 商家可报名的场次：共享的 flashSessions 加上更远的平台场次（只用于报名，不进入买家会场）。
 * 报名截止为开场前 30 分钟。
 */
const upcoming = (hours: number, title: string): FlashSessionRow => ({ id: `fs-plan-${hours}`, title, starts_at: hoursAgo(-hours), ends_at: hoursAgo(-hours - 2), items: [] })
export const plannedFlashSessions: FlashSessionRow[] = [upcoming(20, '明日 10 点场'), upcoming(44, '后天 10 点场'), upcoming(68, '周末大促 0 点场')]

export function registrationSessions() {
  return [...flashSessions, ...plannedFlashSessions].map((s) => ({ ...s, register_deadline: at(s.starts_at, -0.5) }))
}

/* ---------------- 结算单 ---------------- */

export interface StatementRow {
  id: string
  shop_id: string
  period: string
  order_count: number
  gross_cents: Cents
  commission_cents: Cents
  refund_cents: Cents
  subsidy_cents: Cents
  net_cents: Cents
  status: 'pending_review' | 'settled'
  settled_at?: string
}

export const statements: StatementRow[] = []
for (let week = 0; week < 8; week++) {
  const end = new Date(Date.now() - (week * 7 + 1) * 86400_000)
  const start = new Date(end.getTime() - 6 * 86400_000)
  const gross = 1800000 + ((week * 7919) % 900000) * 3
  const commission = Math.round(gross * 0.05)
  const refund = 30000 + ((week * 3571) % 60000)
  const subsidy = week % 3 === 0 ? 12000 : 0
  statements.push({
    id: `stm-${week + 1}`,
    shop_id: 's-roamix',
    period: `${start.toISOString().slice(0, 10)} 至 ${end.toISOString().slice(0, 10)}`,
    order_count: 260 + ((week * 37) % 90),
    gross_cents: gross,
    commission_cents: commission,
    refund_cents: refund,
    subsidy_cents: subsidy,
    net_cents: gross - commission - refund + subsidy,
    status: week === 0 ? 'pending_review' : 'settled',
    settled_at: week === 0 ? undefined : new Date(end.getTime() + 2 * 86400_000).toISOString(),
  })
}

/* ---------------- 商家消息（站内信） ---------------- */

export type MerchantMessageType = 'order' | 'aftersale' | 'audit' | 'platform'
export interface MerchantMessageRow {
  id: string
  shop_id: string
  type: MerchantMessageType
  title: string
  body: string
  link?: string
  created_at: string
}

export const merchantMessages: MerchantMessageRow[] = [
  { id: 'mm-1', shop_id: 's-roamix', type: 'audit', title: '商品审核未通过', body: '「户外真空保温壶 大容量 1L」主图含有未授权的第三方商标，请更换后重新提交。', link: '/products?status=rejected', created_at: hoursAgo(7) },
  { id: 'mm-2', shop_id: 's-roamix', type: 'platform', title: '双十二大促报名开启', body: '12 月 12 日 0 点场与 20 点场秒杀开放报名，报名截止前可修改活动价与库存。', link: '/marketing/flash', created_at: hoursAgo(26) },
  { id: 'mm-3', shop_id: 's-roamix', type: 'platform', title: '结算周期调整说明', body: '自下月起结算周期调整为每周一，结算单生成后 2 个工作日内转入可提现余额。', created_at: daysAgo(3) },
  { id: 'mm-4', shop_id: 's-roamix', type: 'audit', title: '商品已违规下架', body: '「轻薄移动电源 20000mAh」抽检发现标称容量与实测不符，已下架。', link: '/products?status=taken_down', created_at: daysAgo(5) },
]
/** 已读记录：键为 `${shop_id}:${message_id}`。 */
export const readMessages = new Set<string>(['s-roamix:mm-3', 's-roamix:mm-4'])

export const platformNotices = [
  { id: 'nt-1', title: '双十二大促报名开启，截止 12 月 5 日', created_at: hoursAgo(26) },
  { id: 'nt-2', title: '关于加强商品主图版权审核的通知', created_at: daysAgo(2) },
  { id: 'nt-3', title: '结算周期调整为每周一', created_at: daysAgo(3) },
]

/** 新订单、新售后事件同时作为站内信展示；消息 ID 与通知流事件序号对应。 */
export function shopMessages(shopId: string) {
  const fromEvents = shopEvents.flatMap((e, i): MerchantMessageRow[] => {
    if (e.shop_id !== shopId) return []
    return e.type === 'new_order'
      ? [{ id: `evt-${i + 1}`, shop_id: shopId, type: 'order' as const, title: '新订单待发货', body: `订单 ${e.ref} 已支付，请在 48 小时内发货。`, link: `/orders/${e.ref}`, created_at: e.time }]
      : [{ id: `evt-${i + 1}`, shop_id: shopId, type: 'aftersale' as const, title: '新的售后申请', body: `售后单 ${e.ref} 等待处理。`, link: `/aftersale/${e.ref}`, created_at: e.time }]
  })
  return [...fromEvents, ...merchantMessages.filter((m) => m.shop_id === shopId)].sort((a, b) => b.created_at.localeCompare(a.created_at))
}

export function pushMerchantMessage(shopId: string, type: MerchantMessageType, title: string, body: string, link?: string) {
  merchantMessages.unshift({ id: nextId('MM'), shop_id: shopId, type, title, body, link, created_at: now() })
}

/* ---------------- 经营数据（日粒度汇总的模拟） ---------------- */

function noise(text: string) {
  let h = 2166136261
  for (const ch of text) h = Math.imul(h ^ ch.charCodeAt(0), 16777619)
  return (h >>> 0) / 4294967295
}

/** Asia/Shanghai 日期，offsetDays 为向前的天数。 */
export function shanghaiDate(offsetDays = 0) {
  return new Date(Date.now() + 8 * 3600_000 - offsetDays * 86400_000).toISOString().slice(0, 10)
}

/** 某店某日的汇总指标；当日只统计到当前时刻，并叠加当日真实支付订单。 */
export function dailyStat(shopId: string, date: string, fraction = 1) {
  const r = noise(shopId + date)
  const weekday = new Date(`${date}T00:00:00+08:00`).getUTCDay()
  const weekend = weekday === 0 || weekday === 6 ? 1.25 : 1
  const visitors = Math.round((1800 + r * 900) * weekend * fraction)
  const ordersCount = Math.round(visitors * (0.022 + r * 0.012))
  const avg = 42000 + Math.round(r * 18000)
  const real = orders.filter((o) => o.shop_id === shopId && o.paid_at && new Date(new Date(o.paid_at).getTime() + 8 * 3600_000).toISOString().slice(0, 10) === date)
  const payCents = ordersCount * avg + real.reduce((s, o) => s + o.pay_cents, 0)
  const totalOrders = ordersCount + real.length
  const refundCents = Math.round(payCents * (0.025 + noise(date + shopId) * 0.03))
  return { date, visitors, orders: totalOrders, pay_cents: payCents, refund_cents: refundCents }
}

/** 商品在区间内的销量与支付金额（模拟汇总）。 */
export function productStat(productId: string, days: number) {
  const p = product(productId)!
  const sales = Math.round((p.sales / 120) * days * (0.6 + noise(productId + days) * 0.8))
  return { sales, pay_cents: sales * Math.min(...p.skus.map((s) => s.price_cents)) }
}

/* ---------------- 异步任务：导出与智能补全 ---------------- */

export const exportTasks = new Map<string, { id: string; shop_id: string; kind: 'products' | 'orders'; status: 'running' | 'succeeded'; created_at: string; csv?: string }>()

export interface DraftSuggestionRow { field: string; label: string; current: string; suggested: string; evidence: string }
export const draftTasks = new Map<string, { id: string; shop_id: string; staff_id: string; ready_at: number; suggestions: DraftSuggestionRow[] }>()

/** 智能补全：从标题、类目模板与同类在售商品得出字段级建议（模拟模型输出，只作建议，采纳后走正常保存）。 */
export function draftSuggestions(input: { title: string; category_id: string; subtitle: string; description: string; attributes: Record<string, string> }) {
  const peers = products.filter((p) => p.category_id === input.category_id && p.status === 'on_sale')
  const keyword = input.title.trim().split(/\s+/)[0]
  const similar = peers.find((p) => p.title.includes(keyword)) ?? peers[0]
  const out: DraftSuggestionRow[] = []
  const subtitle = `${similar.subtitle.split('，')[0]}，轻巧耐用，日常与出行都合适`
  if (input.subtitle !== subtitle) out.push({ field: 'subtitle', label: '副标题', current: input.subtitle, suggested: subtitle, evidence: `参考同类在售商品「${similar.title}」的卖点表述` })
  if (input.description.length < 40) {
    out.push({ field: 'description', label: '详情文案', current: input.description, suggested: `${input.title}。${similar.description}支持 7 天无理由退货，整机质保一年。`, evidence: '当前详情不足 40 字；详情过短的商品转化率明显低于同类平均' })
  }
  for (const attr of categoryAttributes[input.category_id]) {
    if (input.attributes[attr.name]) continue
    const value = similar.attributes[attr.name] ?? attr.options?.[0]
    if (!value) continue
    out.push({ field: `attribute:${attr.name}`, label: attr.name, current: '', suggested: value, evidence: `同类商品「${similar.title}」的${attr.name}为「${value}」${attr.required ? '；该属性为类目必填' : ''}` })
  }
  return out
}
