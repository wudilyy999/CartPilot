import { useInfiniteQuery } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import { formatTime } from '@cartpilot/api-client'
import { Button, EmptyState, ErrorState, Price, ProductImage, Skeleton } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { Package } from 'lucide-react'
import { OrderActions } from '../components/OrderActions'
import { Countdown, PageHeader, Tabs } from '../components/Page'
import { client } from '../lib/api'
import { requireLogin } from '../lib/guard'
import { ORDER_STATUS } from '../lib/labels'
import type { OrderEntry } from '../lib/types'
import type { CursorPage } from '@cartpilot/contracts'

const TABS = [
  { value: 'all', label: '全部' },
  { value: 'pending_payment', label: '待付款' },
  { value: 'paid', label: '待发货' },
  { value: 'shipped', label: '待收货' },
  { value: 'to_review', label: '待评价' },
  { value: 'aftersale', label: '售后' },
] as const

type Status = (typeof TABS)[number]['value']

export const Route = createFileRoute('/orders/')({
  validateSearch: (search: Record<string, unknown>): { status?: Status } => ({ status: TABS.some((t) => t.value === search.status && t.value !== 'all') ? (search.status as Status) : undefined }),
  beforeLoad: requireLogin,
  component: OrdersPage,
})

const AFTERSALE_BADGE = { none: '', in_progress: '售后中', refunded: '已退款', partially_refunded: '部分退款' }

function OrdersPage() {
  const { status = 'all' } = Route.useSearch()
  const navigate = useNavigate({ from: '/orders/' })
  const query = useInfiniteQuery({
    queryKey: ['orders', status],
    queryFn: ({ pageParam }) => client.request<CursorPage<OrderEntry>>('/orders', { query: { status, cursor: pageParam } }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.has_more ? last.next_cursor : undefined),
  })
  const entries = query.data?.pages.flatMap((p) => p.items) ?? []
  return (
    <div className="b-wrap b-wrap--narrow">
      <PageHeader title="我的订单" actions={<Link to="/aftersale" className="b-more">退款/售后</Link>} />
      <Tabs label="订单状态" value={status} items={[...TABS]} onChange={(next) => void navigate({ search: next === 'all' ? {} : { status: next } })} />
      <div className="b-orders">
        {query.isPending ? (
          Array.from({ length: 3 }, (_, i) => <Skeleton key={i} height={210} radius={24} />)
        ) : query.isError && !query.data ? (
          <ErrorState error={query.error} title="订单没能加载出来" onRetry={() => void query.refetch()} />
        ) : entries.length === 0 ? (
          <EmptyState
            icon={<Package className="vc-state__icon" aria-hidden />}
            title={status === 'all' ? '还没有订单' : `没有${TABS.find((t) => t.value === status)!.label}的订单`}
            body={status === 'all' ? '下单后，订单的每一步进展都会在这里。' : '换个状态看看。'}
            action={
              status === 'all' ? (
                <Link to="/" className="vc-btn vc-btn--primary">去逛逛</Link>
              ) : (
                <Link to="/orders" className="vc-btn vc-btn--secondary">查看全部订单</Link>
              )
            }
          />
        ) : (
          entries.map((entry) => <OrderCard key={entry.key} entry={entry} />)
        )}
        {query.hasNextPage && (
          <div className="b-load-more">
            <Button variant="secondary" loading={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>
              加载更多
            </Button>
          </div>
        )}
        {query.isFetchNextPageError && <ErrorState error={query.error} title="更多订单没能加载出来" onRetry={() => void query.fetchNextPage()} />}
      </div>
    </div>
  )
}

/** 订单卡：同一交易单内多张待付款店铺单合并为一张卡，统一付款。 */
function OrderCard({ entry }: { entry: OrderEntry }) {
  const navigate = useNavigate()
  const single = entry.orders.length === 1
  return (
    <article className="b-card b-order">
      {entry.merged && (
        <header className="b-order__merged">
          <span className="b-status is-pending_payment">
            <span className="b-dot" />
            待付款{entry.orders.length > 1 && ` · ${entry.orders.length} 个店铺合并付款`}
          </span>
          {entry.pay_deadline && <Countdown to={entry.pay_deadline} prefix="剩余 " className="b-muted b-small" />}
        </header>
      )}
      {entry.orders.map((order) => (
        <section key={order.order_no} className="b-order__shop">
          <div className="b-order__head">
            <Link to="/shop/$shopId" params={{ shopId: order.shop.id }} className="b-order__shopname">
              {order.shop.name}
            </Link>
            {!entry.merged && (
              <span className={clsx('b-status', `is-${order.status}`, order.status === 'completed' && 'is-success', order.status === 'closed' && 'is-muted')}>
                {ORDER_STATUS[order.status]}
                {order.aftersale !== 'none' && ` · ${AFTERSALE_BADGE[order.aftersale]}`}
              </span>
            )}
          </div>
          <Link to="/orders/$orderNo" params={{ orderNo: order.order_no }} className="b-order__lines">
            {order.lines.length === 1 ? (
              <div className="b-line">
                <ProductImage image={order.lines[0].image} alt={order.lines[0].title} className="b-line__media" />
                <div className="b-line__body">
                  <span className="b-line__title">{order.lines[0].title}</span>
                  <span className="b-line__spec">{order.lines[0].spec_label}</span>
                </div>
                <span className="b-line__qty vc-num">× {order.lines[0].quantity}</span>
              </div>
            ) : (
              <div className="b-order__thumbs">
                {order.lines.slice(0, 4).map((l) => (
                  <ProductImage key={l.id} image={l.image} alt={l.title} className="b-line__media" />
                ))}
                <span className="b-muted b-small vc-num">共 {order.lines.reduce((s, l) => s + l.quantity, 0)} 件</span>
              </div>
            )}
          </Link>
          <div className="b-order__foot">
            <span className="b-muted b-small vc-num">{formatTime(order.created_at)}</span>
            {!(entry.merged && single) && (
              <span className="b-order__amount">
                {entry.merged ? '小计' : '实付'} <Price cents={order.pay_cents} />
              </span>
            )}
          </div>
          <OrderActions order={order} hidePay={entry.merged} compact />
        </section>
      ))}
      {entry.merged && (
        <footer className="b-order__payall">
          <span>
            {single ? '应付' : '共需支付'} <Price cents={entry.pay_cents} />
          </span>
          <Button onClick={() => void navigate({ to: '/pay/$tradeNo', params: { tradeNo: entry.trade_no } })}>去付款</Button>
        </footer>
      )}
    </article>
  )
}
