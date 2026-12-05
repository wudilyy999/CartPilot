import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { formatCents, formatTime } from '@cartpilot/api-client'
import { Note, Price, ProductImage, Skeleton } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { Check, MapPin, Truck } from 'lucide-react'
import { AssistantInsight } from '../components/AssistantInsight'
import { Loadable } from '../components/Loadable'
import { LogisticsFollow } from '../components/LogisticsFollow'
import { OrderActions } from '../components/OrderActions'
import { Countdown, PageHeader } from '../components/Page'
import { client } from '../lib/api'
import { requireLogin } from '../lib/guard'
import { ORDER_STATUS } from '../lib/labels'
import type { OrderView } from '../lib/types'

export const Route = createFileRoute('/orders/$orderNo')({ beforeLoad: requireLogin, component: OrderPage })

const LOGISTICS_STATUS: Record<string, string> = { exception: '运输异常', in_transit: '运输中', delivered: '已签收' }

const STEPS = [
  { status: 'pending_payment', label: '已下单' },
  { status: 'paid', label: '已付款' },
  { status: 'shipped', label: '已发货' },
  { status: 'completed', label: '已完成' },
] as const

function OrderPage() {
  const { orderNo } = Route.useParams()
  const query = useQuery({ queryKey: ['order', orderNo], queryFn: () => client.request<OrderView>(`/orders/${orderNo}`) })
  return (
    <div className="b-wrap b-wrap--narrow">
      <Loadable
        query={query}
        errorTitle="订单没能加载出来"
        skeleton={
          <>
            <PageHeader title="订单详情" back={{ to: '/orders', label: '我的订单' }} />
            <div className="b-order-detail">
              <Skeleton height={140} radius={24} />
              <Skeleton height={240} radius={24} />
              <Skeleton height={200} radius={24} />
            </div>
          </>
        }
      >
        {(order) => <OrderBody order={order} />}
      </Loadable>
    </div>
  )
}

