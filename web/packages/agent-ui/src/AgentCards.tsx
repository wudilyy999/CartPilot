import { formatCents, formatDate, formatTime, relativeTime } from '@cartpilot/api-client'
import type { AftersaleDeadlineCardData, AftersaleQuoteCardData, AgentCard as AgentCardData, AgentInsight, CompareCardData, ProductCard, RestockCardData, SavingsCardData, SavingsStep, ShipDeadlineCardData, SlowMoversCardData, TrackingCardData } from '@cartpilot/contracts'
import { Price, ProductImage } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { ArrowRight, ChevronDown, ShieldCheck, Sparkles } from 'lucide-react'
import { useEffect, useState, type ReactNode } from 'react'

const AFTERSALE_TYPE = { refund_only: '仅退款', return_refund: '退货退款' } as const

/** 信任标记：数据来源与平台核对时间，每 30 秒刷新一次相对时间。 */
export function Verified({ source, at }: { source: string; at: string }) {
  const [, tick] = useState(0)
  useEffect(() => {
    const timer = setInterval(() => tick((n) => n + 1), 30_000)
    return () => clearInterval(timer)
  }, [])
  return (
    <p className="vc-ag-verified">
      <ShieldCheck aria-hidden />
      <span>{source}</span>
      <span aria-hidden>·</span>
      <time dateTime={at} className="vc-num">
        {relativeTime(at)}核对
      </time>
    </p>
  )
}

function Frame({ card, children, className }: { card: AgentCardData; children: ReactNode; className?: string }) {
  return (
    <section className={clsx('vc-ag-card', className)} aria-label={card.title}>
      <header className="vc-ag-card__head">
        <h4>{card.title}</h4>
        <Verified source={card.source} at={card.verified_at} />
      </header>
      {children}
    </section>
  )
}

