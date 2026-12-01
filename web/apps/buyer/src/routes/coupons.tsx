import { useInfiniteQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import type { CouponTemplate, CursorPage } from '@cartpilot/contracts'
import { Button, EmptyState, ErrorState, Skeleton } from '@cartpilot/ui'
import { useState } from 'react'
import { CouponTicket } from '../components/CouponTicket'
import { PageHeader } from '../components/Page'
import { client } from '../lib/api'
import { useSession } from '../lib/session'

export const Route = createFileRoute('/coupons')({ component: CouponCenter })

const FILTERS = [
  { value: 'all', label: '全部' },
  { value: 'platform', label: '平台券' },
  { value: 'shop', label: '店铺券' },
] as const

function CouponCenter() {
  const signedIn = Boolean(useSession())
  const [filter, setFilter] = useState<(typeof FILTERS)[number]['value']>('all')
  const query = useInfiniteQuery({
    queryKey: ['coupon-center'],
    queryFn: ({ pageParam }) => client.request<CursorPage<CouponTemplate>>('/coupons/center', { query: { cursor: pageParam } }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.has_more ? last.next_cursor : undefined),
  })
  const items = (query.data?.pages.flatMap((p) => p.items) ?? []).filter((c) => filter === 'all' || c.issuer === filter)
  return (
    <div className="b-wrap b-wrap--narrow">
      <PageHeader title="领券中心" subtitle="领了再买。结算时会自动帮你选最省的那张。" actions={signedIn && <Link to="/me/coupons" className="b-more">我的优惠券</Link>} />
      <div className="b-segment" role="group" aria-label="券类型">
        {FILTERS.map((f) => (
          <button key={f.value} type="button" aria-pressed={filter === f.value} onClick={() => setFilter(f.value)}>
            {f.label}
          </button>
        ))}
      </div>
      <div className="b-tickets b-coupon-list">
        {query.isPending ? (
          Array.from({ length: 4 }, (_, i) => <Skeleton key={i} height={96} radius={20} />)
        ) : query.isError && !query.data ? (
          <ErrorState error={query.error} title="优惠券没能加载出来" onRetry={() => void query.refetch()} />
        ) : items.length === 0 ? (
          <EmptyState title="暂时没有可领的券" body="活动开始时会上新，先去逛逛吧。" action={<Link to="/" className="vc-btn vc-btn--secondary">去逛逛</Link>} />
        ) : (
          items.map((c) => <CouponTicket key={c.id} coupon={c} />)
        )}
      </div>
      {query.hasNextPage && (
        <div className="b-load-more">
          <Button variant="secondary" loading={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>
            加载更多
          </Button>
        </div>
      )}
    </div>
  )
}