function OrderBody({ order }: { order: OrderView }) {
  const reached = (status: string) => order.timeline.find((t) => t.status === status)
  return (
    <>
      <PageHeader
        title={ORDER_STATUS[order.status]}
        back={{ to: '/orders', label: '我的订单' }}
        subtitle={
          order.status === 'pending_payment' && order.pay_deadline ? (
            <>
              剩余 <Countdown to={order.pay_deadline} /> 自动关闭
            </>
          ) : order.status === 'shipped' && order.auto_confirm_at ? (
            <>将在 {formatTime(order.auto_confirm_at)} 自动确认收货</>
          ) : order.status === 'closed' ? (
            order.close_reason
          ) : undefined
        }
      />
      <div className="b-order-detail">
        {order.status !== 'closed' && (
          <ol className="b-progress" aria-label="订单进度">
            {STEPS.map((step) => {
              const at = reached(step.status)
              return (
                <li key={step.status} className={clsx(at && 'is-done', order.status === step.status && 'is-current')}>
                  <span className="b-progress__dot">{at && <Check aria-hidden />}</span>
                  <strong>{step.label}</strong>
                  {at && <span className="b-muted b-small vc-num">{formatTime(at.time)}</span>}
                </li>
              )
            })}
          </ol>
        )}

        <AssistantInsight target={{ page: 'order', order_no: order.order_no }} />

        {order.status === 'pending_payment' && order.trade_order_count > 1 && (
          <Note>
            这笔订单与另外 {order.trade_order_count - 1} 个店铺的订单一起下单，需合并付款，共 {formatCents(order.trade_pay_cents)}。
          </Note>
        )}

        <section className="b-card b-co-section" id="tracking" aria-labelledby="track-title">
          <div className="b-co-section__head">
            <h2 id="track-title" className="b-co-section__title">
              <Truck aria-hidden /> 物流
            </h2>
          </div>
          {order.shipment ? (
            <>
              <p className="b-muted b-small vc-num">
                {order.shipment.carrier} · 运单号 {order.shipment.waybill_no}
              </p>
              <ol className="b-track">
                {[...order.shipment.events].sort((a, b) => Date.parse(b.time) - Date.parse(a.time)).map((e, i) => (
                  <li key={`${e.time}-${i}`} className={clsx(i === 0 && 'is-latest')}>
                    <strong>{LOGISTICS_STATUS[e.status] ?? e.status}</strong>
                    <span>{e.description}</span>
                    <span className="b-muted b-small vc-num">{formatTime(e.time)}</span>
                  </li>
                ))}
              </ol>
              <LogisticsFollow order={order} />
            </>
          ) : (
            <p className="b-muted">{order.status === 'paid' ? '商家正在备货，发货后这里会显示物流轨迹。' : order.status === 'pending_payment' ? '付款后商家才会发货。' : '没有物流信息。'}</p>
          )}
        </section>

        <section className="b-card b-co-section" aria-labelledby="addr-title">
          <h2 id="addr-title" className="b-co-section__title">
            <MapPin aria-hidden /> 收货信息
          </h2>
          <p>
            <strong>{order.address.receiver}</strong> <span className="b-muted vc-num">{order.address.phone_masked}</span>
          </p>
          <p className="b-muted">
            {order.address.region} {order.address.detail}
          </p>
        </section>

        <section className="b-card b-co-section" aria-labelledby="items-title">
          <h2 id="items-title" className="b-co-section__title">
            <Link to="/shop/$shopId" params={{ shopId: order.shop.id }}>
              {order.shop.name}
            </Link>
          </h2>
          <ul className="b-co-lines">
            {order.lines.map((line) => (
              <li key={line.id} className="b-line b-line--order">
                <Link to="/p/$spuId" params={{ spuId: line.product_id }}>
                  <ProductImage image={line.image} alt={line.title} className="b-line__media" />
                </Link>
                <div className="b-line__body">
                  <Link to="/p/$spuId" params={{ spuId: line.product_id }} className="b-line__title">
                    {line.title}
                  </Link>
                  <span className="b-line__spec">{line.spec_label}</span>
                  <span className="b-line__links">
                    {line.aftersale_no && (
                      <Link to="/aftersale/$asNo" params={{ asNo: line.aftersale_no }} className="vc-link b-small">
                        查看售后
                      </Link>
                    )}
                    {line.refundable && (
                      <Link to="/aftersale/apply" search={{ item: line.id }} className="vc-link b-small">
                        申请售后
                      </Link>
                    )}
                    {order.actions.includes('review') && !line.reviewed && (
                      <Link to="/review/new" search={{ item: line.id }} className="vc-link b-small">
                        评价
                      </Link>
                    )}
                  </span>
                </div>
                <div className="b-line__side">
                  <Price cents={line.price_cents} />
                  <span className="b-line__qty vc-num">× {line.quantity}</span>
                </div>
              </li>
            ))}
          </ul>
          <dl className="b-breakdown">
            <div>
              <dt>商品金额</dt>
              <dd>{formatCents(order.price.items_cents)}</dd>
            </div>
            {order.price.shop_discount_cents > 0 && (
              <div className="is-discount">
                <dt>店铺优惠</dt>
                <dd>-{formatCents(order.price.shop_discount_cents)}</dd>
              </div>
            )}
            {order.price.platform_discount_cents > 0 && (
              <div className="is-discount">
                <dt>平台优惠</dt>
                <dd>-{formatCents(order.price.platform_discount_cents)}</dd>
              </div>
            )}
            <div>
              <dt>运费</dt>
              <dd>{order.price.shipping_cents ? formatCents(order.price.shipping_cents) : '包邮'}</dd>
            </div>
            <div className="is-total">
              <dt>{order.status === 'pending_payment' || order.status === 'closed' ? '应付' : '实付'}</dt>
              <dd>
                <Price cents={order.price.payable_cents} />
              </dd>
            </div>
          </dl>
          {order.discounts.length > 0 && (
            <details className="b-details">
              <summary>优惠分摊到每件商品</summary>
              <dl className="b-breakdown">
                {order.discounts.map((d) => (
                  <div key={d.label} className="is-discount">
                    <dt>{d.label}</dt>
                    <dd>-{formatCents(d.amount_cents)}</dd>
                  </div>
                ))}
              </dl>
            </details>
          )}
        </section>

        <section className="b-card b-co-section" aria-labelledby="info-title">
          <h2 id="info-title" className="b-co-section__title">
            订单信息
          </h2>
          <dl className="b-attrs">
            <div>
              <dt>订单号</dt>
              <dd className="vc-num">{order.order_no}</dd>
            </div>
            <div>
              <dt>下单时间</dt>
              <dd className="vc-num">{formatTime(order.created_at)}</dd>
            </div>
            {order.paid_at && (
              <div>
                <dt>付款时间</dt>
                <dd className="vc-num">{formatTime(order.paid_at)}</dd>
              </div>
            )}
            {order.closed_at && (
              <div>
                <dt>关闭时间</dt>
                <dd className="vc-num">{formatTime(order.closed_at)}</dd>
              </div>
            )}
            {order.remark && (
              <div>
                <dt>留言</dt>
                <dd>{order.remark}</dd>
              </div>
            )}
            {order.aftersale !== 'none' && (
              <div>
                <dt>售后</dt>
                <dd>{order.aftersale === 'in_progress' ? '售后处理中' : order.aftersale === 'refunded' ? '已全部退款' : '部分退款'}</dd>
              </div>
            )}
          </dl>
        </section>

        <div className="b-order-detail__actions">
          <OrderActions order={order} />
        </div>
      </div>
    </>
  )
}
