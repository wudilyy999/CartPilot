/**
 * 模拟智能体运行时（docs/platform/07）：脚本化的“模拟模型”根据用户输入选择工具，
 * 工具调用的都是 store 中的真实规则（搜索、试算、购物车、售后资格），写操作只生成改动预览。
 */
import type { AgentEvent, AgentMessage, Automation, AssistantMemory, Conversation, PageContext, Proposal, SavingsCardData, ToolActivity } from '@cartpilot/contracts'
import { Fail } from '../http'
import { firstAvailable, minPrice, onSale, product, products, sku, specLabel, toCard, type ProductRow } from './catalog'
import { aftersaleCard, compareCard, peerCompare, productInsight, refundableLine, savingsPlan, trackingCard } from './insight'
import { cart, claimable, claimCoupon, reviews, couponTemplates, createAftersale, createCheckout, ledger, nextId, now, order, orders, quote, template } from './trade'
import { currentShop, priceLogs, staffAccounts } from './merchant-extra'
import { aftersaleDeadlines, restock, shipDeadlines, slowMovers } from './merchant-insight'

export interface ConversationRow extends Conversation {
  owner: string
  role: 'buyer' | 'merchant'
  messages: AgentMessage[]
}

export interface RunRow {
  id: string
  conversation_id: string
  message_id: string
  status: 'running' | 'succeeded' | 'cancelled' | 'failed'
  events: { id: string; event: AgentEvent }[]
  cancel: boolean
  listeners: Set<() => void>
}

export const conversations: ConversationRow[] = []
export const runs = new Map<string, RunRow>()
export const proposals = new Map<string, Proposal & { owner: string; payload: unknown }>()
export const automations: (Automation & { owner: string })[] = []
export const memories: AssistantMemory[] = [
  { id: 'mem-1', content: '偏好低调的深色款，不喜欢亮色', created_at: new Date(Date.now() - 20 * 86400_000).toISOString() },
  { id: 'mem-2', content: '经常出差，看重便携与重量', created_at: new Date(Date.now() - 8 * 86400_000).toISOString() },
]
export const agentState = { available: true, model_label: '模拟模型 · mockllm' }

const minutes = (m: number) => new Date(Date.now() + m * 60_000).toISOString()
export const yuan = (cents: number) => `¥${(cents / 100).toFixed(2)}`

export function conversation(id: string, owner: string) {
  const found = conversations.find((c) => c.id === id && c.owner === owner)
  if (!found) throw new Fail(404, 'NOT_FOUND', '会话不存在')
  return found
}

export function createConversation(owner: string, role: 'buyer' | 'merchant', title = '新的对话') {
  const row: ConversationRow = { id: nextId('CV'), owner, role, title, updated_at: now(), preview: '', messages: [] }
  conversations.unshift(row)
  return row
}

function publish(run: RunRow, event: AgentEvent) {
  run.events.push({ id: String(run.events.length + 1), event })
  for (const listener of run.listeners) listener()
}

const pause = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

async function tool(run: RunRow, name: string, label: string, work: () => string) {
  const activity: ToolActivity = { id: nextId('TL'), tool: name, label, status: 'running' }
  publish(run, { type: 'tool.started', message_id: run.message_id, tool: activity })
  const started = Date.now()
  await pause(450 + Math.random() * 500)
  const summary = work()
  publish(run, { type: 'tool.finished', message_id: run.message_id, tool: { ...activity, status: 'succeeded', summary, duration_ms: Date.now() - started } })
}

async function say(run: RunRow, text: string) {
  for (const chunk of text.match(/.{1,6}/gsu) ?? []) {
    if (run.cancel) return
    publish(run, { type: 'message.delta', message_id: run.message_id, delta: chunk })
    await pause(28)
  }
}

function createProposal(owner: string, conversationId: string, input: Omit<Proposal, 'id' | 'status' | 'version' | 'expires_at' | 'conversation_id'>, payload: unknown) {
  const row = { ...input, id: nextId('PR'), status: 'pending' as const, version: 1, expires_at: minutes(30), conversation_id: conversationId, owner, payload }
  proposals.set(row.id, row)
  return row
}

function search(text: string, limit = 4) {
  const words = ['耳机', '降噪', '充电', '行李箱', '登机', '背包', '颈枕', '水壶', '保温', '咖啡', '马克杯', '露营', '睡袋', '登山杖', '收纳', '台灯', '鼠标', '剃须', '吹风', '餐盒', '移动电源', '扩展坞', '窗帘', '宠物']
  const hits = words.filter((w) => text.includes(w))
  const budget = Number(text.match(/(\d{2,5})\s*(元|块)?\s*(以内|以下|内)/)?.[1] ?? 0) * 100
  const matched = (p: ProductRow) => hits.filter((w) => p.title.includes(w) || p.subtitle.includes(w)).length
  let pool = onSale().filter((p) => (hits.length ? matched(p) > 0 : true))
  if (budget) pool = pool.filter((p) => Math.min(...p.skus.map((s) => s.price_cents)) <= budget)
  return { list: pool.sort((a, b) => matched(b) - matched(a) || b.rating * 100 + b.review_count / 100 - (a.rating * 100 + a.review_count / 100)).slice(0, limit), hits, budget }
}

