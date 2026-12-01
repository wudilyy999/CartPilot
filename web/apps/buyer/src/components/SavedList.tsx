import { useInfiniteQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { formatCents, relativeTime } from '@cartpilot/api-client'
import type { CursorPage } from '@cartpilot/contracts'
import { Button, EmptyState, ErrorState } from '@cartpilot/ui'
import { X } from 'lucide-react'
import type { ReactNode } from 'react'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import type { SavedProduct } from '../lib/types'
import { useUi } from '../lib/ui'
import { ProductCard, ProductGrid, ProductGridSkeleton } from './ProductCard'

/** 收藏与足迹（P-B20）：商品网格、降价标签、移除。 */
export function SavedList({ kind, empty, actions }: { kind: 'favorites' | 'history'; empty: { title: string; body: string }; actions?: ReactNode }) {
  const toast = useUi((s) => s.toast)
  const query = useInfiniteQuery({
    queryKey: [kind],
    queryFn: ({ pageParam }) => client.request<CursorPage<SavedProduct>>(`/me/${kind}`, { query: { cursor: pageParam } }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.has_more ? last.next_cursor : undefined),
  })
  const remove = useAction(
    (id: string, key) => (kind === 'favorites' ? client.request(`/me/favorites/${id}`, { method: 'DELETE', idempotencyKey: key }) : client.request('/me/history', { method: 'DELETE', body: { spu_ids: [id] }, idempotencyKey: key })),
    {
      onSuccess: () => {
        void queryClient.invalidateQueries({ queryKey: [kind] })
        void queryClient.invalidateQueries({ queryKey: ['overview'] })
        void queryClient.invalidateQueries({ queryKey: ['product'] })
      },
      onError: (error) => toast(error.message, 'danger'),
    },
  )
  const items = query.data?.pages.flatMap((p) => p.items) ?? []
  if (query.isPending) return <ProductGridSkeleton />
  if (query.isError && !query.data) return <ErrorState error={query.error} onRetry={() => void query.refetch()} />
  if (items.length === 0) return <EmptyState title={empty.title} body={empty.body} action={<Link to="/" className="vc-btn vc-btn--primary">去逛逛</Link>} />
  return (
    <>
      {actions}
      <ProductGrid>
        {items.map((item) => (
          <ProductCard
            key={item.product.id}
            product={item.product}
            footer={
              <div className="b-saved__foot">
                <span className="b-muted b-small">
                  {'price_drop_cents' in item && item.price_drop_cents ? <span className="b-drop">比收藏时降了 {formatCents(item.price_drop_cents)}</span> : 'saved_at' in item ? `${relativeTime(item.saved_at)}收藏` : `${relativeTime(item.viewed_at)}看过`}
                  {!item.available && ' · 已下架'}
                </span>
                <button type="button" className="b-icon-btn b-saved__remove" aria-label={`移除 ${item.product.title}`} disabled={remove.isPending} onClick={() => remove.mutate(item.product.id)}>
                  <X aria-hidden />
                </button>
              </div>
            }
          />
        ))}
      </ProductGrid>
      {query.hasNextPage && (
        <div className="b-load-more">
          <Button variant="secondary" loading={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>
            加载更多
          </Button>
        </div>
      )}
    </>
  )
}
