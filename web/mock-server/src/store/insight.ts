/**
 * 助手的电商卡片与页面内提示（docs/platform/07 §6.3）：全部由平台规则计算——同类对比、价格试算、
 * 物流轨迹、售后资格，不经过模型。对话里的卡片与页面上的提示共用这里的结果，保证数字一致。
 */
import type { AftersaleQuoteCardData, AgentInsight, CompareCardData, PriceBreakdown, SavingsCardData, SavingsStep, TrackingCardData } from '@cartpilot/contracts'
import { compareRows, hasPhoto, minPrice, onSale, shop, sku, specLabel, toCard, type ProductRow } from './catalog'
import { ACTIVE_AS, aftersales, cart, claimable, couponTemplates, eligibility, now, quote, userCoupons, type OrderRow, type QuoteItem } from './trade'

const yuan = (cents: number) => `¥${(cents / 100).toFixed(2).replace(/\.00$/, '')}`
const hoursSince = (iso: string) => Math.floor((Date.now() - new Date(iso).getTime()) / 3600_000)
const score = (p: ProductRow) => p.rating * 1000 + Math.log10(p.review_count + 1)

/** 同类：同一二级分类的在售商品。 */
function peersOf(target: ProductRow) {
  return onSale().filter((p) => p.kind === target.kind && p.id !== target.id)
}

export function compareCard(rows: ProductRow[], title: string): CompareCardData {
  const pick = rows.reduce((best, p, i) => (score(p) > score(rows[best]) ? i : best), 0)
  const winner = rows[pick]
  return {
    kind: 'compare',
    title,
    source: `平台商品库 · ${rows.reduce((s, p) => s + p.review_count, 0).toLocaleString('zh-CN')} 条评价`,
    verified_at: now(),
    products: rows.map(toCard),
    rows: compareRows(rows),
    pick,
    pick_reason: `评分 ${winner.rating.toFixed(1)}（${winner.review_count.toLocaleString('zh-CN')} 条评价），这几件里最高`,
  }
}

/** 与价位相近（0.5–2 倍）的同类中评分最高的两件对比，有实拍图的优先；没有同类时返回 undefined。 */
export function peerCompare(target: ProductRow) {
  const price = minPrice(target)
  const peers = peersOf(target)
    .filter((p) => minPrice(p) >= price / 2 && minPrice(p) <= price * 2)
    .sort((a, b) => Number(hasPhoto(b)) - Number(hasPhoto(a)) || score(b) - score(a))
    .slice(0, 2)
    .sort((a, b) => score(b) - score(a))
  if (!peers.length) return undefined
  return compareCard([target, ...peers], `和同类「${target.kind}」比一比`)
}

export function productInsight(target: ProductRow): AgentInsight | null {
  const peers = peersOf(target)
  if (peers.length < 2) return null
  const prices = [...peers.map(minPrice)].sort((a, b) => a - b)
  const median = prices[Math.floor(prices.length / 2)]
  const price = minPrice(target)
  const top = Math.max(1, Math.ceil(((peers.filter((p) => p.rating > target.rating).length + 1) / (peers.length + 1)) * 100))
  const rated = top <= 50 ? `评分排同类前 ${top}%` : '评分低于同类一半以上'
  const diff = price - median
  const cheaper = diff < 0
  return {
    headline: diff === 0 ? `和同类中位价持平，${rated}` : `比同类中位价${cheaper ? '低' : '高'} ${yuan(Math.abs(diff))}，${rated}`,
    detail: `同类「${target.kind}」在售 ${peers.length + 1} 件，中位价 ${yuan(median)}。这件 ${yuan(price)} 起，评分 ${target.rating.toFixed(1)}。`,
    tone: cheaper && top <= 50 ? 'positive' : !cheaper && top > 50 ? 'attention' : 'neutral',
    sources: ['平台实时价格', `同类在售 ${peers.length + 1} 件`, `${target.review_count.toLocaleString('zh-CN')} 条评价`],
    verified_at: now(),
    ask: { label: '贵在哪、值不值', prompt: `「${target.title}」和同类比贵在哪？值得买吗？` },
    card: peerCompare(target),
  }
}

const savings = (p: PriceBreakdown) => p.shop_discount_cents + p.platform_discount_cents - p.shipping_cents