/** 评价摘要：好评与差评各取最近一条原文，模型只转述，不编造。 */
function reviewVoice(p: ProductRow) {
  const rows = reviews.filter((r) => r.product_id === p.id).sort((a, b) => b.created_at.localeCompare(a.created_at))
  const good = rows.find((r) => r.rating >= 4)
  const bad = rows.find((r) => r.rating <= 3)
  return `${good ? `好评里有人说「${good.content.replace(/。$/, '')}」` : ''}${bad ? `${good ? '；' : ''}${bad.rating} 星评价提到「${bad.content.replace(/。$/, '')}」` : '；近期没有 3 星及以下的评价'}`
}

/** 买家助手脚本：按意图选择工具链。 */
async function buyerScript(run: RunRow, owner: string, conv: ConversationRow, text: string, context?: PageContext) {
  const contextProduct = context?.product_id ? product(context.product_id) : undefined

  if (/省|凑单|优惠|券/.test(text) || context?.page === 'cart') {
    const selected = cart.filter((c) => c.selected)
    let plan: SavingsCardData | null = null
    await tool(run, 'view_cart', '查看购物车', () => `已勾选 ${selected.length} 种商品`)
    await tool(run, 'list_coupons', '查找可领的券', () => `找到 ${couponTemplates.filter(claimable).length} 张可领的券`)
    await tool(run, 'quote_price', '逐步试算领券与凑单', () => {
      plan = savingsPlan()
      return plan ? `应付 ${yuan(plan.before.payable_cents)} → ${yuan(plan.after.payable_cents)}` : '当前已是最优组合'
    })
    if (!plan) {
      await say(run, selected.length ? '你勾选的商品已经用上了最优的券组合，暂时没有更省的凑单方案。' : '购物车里还没有勾选商品，勾选后我再帮你算。')
      return
    }
    const card = plan as SavingsCardData
    publish(run, { type: 'card.presented', message_id: run.message_id, card })
    const claims = card.steps.filter((x) => x.kind === 'claim')
    const adds = card.steps.filter((x) => x.kind === 'add')
    const extraItems = card.after.items_cents - card.before.items_cents
    const saved = card.after.shop_discount_cents + card.after.platform_discount_cents - card.before.shop_discount_cents - card.before.platform_discount_cents
    const proposal = createProposal(owner, conv.id, {
      kind: 'cart_changes',
      title: [claims.length && `领 ${claims.length} 张券`, adds.length && `加购 ${adds.length} 件`].filter(Boolean).join('，'),
      lines: [
        ...claims.map((x) => ({ label: x.label, detail: x.detail, after: '领取' })),
        ...adds.map((x) => ({ label: x.label, detail: x.detail, image: x.image, after: '×1', amount_cents: x.price_cents })),
      ],
      effect: `整单优惠多 ${yuan(saved)}，应付 ${yuan(card.before.payable_cents)} → ${yuan(card.after.payable_cents)}`,
      rationale: adds.length ? `凑单品选的是能凑满门槛的最便宜、有货的一件，实际只多花 ${yuan(extraItems - saved)}。` : '这些券你还没领，领了结算时自动使用。',
    }, { add: adds.map((x) => ({ sku_id: x.sku_id, quantity: 1 })), claim: claims.map((x) => x.template_id) })
    publish(run, { type: 'proposal.created', message_id: run.message_id, proposal })
    await say(run, adds.length
      ? `按平台试算，**再加 ${yuan(extraItems)}，优惠能多 ${yuan(saved)}**，相当于凑单品只花 ${yuan(extraItems - saved)}。每一步省多少都列在上面的明细里。确认后我才会领券、加购；结算时平台还会再核一次价。`
      : `不用多买，**领 ${claims.length} 张券就能多省 ${yuan(saved)}**。确认后我帮你领，结算时自动使用。`)
    return
  }

  if (/退|售后|坏|断连|物流|快递|包裹|发货|催/.test(text) || context?.page === 'order') {
    const target = context?.order_no
      ? orders.find((o) => o.order_no === context.order_no)
      : /物流|快递|包裹|发货|催/.test(text) ? orders.find((o) => o.status === 'shipped') : orders.find((o) => refundableLine(o))
    if (!target) {
      await say(run, '我没找到对应的订单。你可以告诉我是哪一单吗？')
      return
    }
    await tool(run, 'get_order', '查看订单', () => `订单 ${target.order_no} · ${target.lines[0].title}${target.lines.length > 1 ? ` 等 ${target.lines.length} 件` : ''}`)
    const wantsRefund = /退|售后|坏|断连/.test(text)
    if (!wantsRefund && (target.status === 'paid' || target.status === 'shipped')) {
      let card = trackingCard(target)
      await tool(run, 'get_tracking', target.shipment ? '查看物流轨迹' : '查看发货进度', () => {
        card = trackingCard(target)
        return target.shipment ? `${card.status}，${card.quiet_hours} 小时前更新` : `付款后 ${card.quiet_hours} 小时未发货`
      })
      publish(run, { type: 'card.presented', message_id: run.message_id, card })
      if (target.status === 'paid') {
        await say(run, card.quiet_hours >= 24
          ? `这单付款已经 **${card.quiet_hours} 小时**，商家还没发货。平台规定 48 小时内发货，超时可以申请赔付。你可以点订单页的「提醒发货」催一下商家，每天能提醒一次。`
          : `付款 ${card.quiet_hours} 小时，商家正在备货，一般 48 小时内发货，暂时不用着急。`)
        return
      }
      if (card.quiet_hours < 48) {
        await say(run, `包裹目前「**${card.status}**」：${target.shipment!.events[0].description}。${card.quiet_hours} 小时前刚更新过，属于正常节奏，暂时不用催。`)
        return
      }
      const proposal = createProposal(owner, conv.id, {
        kind: 'automation',
        title: '开启物流跟进',
        lines: [{ label: target.lines[0].title, detail: `${target.shipment!.carrier} ${target.shipment!.waybill_no}`, image: target.lines[0].image, after: '有新进展时通知我' }],
        effect: '平台每 6 小时检查一次物流，有更新或超过 72 小时仍无变化时通知你',
        rationale: `最近一次更新停在「${card.status}」，已经 ${Math.floor(card.quiet_hours / 24)} 天没有变化。`,
      }, { kind: 'logistics_follow', order_no: target.order_no })
      publish(run, { type: 'proposal.created', message_id: run.message_id, proposal })
      await say(run, `包裹停在「**${card.status}**」已经 **${Math.floor(card.quiet_hours / 24)} 天**没有更新，超出了这条线路的正常时效。转运中心积压是最常见的原因。\n\n我准备了一条物流跟进，平台会替你盯着；如果到明天还没动静，可以直接在订单页申请售后，原因选「物流太慢」。`)
      return
    }
    const line = refundableLine(target)
    if (!line) {
      await say(run, '这笔订单目前不能申请售后（可能已经有进行中的售后、款项已退完，或者已过售后期）。')
      return
    }
    let card = aftersaleCard(target, line.id)
    await tool(run, 'check_aftersale_eligibility', '检查售后资格', () => {
      card = aftersaleCard(target, line.id)
      return `可申请，最多退 ${yuan(card.max_refund_cents)}`
    })
    publish(run, { type: 'card.presented', message_id: run.message_id, card })
    const type = card.types.includes('return_refund') ? 'return_refund' : 'refund_only'
    const proposal = createProposal(owner, conv.id, {
      kind: 'aftersale',
      title: `申请${type === 'return_refund' ? '退货退款' : '仅退款'}`,
      lines: [{ label: line.title, detail: line.spec_label, image: line.image, amount_cents: card.max_refund_cents }],
      effect: '提交后商家需在 48 小时内处理，超时自动同意',
      rationale: `根据你的描述，原因填写为「质量问题」，退款金额按可退上限 ${yuan(card.max_refund_cents)} 申请。`,
    }, { order_item_id: line.id, type, reason: '质量问题', quantity: line.quantity, amount_cents: card.max_refund_cents, description: text.slice(0, 60) })
    publish(run, { type: 'proposal.created', message_id: run.message_id, proposal })
    await say(run, `「${line.title}」实付 ${yuan(card.paid_cents)}${card.refunded_cents ? `，已退 ${yuan(card.refunded_cents)}` : ''}，**最多还能退 ${yuan(card.max_refund_cents)}**。我把申请准备好了，你确认后由平台提交给商家。`)
    return
  }

  if (/提醒|降价|到货|盯/.test(text)) {
    const target = contextProduct ?? search(text, 1).list[0] ?? onSale()[0]
    const fs = firstAvailable(target)
    const goal = Number(text.match(/(\d{2,5})/)?.[1] ?? Math.round((fs.price_cents * 0.9) / 100)) * 100
    await tool(run, 'get_product', '查看商品价格', () => `当前 ${yuan(fs.price_cents)}`)
    const proposal = createProposal(owner, conv.id, {
      kind: 'automation',
      title: '创建降价提醒',
      lines: [{ label: target.title, detail: `到手价 ≤ ${yuan(goal)} 时通知我`, image: target.image }],
      effect: '由平台在价格或券变化时自动检查，24 小时内最多提醒一次',
      rationale: `你希望在价格合适时再买。当前价格 ${yuan(fs.price_cents)}。`,
    }, { kind: 'price_drop', product_id: target.id, goal })
    publish(run, { type: 'proposal.created', message_id: run.message_id, proposal })
    await say(run, `好的。我准备了一条降价提醒：「${target.title}」到手价低于 **${yuan(goal)}** 时通知你。这条规则由平台盯着价格变化，不需要我反复去查。`)
    return
  }

  if (/下单|结算|帮我买|就买/.test(text) && contextProduct) {
    const fs = firstAvailable(contextProduct)
    await tool(run, 'get_product', '确认规格与库存', () => `${specLabel(fs.spec)} 有货`)
    let payable = 0
    await tool(run, 'quote_price', '试算到手价', () => {
      payable = quote([{ sku_id: fs.id, quantity: 1 }]).price.payable_cents
      return `到手价 ${yuan(payable)}`
    })
    const proposal = createProposal(owner, conv.id, {
      kind: 'checkout',
      title: '去结算 1 件商品',
      lines: [{ label: contextProduct.title, detail: specLabel(fs.spec), image: contextProduct.image, after: '×1', amount_cents: fs.price_cents }],
      effect: `确认后进入结算页，预计到手 ${yuan(payable)}，付款由你在收银台完成`,
      rationale: '你选的是默认规格，已自动用上最优的券。',
    }, { items: [{ sku_id: fs.id, quantity: 1 }] })
    publish(run, { type: 'proposal.created', message_id: run.message_id, proposal })
    await say(run, `「${contextProduct.title}」${specLabel(fs.spec)} 有货，到手价 **${yuan(payable)}**。确认后我会帮你打开结算页，付款由你自己完成。`)
    return
  }

  if (contextProduct && !/推荐|找/.test(text)) {
    await tool(run, 'get_product', '查看商品', () => `${yuan(minPrice(contextProduct))} 起，${contextProduct.rating.toFixed(1)} 分`)
    let card = peerCompare(contextProduct)
    await tool(run, 'compare_products', `对比同类「${contextProduct.kind}」`, () => {
      card = peerCompare(contextProduct)
      return card ? `和 ${card.products.length - 1} 件价位相近的同类对比` : '没有价位相近的同类'
    })
    await tool(run, 'get_reviews', '读取评价', () => `${contextProduct.review_count.toLocaleString('zh-CN')} 条评价，提取共性问题`)
    if (card) publish(run, { type: 'card.presented', message_id: run.message_id, card })
    const insight = productInsight(contextProduct)
    const differs = card ? card.rows.filter((r) => r.different && !['品牌', '店铺', '评分', '评价数', '销量'].includes(r.name)).map((r) => r.name).slice(0, 3) : []
    const pick = card && card.products[card.pick]
    await say(run, `${insight ? `${insight.headline}。` : ''}${differs.length ? `差别主要在**${differs.join('、')}**，表里已标出来。` : ''}\n\n${pick && pick.id !== contextProduct.id ? `如果更看重口碑，「${pick.title}」评分更高（${pick.rating.toFixed(1)}）；` : '这几件里它的评分最高；'}${reviewVoice(contextProduct)}。价格由平台实时核对，下单前会再确认一次。`)
    return
  }

  const { list, hits, budget } = search(text)
  await tool(run, 'search_products', `搜索：${hits.join(' ') || text.slice(0, 12)}${budget ? `，${budget / 100} 元以内` : ''}`, () => `找到 ${list.length} 件匹配商品`)
  if (list.length === 0) {
    await say(run, '没有找到完全符合的商品。可以换个说法，或者放宽一下预算？')
    return
  }
  const shortlist = list.slice(0, 3)
  if (shortlist.length > 1) await tool(run, 'compare_products', `对比 ${shortlist.length} 件商品`, () => '按评分、价格与规格整理')
  await tool(run, 'get_reviews', '读取评价', () => '提取差评中的共性问题')
  const card = shortlist.length > 1 ? compareCard(shortlist, '候选对比') : undefined
  if (card) publish(run, { type: 'card.presented', message_id: run.message_id, card })
  else publish(run, { type: 'products.presented', message_id: run.message_id, products: list.map(toCard) })
  const best = shortlist[card?.pick ?? 0]
  const bestSku = firstAvailable(best)
  const proposal = createProposal(owner, conv.id, {
    kind: 'cart_changes',
    title: '加入购物车 1 件商品',
    lines: [{ label: best.title, detail: specLabel(bestSku.spec), image: best.image, after: '×1', amount_cents: bestSku.price_cents }],
    effect: `购物车将有 ${cart.length + 1} 种商品`,
    rationale: `综合评分最高（${best.rating.toFixed(1)} 分），也符合你提到的条件。`,
  }, { add: [{ sku_id: bestSku.id, quantity: 1 }], claim: [] })
  publish(run, { type: 'proposal.created', message_id: run.message_id, proposal })
  await say(run, `${budget ? `按 ${budget / 100} 元以内筛选，` : ''}我挑了 ${shortlist.length} 件最合适的${card ? '，参数差异都标在对比表里' : ''}。\n\n更推荐「**${best.title}**」：${best.subtitle}。${reviewVoice(best)}。想加入购物车的话，点下面的“确认”就好。`)
}

