import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatDate } from '@cartpilot/api-client'
import { Button, EmptyState, ErrorState, Skeleton } from '@cartpilot/ui'
import { Search } from 'lucide-react'
import { useState } from 'react'
import { CouponTicket, useLoginGate } from '../components/CouponTicket'
import { Loadable } from '../components/Loadable'
import { ActionError } from '../components/Page'
import { ProductCard, ProductGrid, ProductGridSkeleton } from '../components/ProductCard'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import type { Feed, ShopView } from '../lib/types'

export const Route = createFileRoute('/shop/$shopId')({ component: ShopPage })

const SORTS = [
  { value: 'sales', label: '销量' },
  { value: 'newest', label: '新品' },
  { value: 'price_asc', label: '价格' },
] as const

function ShopPage() {
  const { shopId } = Route.useParams()
  const shop = useQuery({ queryKey: ['shop', shopId], queryFn: () => client.request<ShopView>(`/shops/${shopId}`) })
  return (
    <div className="b-wrap">
      <Loadable
        query={shop}
        errorTitle="店铺没能加载出来"
        skeleton={
          <div className="b-shop-hero">
            <Skeleton width={88} height={88} radius={24} />
            <Skeleton width="40%" height={40} />
            <Skeleton width="60%" height={18} />
          </div>
        }
      >
        {(data) => (
          <>
            <ShopHero shop={data} />
            {data.coupons.length > 0 && (
              <section className="b-section" aria-labelledby="shop-coupons">
                <h2 id="shop-coupons" className="b-panel__title">
                  店铺优惠券
                </h2>
                <div className="b-tickets is-row">
                  {data.coupons.map((c) => (
                    <CouponTicket key={c.id} coupon={c} />
                  ))}
                </div>
              </section>
            )}
          </>
        )}
      </Loadable>
      <ShopProducts shopId={shopId} />
    </div>
  )
}

function ShopHero({ shop }: { shop: ShopView }) {
  const gate = useLoginGate()
  const follow = useAction((next: boolean, key) => client.request<{ followed: boolean }>(`/me/followed-shops/${shop.id}`, { method: next ? 'PUT' : 'DELETE', idempotencyKey: key }), {
    onSuccess: (result) => queryClient.setQueryData<ShopView>(['shop', shop.id], (prev) => prev && { ...prev, followed: result.followed }),
  })
  return (
    <header className="b-shop-hero">
      {shop.logo ? (
        <img className="b-shop-hero__logo" src={shop.logo} alt="" />
      ) : (
        <span className="b-shop-hero__mark" aria-hidden>{shop.wordmark}</span>
      )}
      <h1 className="b-page-title">{shop.name}</h1>
      <p className="b-page-sub">{shop.intro}</p>
      <p className="b-shop-hero__stats vc-num">
        <span>
          <strong>{shop.rating.toFixed(1)}</strong>店铺评分
        </span>
        <span>
          <strong>{shop.followers.toLocaleString('zh-CN')}</strong>关注
        </span>
        <span>
          <strong>{shop.product_count}</strong>在售商品
        </span>
      </p>
      <p className="b-muted b-small">{formatDate(shop.opened_at)} 开店</p>
      <Button variant={shop.followed ? 'secondary' : 'primary'} loading={follow.isPending} onClick={() => gate() && follow.mutate(!shop.followed)}>
        {shop.followed ? '已关注' : '关注店铺'}
      </Button>
      <ActionError error={follow.error} />
    </header>
  )
}

function ShopProducts({ shopId }: { shopId: string }) {
  const [sort, setSort] = useState<(typeof SORTS)[number]['value']>('sales')
  const [draft, setDraft] = useState('')
  const [q, setQ] = useState('')
  const query = useInfiniteQuery({
    queryKey: ['shop-products', shopId, sort, q],
    queryFn: ({ pageParam }) => client.request<Feed>(`/shops/${shopId}/products`, { query: { sort, q, cursor: pageParam } }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.has_more ? last.next_cursor : undefined),
  })
  return (
    <section className="b-section" aria-labelledby="shop-products">
      <div className="b-section__head b-shop-tools">
        <h2 id="shop-products" className="b-section__title">
          全部商品
        </h2>
        <form
          className="b-search b-shop-search"
          role="search"
          onSubmit={(event) => {
            event.preventDefault()
            setQ(draft.trim().slice(0, 100))
          }}
        >
          <Search aria-hidden />
          <input type="search" value={draft} maxLength={100} placeholder="在本店搜索" aria-label="在本店搜索" onChange={(e) => setDraft(e.target.value)} />
        </form>
        <div className="b-segment" role="group" aria-label="排序">
          {SORTS.map((s) => (
            <button key={s.value} type="button" aria-pressed={sort === s.value} onClick={() => setSort(s.value)}>
              {s.label}
            </button>
          ))}
        </div>
      </div>
      {query.isPending ? (
        <ProductGridSkeleton />
      ) : query.isError && !query.data ? (
        <ErrorState error={query.error} title="商品没能加载出来" onRetry={() => void query.refetch()} />
      ) : query.data.pages[0].items.length === 0 ? (
        <EmptyState
          title={q ? `本店没有“${q}”相关的商品` : '店铺还没有上架商品'}
          body={q ? '换个关键词，或者去全站搜索。' : '关注店铺，上新时第一时间知道。'}
          action={
            q && (
              <button
                type="button"
                className="vc-btn vc-btn--secondary"
                onClick={() => {
                  setDraft('')
                  setQ('')
                }}
              >
                看全部商品
              </button>
            )
          }
        />
      ) : (
        <>
          <ProductGrid>
            {query.data.pages.flatMap((p) => p.items).map((p) => (
              <ProductCard key={p.id} product={p} compare />
            ))}
          </ProductGrid>
          {query.hasNextPage && (
            <div className="b-load-more">
              <Button variant="secondary" loading={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>
                加载更多
              </Button>
            </div>
          )}
          {query.isFetchNextPageError && <ActionError error={query.error} />}
        </>
      )}
    </section>
  )
}