/**
 * 凑单方案：先领能用上的券，再为差一点满减的店铺挑一件最便宜的凑单品。
 * 步骤按顺序逐步试算，每一步的“多省”是试算前后优惠的差，合计正好等于前后对比。
 */
export function savingsPlan(): SavingsCardData | null {
  const selected: QuoteItem[] = cart.filter((c) => c.selected).map((c) => ({ sku_id: c.sku_id, quantity: c.quantity }))
  if (!selected.length) return null
  const before = quote(selected).price
  const shopIds = [...new Set(selected.map((i) => sku(i.sku_id)!.product.shop_id))]
  const claims = couponTemplates.filter((t) => claimable(t) && (t.issuer === 'platform' || shopIds.includes(t.shop_id!))).map((t) => t.id)
  const steps: SavingsStep[] = []
  let current = before
  for (const id of claims) {
    const next = quote(selected, {}, claims.slice(0, claims.indexOf(id) + 1)).price
    const t = couponTemplates.find((x) => x.id === id)!
    steps.push({ kind: 'claim', template_id: id, label: `领取「${t.title}」`, detail: t.issuer === 'platform' ? '平台券' : t.shop_name!, gain_cents: savings(next) - savings(current) })
    current = next
  }
  let items = selected
  const enabling = new Set<string>()
  for (const shopId of shopIds) {
    const amount = items.filter((i) => sku(i.sku_id)!.product.shop_id === shopId).reduce((s, i) => s + sku(i.sku_id)!.sku.price_cents * i.quantity, 0)
    const held = new Set([...userCoupons.filter((c) => c.status === 'unused').map((c) => c.template_id), ...claims])
    const target = couponTemplates
      .filter((t) => t.issuer === 'shop' && t.shop_id === shopId && held.has(t.id) && amount < t.threshold_cents)
      .sort((a, b) => a.threshold_cents - b.threshold_cents)[0]
    if (!target) continue
    const gap = target.threshold_cents - amount
    const inCart = new Set(items.map((i) => sku(i.sku_id)!.product.id))
    const filler = onSale()
      .filter((p) => p.shop_id === shopId && !inCart.has(p.id))
      .flatMap((p) => p.skus.filter((s) => s.stock.available > 0 && s.price_cents >= gap).map((s) => ({ p, s })))
      .sort((a, b) => a.s.price_cents - b.s.price_cents || Number(hasPhoto(b.p)) - Number(hasPhoto(a.p)) || score(b.p) - score(a.p))[0]
    if (!filler) continue
    const nextItems = [...items, { sku_id: filler.s.id, quantity: 1 }]
    const next = quote(nextItems, {}, claims).price
    const gain = savings(next) - savings(current)
    if (gain <= 0) continue
    enabling.add(target.id)
    steps.push({ kind: 'add', sku_id: filler.s.id, product_id: filler.p.id, label: filler.p.title, detail: `${specLabel(filler.s.spec)} · 凑满「${target.title}」`, image: filler.p.image, price_cents: filler.s.price_cents, gain_cents: gain })
    items = nextItems
    current = next
  }
  const kept = steps.filter((s) => s.kind === 'add' || s.gain_cents > 0 || enabling.has(s.template_id))
  if (savings(current) <= savings(before)) return null
  return { kind: 'savings', title: '凑单与用券方案', source: '平台价格试算', verified_at: now(), before, after: current, steps: kept }
}

export function cartInsight(): AgentInsight | null {
  const plan = savingsPlan()
  if (!plan) return null
  const gain = (kind: 'claim' | 'add') => plan.steps.filter((s) => s.kind === kind).reduce((sum, s) => sum + s.gain_cents, 0)
  const extraItems = plan.after.items_cents - plan.before.items_cents
  const total = savings(plan.after) - savings(plan.before)
  const claims = plan.steps.filter((s) => s.kind === 'claim').length
  return {
    headline: extraItems > 0 ? `再加 ${yuan(extraItems)}，一共能多省 ${yuan(total)}` : `领 ${claims} 张券，能多省 ${yuan(total)}`,
    detail: extraItems > 0 ? `${gain('claim') > 0 ? `领券直接省 ${yuan(gain('claim'))}，` : ''}凑单再省 ${yuan(gain('add'))}，凑单品实际只多花 ${yuan(extraItems - gain('add'))}。` : '不用多买，领了结算时自动使用。',
    tone: 'positive',
    sources: ['平台价格试算', `已选 ${cart.filter((c) => c.selected).length} 种商品`],
    verified_at: now(),
    ask: { label: '还有更省的吗', prompt: '帮我凑单省钱：看看购物车怎么搭配用券最划算' },
    card: plan,
  }
}