/** 商家助手脚本：经营分析、批量运营。批量改动只生成预览，批准时由平台按商家接口同样的规则执行。 */
async function merchantScript(run: RunRow, owner: string, conv: ConversationRow, text: string) {
  const shopId = currentShop.get(owner) ?? 's-roamix'
  const mine = products.filter((p) => p.shop_id === shopId && p.status === 'on_sale')

  if (/售后/.test(text) && /时限|超时|到期|先处理/.test(text)) {
    const found = aftersaleDeadlines(shopId)
    await tool(run, 'list_aftersale_deadlines', '查找快到处理时限的售后', () => (found ? `${found.card.total} 个售后 12 小时内到期` : '没有 12 小时内到期的售后'))
    if (!found) {
      await say(run, '目前没有 12 小时内到期的售后，待处理的申请都还有充足时间。')
      return
    }
    publish(run, { type: 'card.presented', message_id: run.message_id, card: found.card })
    const auto = found.card.items.filter((i) => i.on_expire).length
    await say(run, `有 **${found.card.total}** 个售后 12 小时内要处理，清单按到期时间从早到晚排好了。${auto ? `其中 ${auto} 个到期后平台会自动处理（自动同意或自动确认收货），如果你不同意，要在到期前拒绝并写明理由。` : ''}\n\n同意或拒绝需要你在售后详情里确认，我不能代你处理；详情页有每一单的处理建议可以参考。`)
    return
  }

  if (/发货|先发/.test(text)) {
    const found = shipDeadlines(shopId)
    await tool(run, 'list_ship_deadlines', '查找快到发货时限的订单', () => (found ? `${found.card.total} 笔订单 12 小时内到期，${found.overdue} 笔已超时` : '没有 12 小时内到期的订单'))
    if (!found) {
      await say(run, '目前没有 12 小时内到发货时限的订单，待发货订单都还有充足时间。')
      return
    }
    publish(run, { type: 'card.presented', message_id: run.message_id, card: found.card })
    const blocked = found.card.items.filter((i) => i.blocked).length
    await say(run, `有 **${found.card.total}** 笔订单 12 小时内要发货${found.overdue ? `，其中 ${found.overdue} 笔已经超时` : ''}。清单按截止时间从早到晚排好了，建议照这个顺序发。${blocked ? `\n\n其中 ${blocked} 笔买家申请了仅退款，要先处理售后，不能直接发货。` : ''}\n\n发货需要你在订单页填写运单号，我不能代为发货。`)
    return
  }

  if (/滞销|清库存|周转|卖不动/.test(text)) {
    const found = slowMovers(shopId)
    await tool(run, 'list_slow_movers', '按近 30 天销量计算周转天数', () => (found ? `${found.card.total} 件商品周转超过 45 天` : '没有周转超过 45 天的商品'))
    if (!found) {
      await say(run, '按近 30 天的销量，在售商品都能在 45 天内卖完，暂时没有滞销商品。')
      return
    }
    publish(run, { type: 'card.presented', message_id: run.message_id, card: found.card })
    const picks = found.card.items.slice(0, 2).map((i) => product(i.product_id)!)
    await tool(run, 'get_price_guard', '核对价格底线', () => '不低于成本价，不高于近 30 天最低价的限价规则')
    const lines = picks.flatMap((p) => p.skus.filter((s) => s.stock.available > 0).map((s) => ({ p, s, after: Math.round((s.price_cents * 0.9) / 100) * 100 })))
    const proposal = createProposal(owner, conv.id, {
      kind: 'price_changes',
      title: `${picks.length} 件周转慢的商品降价 10%`,
      lines: lines.map(({ p, s, after }) => ({ label: p.title, detail: specLabel(s.spec), image: p.image, before: `¥${(s.price_cents / 100).toFixed(2)}`, after: `¥${(after / 100).toFixed(2)}`, amount_cents: after })),
      effect: '确认后立即生效并记改价日志；进行中的秒杀与已下单订单不受影响',
      rationale: '只调有库存的规格，降价 10% 并取整到元。也可以不改价，改为报名秒杀或发店铺券。',
    }, { shop_id: shopId, items: lines.map(({ s, after }) => ({ sku_id: s.id, price_cents: after, expected: s.price_cents })) })
    publish(run, { type: 'proposal.created', message_id: run.message_id, proposal })
    await say(run, `有 **${found.card.total}** 件商品按近 30 天销量要 45 天以上才能卖完。压货最多的两件我做了一个降价 10% 的改价预览，确认后才生效。\n\n如果不想直接降价，也可以报名下一场秒杀，或者发一张只限这几件商品的店铺券。`)
    return
  }

  if (/补货|库存|售罄|缺货/.test(text)) {
    const found = restock(shopId)
    await tool(run, 'list_low_stock', '按近 30 天销量查找不够卖的规格', () => (found ? `${found.card.total} 个规格需要补货，${found.soldOut} 个已售罄` : '没有需要补货的规格'))
    if (!found) {
      await say(run, '目前在售规格的库存都够卖 7 天以上，也都高于预警线，不需要补货。')
      return
    }
    publish(run, { type: 'card.presented', message_id: run.message_id, card: found.card })
    const plan = found.card.items.slice(0, 5)
    const proposal = createProposal(owner, conv.id, {
      kind: 'inventory_adjustments',
      title: `入库 ${plan.length} 个规格`,
      lines: plan.map((x) => ({ label: `${x.title} · ${x.spec_label}`, image: x.image, before: `可售 ${x.available}`, after: `可售 ${x.available + x.suggested}` })),
      effect: '确认后按「入库」记库存流水，原因写明“助手补货建议”，可在库存页撤回调整',
      rationale: '补货量按近 30 天日均销量补到够卖 30 天（至少为预警线的 2 倍），请按实际到货数修改后再入库。',
    }, { shop_id: shopId, items: plan.map((x) => ({ sku_id: x.sku_id, delta: x.suggested, expected: x.available })) })
    publish(run, { type: 'proposal.created', message_id: run.message_id, proposal })
    await say(run, `有 **${found.card.total}** 个规格需要补货，其中 ${found.soldOut} 个已经售罄。清单按售罄优先、再按每天的销售额排好了。我把最急的 ${plan.length} 个做成了入库预览，确认后平台会记一笔入库流水；如果确认前库存有变化，会提示你重新核对。`)
    return
  }

  if (/改价|调价|降价|涨价|价格/.test(text)) {
    const percent = Number(text.match(/(\d{1,2})\s*%/)?.[1] ?? 10)
    const targets = mine.filter((p) => p.sales < 2000).slice(0, 4)
    await tool(run, 'list_shop_products', '查找动销偏慢的商品', () => `${targets.length} 件商品近 30 天销量低于 2000`)
    await tool(run, 'get_price_guard', '核对价格底线', () => '不低于成本价，不高于近 30 天最低价的限价规则')
    const items = targets.map((p) => ({ p, s: p.skus[0], after: Math.round((p.skus[0].price_cents * (100 - percent)) / 100 / 100) * 100 }))
    const proposal = createProposal(owner, conv.id, {
      kind: 'price_changes',
      title: `${items.length} 个规格降价 ${percent}%`,
      lines: items.map(({ p, s, after }) => ({ label: p.title, detail: specLabel(s.spec), image: p.image, before: `¥${(s.price_cents / 100).toFixed(2)}`, after: `¥${(after / 100).toFixed(2)}`, amount_cents: after })),
      effect: '确认后立即生效并记改价日志；进行中的秒杀与已下单订单不受影响',
      rationale: `你希望用降价带动这几件动销偏慢的商品，降价幅度按你说的 ${percent}% 并取整到元。`,
    }, { shop_id: shopId, items: items.map(({ s, after }) => ({ sku_id: s.id, price_cents: after, expected: s.price_cents })) })
    publish(run, { type: 'proposal.created', message_id: run.message_id, proposal })
    await say(run, `我挑出了 ${items.length} 件近 30 天动销偏慢的商品，按 **${percent}%** 生成了改价建议。确认后由平台核对价格规则再生效。`)
    return
  }

  if (/退款|售后|退货/.test(text)) {
    await tool(run, 'get_shop_metrics', '读取近 14 天退款率', () => '退款率 3.1% → 4.6%')
    await tool(run, 'list_aftersales', '归类售后原因', () => '「质量问题」占 58%，集中在 2 个商品')
    await say(run, '近 14 天店铺退款率从 **3.1%** 升到 **4.6%**。上升主要来自两个商品：\n\n1. **降噪蓝牙耳机**：「左耳断连」被提到 9 次，集中在同一批次。\n2. **粗陶釉面马克杯**：3 单反馈「收到时已破损」，都是中通快递。\n\n建议先给耳机这一批次的买家主动发个说明，并把马克杯的默认快递换成顺丰。')
    return
  }
  if (/补全|属性|文案|卖点/.test(text)) {
    const missing = mine.filter((p) => !p.attributes['重量'])
    await tool(run, 'list_shop_products', '查找属性不完整的商品', () => `${missing.length} 件商品缺少「重量」`)
    if (!missing.length) {
      await say(run, '在售商品的「重量」都已经填写了。')
      return
    }
    const evidence = (p: ProductRow) => `${p.title} ${p.subtitle} ${p.description} ${p.highlights.map((h) => h.detail).join(' ')}`.match(/(?<![承载])(?:仅|重|净重|自重|轻量|全套|单支仅|单支|双足仅)\s*(\d+(?:\.\d+)?)\s*(kg|千克|g|克)(?![A-Za-z0-9])/)
    const found = missing.flatMap((p) => {
      const m = evidence(p)
      return m ? [{ p, value: `${m[1]} ${/^(kg|千克)$/.test(m[2]) ? 'kg' : 'g'}`, quote: m[0] }] : []
    })
    await tool(run, 'extract_attributes', '从标题、卖点与详情中查找重量描述', () => `${found.length} 件有明确描述，${missing.length - found.length} 件没有`)
    const unknown = missing.length - found.length
    if (!found.length) {
      await say(run, `有 **${missing.length} 件**在售商品缺少「重量」，但它们的标题和详情里都没有写重量，我不能替你猜。请在商品编辑页填写实测重量。`)
      return
    }
    const proposal = createProposal(owner, conv.id, {
      kind: 'product_patches',
      title: `补全 ${found.length} 件商品的「重量」`,
      lines: found.map(({ p, value, quote }) => ({ label: p.title, detail: `依据：详情中的「${quote}」`, image: p.image, before: '未填写', after: value })),
      effect: '确认后写入商品属性，不改变审核状态；如果确认前商品被修改，这条建议会失效',
      rationale: '只采用商品自身文字里明确写出的数值，没有依据的商品不做推测。',
    }, { shop_id: shopId, items: found.map(({ p, value }) => ({ product_id: p.id, version: p.version, attributes: { 重量: value } })) })
    publish(run, { type: 'proposal.created', message_id: run.message_id, proposal })
    await say(run, `有 **${missing.length} 件**在售商品缺少「重量」，按重量筛选时搜不到它们。其中 ${found.length} 件的详情里写明了重量，我整理成了补全建议；${unknown ? `另外 ${unknown} 件没有任何依据，需要你填写实测值。` : ''}`)
    return
  }
  await tool(run, 'get_shop_metrics', '读取今日经营数据', () => '支付金额与昨日同比')
  await tool(run, 'get_shop_metrics', '读取近 7 天趋势', () => '订单量 7 日均值 46 单')
  await say(run, '今天到目前为止支付金额比昨天同时段高 **12%**，主要来自「氮化镓快充充电器」，它进了首页的数码推荐位。\n\n需要留意的是，「棉麻衣物收纳箱」有 2 个规格已经售罄，但商品还在推荐流里，点进来的买家买不到。建议补货，或者先把这两个规格下架。')
}

