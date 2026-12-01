import { useInfiniteQuery } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import { formatTime } from '@cartpilot/api-client'
import type { CursorPage } from '@cartpilot/contracts'
import { Button, EmptyState, ErrorState, Price, ProductImage, Skeleton } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { PageHeader, Tabs } from '../components/Page'
import { client } from '../lib/api'
import { requireLogin } from '../lib/guard'
import { AFTERSALE_STATUS, AFTERSALE_TYPE } from '../lib/labels'
import type { AftersaleView } from '../lib/types'

const TABS = [
  { value: 'all', label: '全部' },
  { value: 'active', label: '处理中' },
  { value: 'done', label: '已结束' },
] as const
type Status = (typeof TABS)[number]['value']

export const Route = createFileRoute('/aftersale/')({
  validateSearch: (search: Record<string, unknown>): { status?: Status } => ({ status: search.status === 'active' || search.status === 'done' ? search.status : undefined }),
  beforeLoad: requireLogin,
  component: AftersaleList,
})

function AftersaleList() {
  const { status = 'all' } = Route.useSearch()
  const navigate = useNavigate({ from: '/aftersale/' })
  const query = useInfiniteQuery({
    queryKey: ['aftersales', status],
    queryFn: ({ pageParam }) => client.request<CursorPage<AftersaleView>>('/aftersales', { query: { status, cursor: pageParam } }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.has_more ? last.next_cursor : undefined),
  })
  const items = query.data?.pages.flatMap((p) => p.items) ?? []
  return (
    <div className="b-wrap b-wrap--narrow">
      <PageHeader title="退款/售后" back={{ to: '/orders', label: '我的订单' }} />
      <Tabs label="售后状态" value={status} items={[...TABS]} onChange={(next) => void navigate({ search: next === 'all' ? {} : { status: next } })} />
      <div className="b-orders">
        {query.isPending ? (
          Array.from({ length: 3 }, (_, i) => <Skeleton key={i} height={140} radius={24} />)
        ) : query.isError && !query.data ? (
          <ErrorState error={query.error} title="售后记录没能加载出来" onRetry={() => void query.refetch()} />
        ) : items.length === 0 ? (
          <EmptyState title={status === 'active' ? '没有处理中的售后' : '还没有售后记录'} body="收到的商品有问题，可以在订单详情里申请退款或退货。" action={<Link to="/orders" className="vc-btn vc-btn--secondary">查看订单</Link>} />
        ) : (
          items.map((as) => (
            <Link key={as.as_no} to="/aftersale/$asNo" params={{ asNo: as.as_no }} className="b-card b-order b-as-row">
              <div className="b-order__head">
                <span className="b-order__shopname">{as.shop.name}</span>
                <span className={clsx('b-status', as.status === 'refunded' && 'is-success', ['closed', 'cancelled'].includes(as.status) && 'is-muted', as.status === 'rejected' && 'is-warn')}>{AFTERSALE_STATUS[as.status]}</span>
              </div>
              <div className="b-line">
                <ProductImage image={as.line.image} alt={as.line.title} className="b-line__media" />
                <div className="b-line__body">
                  <span className="b-line__title">{as.line.title}</span>
                  <span className="b-line__spec">
                    {AFTERSALE_TYPE[as.type]} · {as.reason}
                  </span>
                  <span className="b-muted b-small vc-num">{formatTime(as.created_at)}</span>
                </div>
                <div className="b-line__side">
                  <span className="b-muted b-small">退款</span>
                  <Price cents={as.amount_cents} />
                </div>
              </div>
            </Link>
          ))
        )}
        {query.hasNextPage && (
          <div className="b-load-more">
            <Button variant="secondary" loading={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>
              加载更多
            </Button>
          </div>
        )}
      </div>
    </div>
  )
}