export function trackingCard(o: OrderRow): TrackingCardData {
  const events = o.shipment?.events ?? []
  const last = events[0]?.time ?? o.paid_at ?? o.created_at
  return {
    kind: 'tracking',
    title: o.shipment ? '物流进度' : '发货进度',
    source: o.shipment ? `${o.shipment.carrier} 物流轨迹` : '订单状态',
    verified_at: now(),
    order_no: o.order_no,
    carrier: o.shipment?.carrier,
    waybill_no: o.shipment?.waybill_no,
    status: events[0]?.status ?? '待发货',
    quiet_hours: hoursSince(last),
    events,
  }
}

export function aftersaleCard(o: OrderRow, lineId: string): AftersaleQuoteCardData {
  const line = o.lines.find((l) => l.id === lineId)!
  const e = eligibility(lineId)
  return {
    kind: 'aftersale_quote',
    title: '可退金额',
    source: '平台售后规则',
    verified_at: now(),
    order_no: o.order_no,
    item: { title: line.title, spec_label: line.spec_label, image: line.image, quantity: line.quantity },
    paid_cents: line.pay_cents,
    refunded_cents: line.refunded_cents,
    max_refund_cents: e.max_amount_cents,
    types: e.types,
    deadline: e.deadline,
  }
}

/** 订单中第一件可以申请售后的商品（没有进行中的售后、仍有可退金额、未过售后期）。 */
export function refundableLine(o: OrderRow) {
  return o.lines.find((l) => {
    const e = eligibility(l.id)
    return e.types.length > 0 && new Date(e.deadline).getTime() > Date.now() && !aftersales.some((a) => a.line_id === l.id && ACTIVE_AS.includes(a.status))
  })
}

export function orderInsight(o: OrderRow): AgentInsight | null {
  if (o.status === 'paid') {
    const hours = hoursSince(o.paid_at!)
    return {
      headline: hours >= 24 ? `付款 ${hours} 小时了，商家还没发货` : `付款 ${hours < 1 ? '不到 1' : hours} 小时，商家正在备货`,
      detail: hours >= 24 ? '可以提醒商家尽快发货，每天能提醒一次。' : '一般 48 小时内发货，发货后这里会显示物流轨迹。',
      tone: hours >= 24 ? 'attention' : 'neutral',
      sources: ['订单状态', `${shop(o.shop_id).name}`],
      verified_at: now(),
      ask: { label: '要不要催商家', prompt: `订单 ${o.order_no} 还没发货，要不要催一下商家？` },
    }
  }
  if (o.status === 'shipped') {
    const card = trackingCard(o)
    const quiet = card.quiet_hours >= 48
    return {
      headline: quiet ? `物流 ${Math.floor(card.quiet_hours / 24)} 天没有更新了` : `${card.status} · ${card.quiet_hours < 1 ? '刚刚' : `${card.quiet_hours} 小时前`}更新`,
      detail: quiet ? '可以让助手帮你设一个物流跟进提醒，有变化时第一时间告诉你。' : o.shipment!.events[0].description,
      tone: quiet ? 'attention' : 'neutral',
      sources: [`${o.shipment!.carrier} 物流轨迹`],
      verified_at: now(),
      ask: { label: quiet ? '帮我盯着物流' : '物流有问题？', prompt: `订单 ${o.order_no} 的物流有问题，帮我看看现在到哪了、要不要催一下？` },
    }
  }
  if (o.status === 'completed') {
    const line = refundableLine(o)
    if (!line) return null
    const card = aftersaleCard(o, line.id)
    return {
      headline: `「${line.title}」还能退 ${yuan(card.max_refund_cents)}`,
      detail: `售后期到 ${new Date(card.deadline).toLocaleDateString('zh-CN', { month: 'long', day: 'numeric' })}，有问题可以随时申请。`,
      tone: 'neutral',
      sources: ['平台售后规则', '订单实付金额'],
      verified_at: now(),
      ask: { label: '帮我申请售后', prompt: `订单 ${o.order_no} 的「${line.title}」有问题，帮我申请售后` },
      card,
    }
  }
  return null
}