export function startRun(owner: string, role: 'buyer' | 'merchant', conv: ConversationRow, text: string, context?: PageContext) {
  if (!agentState.available) throw new Fail(503, 'DEGRADED', '助手暂时不可用，其他功能不受影响', { feature: 'agent' })
  const active = [...runs.values()].find((r) => r.conversation_id === conv.id && r.status === 'running')
  if (active) throw new Fail(409, 'RUN_IN_PROGRESS', '上一条回复还没结束')
  const userMessage: AgentMessage = { id: nextId('MS'), role: 'user', content: text, created_at: now() }
  const assistant: AgentMessage = { id: nextId('MS'), role: 'assistant', content: '', created_at: now(), tools: [], products: [], cards: [], proposals: [], run_status: 'running' }
  conv.messages.push(userMessage, assistant)
  if (conv.messages.length === 2) conv.title = text.slice(0, 18)
  conv.preview = text
  conv.updated_at = now()
  const run: RunRow = { id: nextId('RN'), conversation_id: conv.id, message_id: assistant.id, status: 'running', events: [], cancel: false, listeners: new Set() }
  runs.set(run.id, run)

  run.listeners.add(() => {
    const event = run.events[run.events.length - 1].event
    if (event.type === 'message.delta') assistant.content += event.delta
    if (event.type === 'tool.started') assistant.tools!.push(event.tool)
    if (event.type === 'tool.finished') assistant.tools = assistant.tools!.map((t) => (t.id === event.tool.id ? event.tool : t))
    if (event.type === 'products.presented') assistant.products = event.products
    if (event.type === 'card.presented') assistant.cards!.push(event.card)
    if (event.type === 'proposal.created') assistant.proposals!.push(event.proposal)
    if (event.type === 'run.finished') assistant.run_status = event.status
  })

  const started = Date.now()
  void (async () => {
    publish(run, { type: 'run.started', run_id: run.id, message_id: assistant.id })
    await pause(300)
    await (role === 'buyer' ? buyerScript(run, owner, conv, text, context) : merchantScript(run, owner, conv, text))
    run.status = run.cancel ? 'cancelled' : 'succeeded'
    publish(run, { type: 'run.finished', message_id: assistant.id, status: run.status, usage: { tokens: 1800 + Math.round(Math.random() * 2400), duration_ms: Date.now() - started } })
  })()
  return { run_id: run.id, message_id: assistant.id, user_message_id: userMessage.id }
}