/** 对比表：首列固定，推荐列高亮；默认只看最多 6 项关键差异，长文本折成 3 行。 */
export function CompareCard({ card, onOpenProduct }: { card: CompareCardData; onOpenProduct?: (product: ProductCard) => void }) {
  const [all, setAll] = useState(false)
  const key = card.rows.filter((r) => r.different && !['店铺', '销量', '评价数'].includes(r.name)).slice(0, 6)
  const rows = all ? card.rows : key
  return (
    <Frame card={card} className="is-compare">
      <div className="vc-ag-compare" style={{ '--cols': card.products.length } as React.CSSProperties}>
        <table>
          <thead>
            <tr>
              <th scope="col" className="vc-ag-compare__corner">
                <span className="vc-visually-hidden">参数</span>
              </th>
              {card.products.map((p, i) => (
                <th key={p.id} scope="col" className={clsx(i === card.pick && 'is-pick')}>
                  <button type="button" className="vc-ag-compare__product" onClick={() => onOpenProduct?.(p)}>
                    <ProductImage image={p.image} alt="" className="vc-ag-compare__media" />
                    <span className="vc-ag-compare__title">{p.title}</span>
                  </button>
                  <Price cents={p.price_cents} from />
                  {i === card.pick && <span className="vc-ag-compare__badge">口碑最好</span>}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={row.name} className={clsx(row.different && 'is-diff')}>
                <th scope="row">{row.name}</th>
                {row.values.map((v, i) => (
                  <td key={card.products[i].id} className={clsx(i === card.pick && 'is-pick')}>
                    {v === null ? <span className="vc-ag-muted">—</span> : <span className="vc-ag-compare__value" title={v}>{v}</span>}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <footer className="vc-ag-card__foot">
        <p>{card.pick_reason}</p>
        <button type="button" className="vc-ag-card__toggle" aria-pressed={all} onClick={() => setAll(!all)}>
          {all ? '只看关键差异' : `显示全部 ${card.rows.length} 项`}
        </button>
      </footer>
    </Frame>
  )
}

const saved = (p: SavingsCardData['before']) => p.shop_discount_cents + p.platform_discount_cents

/**
 * 凑单明细：现在 → 方案后的金额对比，逐步列出每张券、每件凑单品带来的优惠。
 * stepAction 由页面提供（页面上可一键领券、加购）；对话里由改动预览统一确认。
 */
export function SavingsCard({ card, stepAction }: { card: SavingsCardData; stepAction?: (step: SavingsStep) => ReactNode }) {
  const extraItems = card.after.items_cents - card.before.items_cents
  const extraSaved = saved(card.after) - saved(card.before)
  return (
    <Frame card={card} className="is-savings">
      <div className="vc-ag-savings__figures">
        <div>
          <span>现在应付</span>
          <strong className="vc-num">{formatCents(card.before.payable_cents)}</strong>
        </div>
        <div>
          <span>{extraItems > 0 ? `多买 ${formatCents(extraItems)}` : '不用多买'}</span>
          <strong className="vc-num is-gain">多省 {formatCents(extraSaved)}</strong>
        </div>
        <div>
          <span>方案后应付</span>
          <strong className="vc-num">{formatCents(card.after.payable_cents)}</strong>
        </div>
      </div>
      <ol className="vc-ag-steps">
        {card.steps.map((step) => (
          <li key={step.kind === 'claim' ? step.template_id : step.sku_id} className={`is-${step.kind}`}>
            {step.kind === 'add' ? <ProductImage image={step.image} alt="" className="vc-ag-steps__thumb" /> : <span className="vc-ag-steps__ticket" aria-hidden>券</span>}
            <span className="vc-ag-steps__body">
              <span className="vc-ag-steps__label">{step.kind === 'add' ? `加购「${step.label}」` : step.label}</span>
              <span className="vc-ag-steps__detail">
                {step.detail}
                {step.kind === 'add' && <span className="vc-num"> · {formatCents(step.price_cents)}</span>}
              </span>
            </span>
            <span className={clsx('vc-ag-steps__gain vc-num', step.gain_cents === 0 && 'is-zero')}>{step.gain_cents > 0 ? `省 ${formatCents(step.gain_cents)}` : '凑单后可用'}</span>
            {stepAction?.(step)}
          </li>
        ))}
      </ol>
      <dl className="vc-ag-savings__table">
        <div>
          <dt>商品金额</dt>
          <dd className="vc-num">
            {formatCents(card.before.items_cents)} → {formatCents(card.after.items_cents)}
          </dd>
        </div>
        <div>
          <dt>优惠合计</dt>
          <dd className="vc-num is-gain">
            -{formatCents(saved(card.before))} → -{formatCents(saved(card.after))}
          </dd>
        </div>
        <div>
          <dt>运费</dt>
          <dd className="vc-num">{card.after.shipping_cents ? formatCents(card.after.shipping_cents) : '包邮'}</dd>
        </div>
      </dl>
    </Frame>
  )
}

/** 物流时间线：最新一条在最上；超过 48 小时未更新时标出停滞时长。 */
export function TrackingCard({ card }: { card: TrackingCardData }) {
  const [all, setAll] = useState(false)
  const stalled = card.quiet_hours >= 48
  const events = all ? card.events : card.events.slice(0, 3)
  return (
    <Frame card={card} className="is-tracking">
      <div className="vc-ag-track__status">
        <strong>{card.status}</strong>
        <span className={clsx('vc-num', stalled && 'is-stalled')}>{stalled ? `已 ${Math.floor(card.quiet_hours / 24)} 天无更新` : card.events.length ? `${card.quiet_hours < 1 ? '1 小时内' : `${card.quiet_hours} 小时前`}更新` : `付款后 ${card.quiet_hours} 小时`}</span>
      </div>
      {card.carrier && (
        <p className="vc-ag-card__meta vc-num">
          {card.carrier} · {card.waybill_no}
        </p>
      )}
      {events.length > 0 ? (
        <ol className="vc-ag-track">
          {events.map((e, i) => (
            <li key={`${e.time}-${i}`} className={clsx(i === 0 && 'is-latest', i === 0 && stalled && 'is-stalled')}>
              <span className="vc-ag-track__desc">{e.description}</span>
              <time className="vc-num" dateTime={e.time}>
                {formatTime(e.time)}
              </time>
            </li>
          ))}
        </ol>
      ) : (
        <p className="vc-ag-card__meta">商家还没发货，平台要求付款后 48 小时内发出。</p>
      )}
      {card.events.length > 3 && (
        <button type="button" className="vc-ag-card__toggle" onClick={() => setAll(!all)}>
          {all ? '收起' : `查看全部 ${card.events.length} 条`}
        </button>
      )}
    </Frame>
  )
}

/** 可退金额：实付、已退、最多可退，以及可选的售后方式与截止日期。 */
export function AftersaleQuoteCard({ card }: { card: AftersaleQuoteCardData }) {
  return (
    <Frame card={card} className="is-aftersale">
      <div className="vc-ag-refund__item">
        <ProductImage image={card.item.image} alt="" className="vc-ag-steps__thumb" />
        <span className="vc-ag-steps__body">
          <span className="vc-ag-steps__label">{card.item.title}</span>
          <span className="vc-ag-steps__detail vc-num">
            {card.item.spec_label} · ×{card.item.quantity}
          </span>
        </span>
      </div>
      <div className="vc-ag-refund__amount">
        <span>最多可退</span>
        <Price cents={card.max_refund_cents} />
      </div>
      <dl className="vc-ag-savings__table">
        <div>
          <dt>实付</dt>
          <dd className="vc-num">{formatCents(card.paid_cents)}</dd>
        </div>
        <div>
          <dt>已退</dt>
          <dd className="vc-num">{card.refunded_cents ? formatCents(card.refunded_cents) : '—'}</dd>
        </div>
        <div>
          <dt>可选方式</dt>
          <dd>{card.types.map((t) => AFTERSALE_TYPE[t]).join('、')}</dd>
        </div>
        <div>
          <dt>售后截止</dt>
          <dd className="vc-num">{formatDate(card.deadline)}</dd>
        </div>
      </dl>
    </Frame>
  )
}

/** 商家清单卡片的一行：缩略图、标题与说明、右侧数字；整行点开对应的处理页面。 */
function ListRow({ image, title, detail, figure, note, warn, link, onOpenLink }: { image: string; title: string; detail: ReactNode; figure: ReactNode; note?: ReactNode; warn?: boolean; link: string; onOpenLink?: (link: string) => void }) {
  return (
    <li>
      <button type="button" className={clsx('vc-ag-list__row', warn && 'is-warn')} onClick={() => onOpenLink?.(link)}>
        <ProductImage image={image} alt="" className="vc-ag-steps__thumb" />
        <span className="vc-ag-steps__body">
          <span className="vc-ag-steps__label">{title}</span>
          <span className="vc-ag-steps__detail">{detail}</span>
        </span>
        <span className="vc-ag-list__figure">
          <strong className="vc-num">{figure}</strong>
          {note && <span className="vc-num">{note}</span>}
        </span>
      </button>
    </li>
  )
}

function ListFoot({ shown, total, unit }: { shown: number; total: number; unit: string }) {
  if (total <= shown) return null
  return (
    <p className="vc-ag-card__meta">
      共 {total} {unit}，这里列出最急的 {shown} {unit}
    </p>
  )
}

/** 补货清单：售罄的在前，其余按每天的销售额排序；建议量按近 30 天日均销量补到够卖 30 天。 */
export function RestockCard({ card, onOpenLink }: { card: RestockCardData; onOpenLink?: (link: string) => void }) {
  return (
    <Frame card={card} className="is-list">
      <ol className="vc-ag-list">
        {card.items.map((item) => (
          <ListRow
            key={item.sku_id}
            image={item.image}
            title={item.title}
            detail={
              <>
                {item.spec_label} · <span className="vc-num">日销 {item.daily_sales}</span>
              </>
            }
            figure={item.available === 0 ? '已售罄' : `可售 ${item.available}`}
            note={`建议补 ${item.suggested}`}
            warn={item.available === 0}
            link={item.link}
            onOpenLink={onOpenLink}
          />
        ))}
      </ol>
      <ListFoot shown={card.items.length} total={card.total} unit="个规格" />
    </Frame>
  )
}

/** 周转慢的商品：按压着的库存货值排序，周转天数 = 可售库存 ÷ 近 30 天日均销量。 */
export function SlowMoversCard({ card, onOpenLink }: { card: SlowMoversCardData; onOpenLink?: (link: string) => void }) {
  return (
    <Frame card={card} className="is-list">
      <ol className="vc-ag-list">
        {card.items.map((item) => (
          <ListRow
            key={item.product_id}
            image={item.image}
            title={item.title}
            detail={
              <span className="vc-num">
                可售 {item.available} · 近 30 天卖 {item.sales_30d}
              </span>
            }
            figure={item.cover_days === null ? '30 天未卖出' : `${item.cover_days} 天卖完`}
            note={`货值 ${formatCents(item.stock_value_cents, { compact: true })}`}
            link={item.link}
            onOpenLink={onOpenLink}
          />
        ))}
      </ol>
      <ListFoot shown={card.items.length} total={card.total} unit="件商品" />
    </Frame>
  )
}

function timeLeft(deadline: string) {
  const hours = (new Date(deadline).getTime() - Date.now()) / 3600_000
  if (hours <= 0) return hours > -1 ? '已超时不到 1 小时' : `已超时 ${Math.floor(-hours)} 小时`
  return hours < 1 ? '不到 1 小时' : `还剩 ${Math.floor(hours)} 小时`
}

/** 快到发货时限的订单：截止早的在前；买家申请仅退款的订单标出原因，不能直接发货。 */
export function ShipDeadlineCard({ card, onOpenLink }: { card: ShipDeadlineCardData; onOpenLink?: (link: string) => void }) {
  return (
    <Frame card={card} className="is-list">
      <ol className="vc-ag-list">
        {card.items.map((item) => (
          <ListRow
            key={item.order_no}
            image={item.image}
            title={item.summary}
            detail={item.blocked ? <span className="vc-ag-list__blocked">{item.blocked}</span> : <span className="vc-num">{item.order_no} · 共 {item.quantity} 件</span>}
            figure={timeLeft(item.deadline)}
            note={`${formatTime(item.deadline)} 前发货`}
            warn={new Date(item.deadline).getTime() < Date.now()}
            link={item.link}
            onOpenLink={onOpenLink}
          />
        ))}
      </ol>
      <ListFoot shown={card.items.length} total={card.total} unit="笔订单" />
    </Frame>
  )
}

/** 快到处理时限的售后：到期早的在前；标出到期后平台的自动处理，提醒商家不同意时要在到期前拒绝。 */
export function AftersaleDeadlineCard({ card, onOpenLink }: { card: AftersaleDeadlineCardData; onOpenLink?: (link: string) => void }) {
  return (
    <Frame card={card} className="is-list">
      <ol className="vc-ag-list">
        {card.items.map((item) => (
          <ListRow
            key={item.as_no}
            image={item.image}
            title={item.title}
            detail={
              <>
                {item.stage === 'returned' ? '买家已寄回，待确认收货' : `${AFTERSALE_TYPE[item.type]} · ${item.reason}`} · <span className="vc-num">{formatCents(item.amount_cents)}</span>
              </>
            }
            figure={timeLeft(item.deadline)}
            note={item.on_expire ?? `${formatTime(item.deadline)} 前处理`}
            warn={new Date(item.deadline).getTime() < Date.now()}
            link={item.link}
            onOpenLink={onOpenLink}
          />
        ))}
      </ol>
      <ListFoot shown={card.items.length} total={card.total} unit="个售后" />
    </Frame>
  )
}

export function AgentCard({ card, onOpenProduct, onOpenLink, stepAction }: { card: AgentCardData; onOpenProduct?: (product: ProductCard) => void; onOpenLink?: (link: string) => void; stepAction?: (step: SavingsStep) => ReactNode }) {
  switch (card.kind) {
    case 'compare':
      return <CompareCard card={card} onOpenProduct={onOpenProduct} />
    case 'savings':
      return <SavingsCard card={card} stepAction={stepAction} />
    case 'tracking':
      return <TrackingCard card={card} />
    case 'aftersale_quote':
      return <AftersaleQuoteCard card={card} />
    case 'restock':
      return <RestockCard card={card} onOpenLink={onOpenLink} />
    case 'slow_movers':
      return <SlowMoversCard card={card} onOpenLink={onOpenLink} />
    case 'ship_deadline':
      return <ShipDeadlineCard card={card} onOpenLink={onOpenLink} />
    case 'aftersale_deadline':
      return <AftersaleDeadlineCard card={card} onOpenLink={onOpenLink} />
  }
}

const TOGGLE: Record<AgentCardData['kind'], string> = { compare: '查看对比', savings: '查看凑单明细', tracking: '查看物流', aftersale_quote: '查看明细', restock: '查看补货清单', slow_movers: '查看商品', ship_deadline: '查看订单', aftersale_deadline: '查看售后' }

/**
 * 页面内的助手提示（买家 B-AG-12、商家 M-AG-07）：一句结论、来源与核对时间，可展开卡片；
 * 追问才会带着页面上下文启动一次对话，link 直接去处理页面。数据由平台规则计算，不经过模型。
 */
export function InsightStrip({ insight, defaultOpen = false, onAsk, onOpenLink, onOpenProduct, stepAction }: { insight: AgentInsight; defaultOpen?: boolean; onAsk: (prompt: string) => void; onOpenLink?: (link: string) => void; onOpenProduct?: (product: ProductCard) => void; stepAction?: (step: SavingsStep) => ReactNode }) {
  const [open, setOpen] = useState(defaultOpen)
  return (
    <section className={clsx('vc-ag-insight', `is-${insight.tone}`)} aria-label="助手提示">
      <div className="vc-ag-insight__head">
        <span className="vc-ag-insight__icon" aria-hidden>
          <Sparkles />
        </span>
        <div className="vc-ag-insight__text">
          <p className="vc-ag-insight__headline">{insight.headline}</p>
          <p className="vc-ag-insight__detail">{insight.detail}</p>
          <Verified source={insight.sources.join(' · ')} at={insight.verified_at} />
        </div>
      </div>
      <div className="vc-ag-insight__actions">
        {insight.card && (
          <button type="button" className="vc-ag-insight__toggle" aria-expanded={open} onClick={() => setOpen(!open)}>
            {open ? '收起' : TOGGLE[insight.card.kind]}
            <ChevronDown aria-hidden />
          </button>
        )}
        <button type="button" className="vc-ag-insight__ask" onClick={() => onAsk(insight.ask.prompt)}>
          <Sparkles aria-hidden /> {insight.ask.label}
        </button>
        {insight.link && (
          <button type="button" className="vc-ag-insight__go" onClick={() => onOpenLink?.(insight.link!.to)}>
            {insight.link.label} <ArrowRight aria-hidden />
          </button>
        )}
      </div>
      {insight.card && open && (
        <div className="vc-ag-insight__card">
          <AgentCard card={insight.card} onOpenProduct={onOpenProduct} onOpenLink={onOpenLink} stepAction={stepAction} />
        </div>
      )}
    </section>
  )
}
