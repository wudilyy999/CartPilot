/**
 * 商家端主动提示（M-AG-07，docs/platform/07 §6.2）：发货截止、售后处理时限、补货、滞销。
 * 全部由平台规则从实时库存、近 30 天销量与订单状态算出，不经过模型；页面提示与经营助手对话共用这里的结果。
 */
import type { AftersaleDeadlineCardData, AgentInsight, RestockCardData, ShipDeadlineCardData, SlowMoversCardData } from '@cartpilot/contracts'
import { products, specLabel, type ProductRow } from './catalog'
import { productStat } from './merchant-extra'
import { ACTIVE_AS, aftersales, lineOf, now, orders, type AftersaleRow, type OrderRow } from './trade'

const HOUR = 3600_000
const LIMIT = 10
/** 可售库存不够卖这么多天就提醒补货 */
const COVER_DAYS = 7
/** 建议补到够卖这么多天 */
const TARGET_DAYS = 30
/** 按近 30 天销量要卖这么多天以上算滞销 */
const SLOW_DAYS = 45

const yuan = (cents: number) => `¥${Math.round(cents / 100).toLocaleString('zh-CN')}`
const price = (cents: number) => `¥${(cents / 100).toFixed(2)}`

export const shipDeadline = (o: OrderRow) => new Date(new Date(o.paid_at!).getTime() + 48 * HOUR).toISOString()
/** 待发货且距发货截止不足 12 小时（含已超时）。 */
export const overdueRisk = (o: OrderRow) => o.status === 'paid' && new Date(shipDeadline(o)).getTime() - Date.now() < 12 * HOUR

const onSaleOf = (shopId: string) => products.filter((p) => p.shop_id === shopId && p.status === 'on_sale')
const sales30 = (p: ProductRow) => productStat(p.id, 30).sales

/** 低于预警线或不够卖 7 天的规格；售罄的排前面，其余按每天的销售额从高到低。 */
export function restock(shopId: string) {
  const rows = onSaleOf(shopId)
    .flatMap((p) => {
      const daily = sales30(p) / 30 / p.skus.length
      return p.skus.filter((s) => s.stock.available <= s.stock.alert_threshold || s.stock.available < daily * COVER_DAYS).map((s) => ({ p, s, daily }))
    })
    .sort((a, b) => Number(a.s.stock.available > 0) - Number(b.s.stock.available > 0) || b.daily * b.s.price_cents - a.daily * a.s.price_cents)
  if (!rows.length) return null
  const card: RestockCardData = {
    kind: 'restock',
    title: '补货清单',
    source: '实时库存 · 近 30 天销量',
    verified_at: now(),
    total: rows.length,
    items: rows.slice(0, LIMIT).map(({ p, s, daily }) => ({
      sku_id: s.id,
      product_id: p.id,
      title: p.title,
      spec_label: specLabel(s.spec),
      image: p.image,
      available: s.stock.available,
      daily_sales: Number(daily.toFixed(1)),
      suggested: Math.max(Math.ceil(daily * TARGET_DAYS), s.stock.alert_threshold * 2) - s.stock.available,
      link: `/inventory?q=${encodeURIComponent(s.code)}`,
    })),
  }
  return { card, soldOut: rows.filter((r) => r.s.stock.available === 0).length }
}

/** 有库存、按近 30 天销量要卖 45 天以上（或 30 天没卖出）的商品，按压着的库存金额排序。 */
export function slowMovers(shopId: string) {
  const rows = onSaleOf(shopId)
    .map((p) => {
      const sales = sales30(p)
      const available = p.skus.reduce((sum, s) => sum + s.stock.available, 0)
      return { p, sales, available, cover: sales ? Math.round(available / (sales / 30)) : null, value: p.skus.reduce((sum, s) => sum + s.stock.available * s.price_cents, 0) }
    })
    .filter((r) => r.available > 0 && (r.cover === null || r.cover >= SLOW_DAYS))
    .sort((a, b) => b.value - a.value)
  if (!rows.length) return null
  const card: SlowMoversCardData = {
    kind: 'slow_movers',
    title: '周转慢的商品',
    source: '实时库存 · 近 30 天销量',
    verified_at: now(),
    total: rows.length,
    items: rows.slice(0, LIMIT).map(({ p, sales, available, cover, value }) => ({ product_id: p.id, title: p.title, image: p.image, sales_30d: sales, available, cover_days: cover, stock_value_cents: value, link: `/products/${p.id}/edit` })),
  }
  return { card, valueCents: rows.reduce((sum, r) => sum + r.value, 0) }
}

/** 12 小时内到发货截止（含已超时）的订单，截止早的在前；买家正在申请仅退款的不能直接发货。 */
export function shipDeadlines(shopId: string) {
  const rows = orders.filter((o) => o.shop_id === shopId && overdueRisk(o)).sort((a, b) => a.paid_at!.localeCompare(b.paid_at!))
  if (!rows.length) return null
  const card: ShipDeadlineCardData = {
    kind: 'ship_deadline',
    title: '快到发货时限的订单',
    source: '订单状态 · 付款后 48 小时内发货',
    verified_at: now(),
    total: rows.length,
    items: rows.slice(0, LIMIT).map((o) => ({
      order_no: o.order_no,
      summary: o.lines.length > 1 ? `${o.lines[0].title} 等 ${o.lines.length} 件商品` : `${o.lines[0].title} · ${o.lines[0].spec_label}`,
      image: o.lines[0].image,
      quantity: o.lines.reduce((sum, l) => sum + l.quantity, 0),
      deadline: shipDeadline(o),
      blocked: aftersales.some((a) => a.order_no === o.order_no && a.type === 'refund_only' && ACTIVE_AS.includes(a.status)) ? '买家申请了仅退款，先处理售后' : undefined,
      link: `/orders/${o.order_no}`,
    })),
  }
  return { card, overdue: rows.filter((o) => new Date(shipDeadline(o)).getTime() < Date.now()).length, firstDeadline: shipDeadline(rows[0]) }
}