/** 批准预览：重新校验后由平台执行真实操作；事实变化时置为 stale 并返回差异。 */
export function decideProposal(owner: string, id: string, decision: 'approve' | 'reject', version: number) {
  const row = proposals.get(id)
  if (!row || row.owner !== owner) throw new Fail(404, 'NOT_FOUND', '这条操作不存在')
  if (row.version !== version) throw new Fail(412, 'VERSION_MISMATCH', '内容已更新，请查看最新版本')
  if (row.status !== 'pending') throw new Fail(409, 'CONFLICT', '这条操作已经处理过了', { current_status: row.status })
  if (new Date(row.expires_at).getTime() < Date.now()) {
    row.status = 'expired'
    return row
  }
  if (decision === 'reject') {
    row.status = 'rejected'
    return row
  }
  row.status = 'executing'
  const payload = row.payload as Record<string, unknown>
  if (row.kind === 'cart_changes') {
    const add = payload.add as { sku_id: string; quantity: number }[]
    const claim = payload.claim as string[]
    const diff = [
      ...add.filter((a) => (sku(a.sku_id)?.sku.stock.available ?? 0) < a.quantity).map((c) => `${sku(c.sku_id)!.product.title} 已经没货了`),
      ...claim.filter((id) => !claimable(template(id))).map((id) => `「${template(id).title}」已经领不到了`),
    ]
    if (diff.length) {
      row.status = 'stale'
      row.diff = diff
      return row
    }
    for (const id of claim) claimCoupon(id)
    for (const a of add) {
      const existing = cart.find((c) => c.sku_id === a.sku_id)
      if (existing) existing.quantity += a.quantity
      else cart.push({ sku_id: a.sku_id, quantity: a.quantity, selected: true, price_at_add: sku(a.sku_id)!.sku.price_cents, added_at: now() })
    }
    row.result = { message: add.length ? (claim.length ? `已领 ${claim.length} 张券并加入购物车` : '已加入购物车') : `已领取 ${claim.length} 张券`, link: '/cart' }
  } else if (row.kind === 'checkout') {
    const session = createCheckout(payload.items as { sku_id: string; quantity: number }[], 'agent_proposal')
    row.result = { message: '结算信息已准备好，请在结算页确认并付款', link: `/checkout?session=${session.id}` }
  } else if (row.kind === 'aftersale') {
    const created = createAftersale(payload as Parameters<typeof createAftersale>[0])
    row.result = { message: `售后申请已提交（${created.as_no}）`, link: `/aftersale/${created.as_no}` }
  } else if (row.kind === 'automation' && payload.kind === 'logistics_follow') {
    const o = order(payload.order_no as string)
    automations.unshift({ id: nextId('AU'), owner, kind: 'logistics_follow', title: '物流跟进', rule_label: '有新进展或 72 小时无变化时通知我', target: { label: o.lines[0].title, image: o.lines[0].image }, status: 'active', trigger_count: 0, created_at: now(), history: [] })
    row.result = { message: '物流跟进已开启', link: '/me/automations' }
  } else if (row.kind === 'automation') {
    const target = product(payload.product_id as string)!
    automations.unshift({ id: nextId('AU'), owner, kind: 'price_drop', title: '降价提醒', rule_label: `到手价 ≤ ${yuan(payload.goal as number)}`, target: { label: target.title, image: target.image }, status: 'active', trigger_count: 0, created_at: now(), history: [] })
    row.result = { message: '降价提醒已开启', link: '/me/automations' }
  } else if (row.kind === 'inventory_adjustments' || row.kind === 'price_changes' || row.kind === 'product_patches') {
    const merchantResult = executeMerchantProposal(owner, row.kind, payload)
    if (merchantResult.diff.length) {
      row.status = 'stale'
      row.diff = merchantResult.diff
      return row
    }
    row.result = merchantResult.result
  } else if (row.kind === 'coupon_claims') {
    for (const templateId of payload.template_ids as string[]) claimCoupon(templateId)
    row.result = { message: '优惠券已领取', link: '/me/coupons' }
  }
  row.status = 'executed'
  return row
}

