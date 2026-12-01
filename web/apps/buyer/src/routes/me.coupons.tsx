import { useInfiniteQuery } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import { formatDate } from '@cartpilot/api-client'
import { Button, EmptyState, ErrorState, Skeleton } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { PageHeader, Tabs } from '../components/Page'
import { client } from '../lib/api'
import { requireLogin } from '../lib/guard'
import { couponFace } from '../lib/labels'
import type { CouponPage } from '../lib/types'

type Status = 'unused' | 'used' | 'expired'

export const Route = createFileRoute('/me/coupons')({
  validateSearch: (search: Record<string, unknown>): { status?: Status } => ({ status: search.status === 'used' || search.status === 'expired' ? search.status : undefined }),
  beforeLoad: requireLogin,
  component: MyCoupons,
})

function MyCoupons() {
  const { status = 'unused' } = Route.useSearch()
  const navigate = useNavigate({ from: '/me/coupons' })
  const query = useInfiniteQuery({
    queryKey: ['my-coupons', status],
    queryFn: ({ pageParam }) => client.request<CouponPage>('/me/coupons', { query: { status, cursor: pageParam } }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.has_more ? last.next_cursor : undefined),
  })
  const counts = query.data?.pages[0].counts
  const items = query.data?.pages.flatMap((p) => p.items) ?? []
  return (
    <div className="b-wrap b-wrap--narrow">
      <PageHeader title="我的优惠券" back={{ to: '/me', label: '我的' }} actions={<Link to="/coupons" className="b-more">去领券中心</Link>} />
      <Tabs
        label="券状态"
        value={status}
        items={[
          { value: 'unused', label: '未使用', count: counts?.unused },
          { value: 'used', label: '已使用', count: counts?.used },
          { value: 'expired', label: '已过期', count: counts?.expired },
        ]}
        onChange={(next) => void navigate({ search: next === 'unused' ? {} : { status: next } })}
      />
      <div className="b-tickets b-coupon-list">
        {query.isPending ? (
          Array.from({ length: 3 }, (_, i) => <Skeleton key={i} height={96} radius={20} />)
        ) : query.isError && !query.data ? (
          <ErrorState error={query.error} title="优惠券没能加载出来" onRetry={() => void query.refetch()} />
        ) : items.length === 0 ? (
          <EmptyState title={status === 'unused' ? '没有可用的优惠券' : status === 'used' ? '还没用过优惠券' : '没有过期的优惠券'} body={status === 'unused' ? '去领券中心看看，有平台券和店铺券。' : undefined} action={status === 'unused' && <Link to="/coupons" className="vc-btn vc-btn--primary">去领券</Link>} />
        ) : (
          items.map((u) => {
            const face = couponFace(u.template.kind, u.template.value)
            return (
              <div key={u.id} className={clsx('b-ticket', status !== 'unused' && 'is-done')}>
                <div className="b-ticket__face">
                  <span className="b-ticket__big vc-num">{face.big}</span>
                  <span>{face.unit}</span>
                </div>
                <div className="b-ticket__body">
                  <strong>{u.template.title}</strong>
                  <span className="b-muted b-small">
                    {u.template.threshold_cents > 0 ? `满 ${u.template.threshold_cents / 100} 元可用` : '无门槛'} · {u.template.issuer === 'platform' ? '全场通用' : u.template.shop_name} {Boolean(u.template.product_ids?.length) && '· 指定商品可用'} · {formatDate(u.expires_at)} 到期
                  </span>
                  {u.status === 'locked' && <span className="b-small b-status is-warn">已用于待付款订单</span>}
                </div>
                {status === 'unused' && u.status === 'unused' && (
                  <Link className="b-ticket__btn" to={u.template.shop_id ? '/shop/$shopId' : '/search'} params={u.template.shop_id ? { shopId: u.template.shop_id } : {}}>
                    去使用
                  </Link>
                )}
              </div>
            )
          })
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