export function shipInsight(shopId: string): AgentInsight | null {
  const found = shipDeadlines(shopId)
  if (!found) return null
  const { card, overdue, firstDeadline } = found
  const left = Math.floor((new Date(firstDeadline).getTime() - Date.now()) / HOUR)
  return {
    headline: overdue ? `${overdue} 笔订单已经超过发货时限` : `${card.total} 笔订单 12 小时内要发货`,
    detail: `${overdue ? `超时最久的一笔已超过 ${Math.max(1, -left)} 小时` : `最急的一笔${left < 1 ? '不到 1 小时' : `还剩 ${left} 小时`}`}。超时发货会影响店铺评分。`,
    tone: 'attention',
    sources: ['订单状态', '付款后 48 小时内发货'],
    verified_at: now(),
    ask: { label: '先发哪几单', prompt: '哪些订单快到发货时限了，先发哪几单？' },
    link: { label: '去发货', to: '/orders?status=paid&overdue=1' },
    card,
  }
}

export function restockInsight(shopId: string): AgentInsight | null {
  const found = restock(shopId)
  if (!found) return null
  const { card, soldOut } = found
  const low = card.total - soldOut
  const top = card.items[0]
  return {
    headline: soldOut ? `${soldOut} 个规格已售罄${low ? `，${low} 个不够卖 ${COVER_DAYS} 天` : ''}` : `${card.total} 个规格不够卖 ${COVER_DAYS} 天`,
    detail: `最该先补的是「${top.title}」${top.spec_label}，近 30 天每天卖 ${top.daily_sales} 件。建议量按够卖 ${TARGET_DAYS} 天估算。`,
    tone: 'attention',
    sources: ['实时库存', '近 30 天销量'],
    verified_at: now(),
    ask: { label: '生成补货单', prompt: '帮我按销量生成补货单' },
    link: { label: '去库存', to: '/inventory?low_only=1' },
    card,
  }
}

export function slowInsight(shopId: string): AgentInsight | null {
  const found = slowMovers(shopId)
  if (!found) return null
  const { card, valueCents } = found
  const top = card.items[0]
  return {
    headline: `${card.total} 件商品周转超过 ${SLOW_DAYS} 天，压着 ${yuan(valueCents)} 的货`,
    detail: `最慢的是「${top.title}」，${top.cover_days === null ? '近 30 天没有卖出' : `按近 30 天销量要 ${top.cover_days} 天才能卖完`}。货值按当前售价计算。`,
    tone: 'neutral',
    sources: ['实时库存', '近 30 天销量'],
    verified_at: now(),
    ask: { label: '怎么清库存', prompt: '这些滞销商品怎么清库存？' },
    link: { label: '去商品', to: '/products' },
    card,
  }
}

/** 到期后平台的自动处理（docs/platform/05 §6）；待处理的退货退款没有自动处理。 */
function onExpire(a: AftersaleRow) {
  if (a.status === 'returned') return '到期自动确认收货并退款'
  return a.type === 'refund_only' ? '到期自动同意并退款' : undefined
}

/** 需要商家处理（待处理申请、买家已寄回待确认收货）且 12 小时内到期（含已过期）的售后，截止早的在前。 */
export function aftersaleDeadlines(shopId: string) {
  const rows = aftersales
    .filter((a) => a.shop_id === shopId && (a.status === 'requested' || a.status === 'returned') && new Date(a.deadline_at!).getTime() - Date.now() < 12 * HOUR)
    .sort((a, b) => a.deadline_at!.localeCompare(b.deadline_at!))
  if (!rows.length) return null
  const card: AftersaleDeadlineCardData = {
    kind: 'aftersale_deadline',
    title: '快到处理时限的售后',
    source: '售后状态 · 平台超时规则',
    verified_at: now(),
    total: rows.length,
    items: rows.slice(0, LIMIT).map((a) => {
      const { line } = lineOf(a.line_id)
      return { as_no: a.as_no, title: `${line.title} · ${line.spec_label}`, image: line.image, type: a.type, stage: a.status as 'requested' | 'returned', reason: a.reason, amount_cents: a.amount_cents, deadline: a.deadline_at!, on_expire: onExpire(a), link: `/aftersale/${a.as_no}` }
    }),
  }
  return { card, rows }
}

export function aftersaleInsight(shopId: string): AgentInsight | null {
  const found = aftersaleDeadlines(shopId)
  if (!found) return null
  const { card, rows } = found
  const first = rows[0]
  const item = card.items[0]
  const left = Math.floor((new Date(item.deadline).getTime() - Date.now()) / HOUR)
  const when = left < 0 ? `已超过处理时限 ${Math.max(1, -left)} 小时` : left < 1 ? '不到 1 小时就到期' : `还剩 ${left} 小时`
  const what = first.status === 'returned' ? '买家已寄回，等你确认收货' : `${first.type === 'refund_only' ? '仅退款' : '退货退款'}申请 ${price(first.amount_cents)}`
  return {
    headline: `${card.total} 个售后 12 小时内要处理`,
    detail: `最急的是「${lineOf(first.line_id).line.title}」：${what}，${when}${item.on_expire ? `，${item.on_expire}` : ''}。`,
    tone: 'attention',
    sources: ['售后状态', '平台超时规则'],
    verified_at: now(),
    ask: { label: '先处理哪几个', prompt: '哪些售后快到处理时限了，先处理哪几个？' },
    link: { label: '去处理', to: '/aftersale' },
    card,
  }
}