/** 商家批量改动：逐项核对预览时的事实（库存、价格、商品版本），全部一致才执行，否则整体失效。 */
function executeMerchantProposal(owner: string, kind: 'inventory_adjustments' | 'price_changes' | 'product_patches', payload: Record<string, unknown>) {
  const shopId = payload.shop_id as string
  const operator = `${staffAccounts.find((s) => s.id === owner)!.name}（经营助手）`
  const diff: string[] = []
  if (kind === 'inventory_adjustments') {
    const items = payload.items as { sku_id: string; delta: number; expected: number }[]
    for (const item of items) {
      const found = sku(item.sku_id)!
      if (found.product.shop_id !== shopId) diff.push(`${found.product.title} 已不属于当前店铺`)
      else if (found.sku.stock.available !== item.expected) diff.push(`${found.product.title} ${specLabel(found.sku.spec)} 可售库存已从 ${item.expected} 变为 ${found.sku.stock.available}`)
    }
    if (diff.length) return { diff }
    for (const item of items) {
      const found = sku(item.sku_id)!
      found.sku.stock.available += item.delta
      ledger.push({ id: nextId('LG'), sku_id: item.sku_id, time: now(), biz_type: 'adjust', biz_no: nextId('AG'), delta_available: item.delta, delta_reserved: 0, operator, reason: '助手补货建议' })
    }
    return { diff, result: { message: `已入库 ${items.length} 个规格`, link: '/inventory' } }
  }
  if (kind === 'price_changes') {
    const items = payload.items as { sku_id: string; price_cents: number; expected: number }[]
    for (const item of items) {
      const found = sku(item.sku_id)!
      if (found.sku.price_cents !== item.expected) diff.push(`${found.product.title} 当前价格已变为 ¥${(found.sku.price_cents / 100).toFixed(2)}`)
    }
    if (diff.length) return { diff }
    for (const item of items) {
      const found = sku(item.sku_id)!
      priceLogs.push({ sku_id: item.sku_id, before: found.sku.price_cents, after: item.price_cents, time: now(), operator })
      found.sku.price_cents = item.price_cents
      found.product.updated_at = now()
      found.product.version += 1
    }
    return { diff, result: { message: `已更新 ${items.length} 个规格的价格`, link: '/products' } }
  }
  const items = payload.items as { product_id: string; version: number; attributes: Record<string, string> }[]
  for (const item of items) {
    const found = product(item.product_id)!
    if (found.version !== item.version) diff.push(`${found.title} 在预览生成后被修改过`)
  }
  if (diff.length) return { diff }
  for (const item of items) {
    const found = product(item.product_id)!
    Object.assign(found.attributes, item.attributes)
    found.updated_at = now()
    found.version += 1
  }
  return { diff, result: { message: `已补全 ${items.length} 件商品的属性`, link: '/products' } }
}

const ago = (ms: number) => new Date(Date.now() - ms).toISOString()
automations.push(
  { id: 'au-1', owner: 'u-1001', kind: 'price_drop', title: '降价提醒', rule_label: '到手价 ≤ ¥600.00', target: { label: '降噪蓝牙耳机', image: 'headphones' }, status: 'active', trigger_count: 1, last_triggered_at: ago(3600_000), created_at: ago(6 * 86400_000), history: [{ time: ago(3600_000), result: '到手价降至 ¥579.00，已通知' }] },
  { id: 'au-2', owner: 'u-1001', kind: 'restock', title: '到货提醒', rule_label: '有货时通知', target: { label: '棉麻衣物收纳箱 · 10L', image: 'storage-box' }, status: 'active', trigger_count: 0, created_at: ago(2 * 86400_000), history: [] },
  { id: 'au-3', owner: 'u-1001', kind: 'logistics_follow', title: '物流跟进', rule_label: '48 小时无更新时告诉我原因', target: { label: '20寸登机行李箱 铝框款', image: 'suitcase' }, status: 'paused', trigger_count: 0, created_at: ago(3 * 86400_000), history: [] },
  { id: 'au-m1', owner: 'm-roamix-owner', kind: 'stock_low', title: '库存预警', rule_label: '任一规格可售 < 10 件', status: 'active', trigger_count: 4, last_triggered_at: ago(7200_000), created_at: ago(30 * 86400_000), history: [{ time: ago(7200_000), result: '棉麻衣物收纳箱 · 20L 剩 7 件，已提醒' }] },
  { id: 'au-m2', owner: 'm-roamix-owner', kind: 'bad_review', title: '差评提醒', rule_label: '评分 ≤ 2 星时提醒并起草回复', status: 'active', trigger_count: 2, created_at: ago(20 * 86400_000), history: [] },
)

const seedConv = createConversation('u-1001', 'buyer', '出差用的降噪耳机')
seedConv.messages.push(
  { id: 'seed-u', role: 'user', content: '下个月要飞好几趟长途，想买个 600 以内的降噪耳机', created_at: ago(2 * 86400_000) },
  { id: 'seed-a', role: 'assistant', content: '我看了 600 元以内评分最高的几款，最推荐 **Roamix 降噪蓝牙耳机** 的「主动降噪 35dB」版本：续航 40 小时，适合长途飞行。你可以先设个降价提醒，等价格更合适时再买。', created_at: ago(2 * 86400_000), tools: [{ id: 't1', tool: 'search_products', label: '搜索：耳机 降噪，600 元以内', status: 'succeeded', summary: '找到 4 件匹配商品', duration_ms: 612 }], products: [toCard(product('R06')!), toCard(product('P1023')!)], proposals: [], run_status: 'succeeded' },
)
seedConv.preview = '下个月要飞好几趟长途，想买个 600 以内的降噪耳机'
seedConv.updated_at = ago(2 * 86400_000)
createConversation('m-roamix-owner', 'merchant', '退款率变化')
