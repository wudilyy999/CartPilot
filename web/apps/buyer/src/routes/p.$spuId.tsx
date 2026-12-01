import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import type { CheckoutSession, CouponTemplate, Sku } from '@cartpilot/contracts'
import { formatCents, formatDate } from '@cartpilot/api-client'
import { Button, EmptyState, ErrorState, Note, Price, ProductImage, Skeleton, Stars, Stepper } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { Bell, Heart, Sparkles, Store } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { AssistantInsight } from '../components/AssistantInsight'
import { Loadable } from '../components/Loadable'
import { CouponTicket, useLoginGate } from '../components/CouponTicket'
import { ActionError, Countdown } from '../components/Page'
import { CompareToggle, ProductCard, ProductGrid, ProductGridSkeleton } from '../components/ProductCard'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { useAgentStatus, useAsk } from '../lib/assistant'
import { useSession } from '../lib/session'
import type { Feed, ProductView, Quote, ReviewPage } from '../lib/types'
import { useUi } from '../lib/ui'

export const Route = createFileRoute('/p/$spuId')({
  component: ProductPage,
  validateSearch: (s: Record<string, unknown>): { source?: string } => ({
    source: typeof s.source === 'string' && ['search', 'feed', 'shop', 'flash', 'assistant'].includes(s.source) ? s.source : undefined,
  }),
})

function ProductPage() {
  const { spuId } = Route.useParams()
  const query = useQuery({ queryKey: ['product', spuId], queryFn: () => client.request<ProductView>(`/products/${spuId}`) })
  return (
    <div className="b-wrap">
      <Loadable
        query={query}
        errorTitle="商品没能加载出来"
        skeleton={
          <div className="b-pdp">
            <Skeleton style={{ aspectRatio: '1', height: 'auto' }} radius={28} />
            <div className="b-pdp__info">
              <Skeleton width="40%" height={14} />
              <Skeleton width="85%" height={40} />
              <Skeleton width="60%" height={20} />
              <Skeleton width="30%" height={32} />
              <Skeleton height={120} radius={18} />
            </div>
          </div>
        }
      >
        {(product) => <ProductBody key={product.id} product={product} />}
      </Loadable>
    </div>
  )
}

function ProductBody({ product }: { product: ProductView }) {
  const { source = 'direct' } = Route.useSearch()
  const reported = useRef('')
  useEffect(() => {
    const identity = product.id + '/' + source
    if (reported.current === identity) return
    reported.current = identity
    void client.request(`/products/${product.id}/views`, { method: 'POST', body: { source } })
      .catch(() => console.warn('商品访问统计暂时不可用'))
  }, [product.id, source])
  const firstAvailable = product.skus.find((s) => s.stock_state !== 'out') ?? product.skus[0]
  const [spec, setSpec] = useState<Record<string, string>>(firstAvailable.spec)
  const [quantity, setQuantity] = useState(1)
  const sku = product.skus.find((s) => product.spec_dims.every((d) => s.spec[d.name] === spec[d.name]))
  const max = sku ? sku.purchase_limit : 1
  useEffect(() => setQuantity((q) => Math.min(q, max)), [max])

  return (
    <>
      <nav className="b-crumbs" aria-label="位置">
        <Link to="/search" search={{ cat: product.category.id }}>
          {product.category.name}
        </Link>
        <span aria-hidden>›</span>
        <span>{product.brand}</span>
      </nav>
      <div className="b-pdp">
        <div className="b-pdp__gallery">
          <ProductImage image={product.images[0]} alt={product.title} className="b-pdp__media" eager />
        </div>
        <div className="b-pdp__info">
          <p className="b-eyebrow">{product.brand}</p>
          <h1 className="b-pdp__title">{product.title}</h1>
          <p className="b-pdp__sub">{product.subtitle}</p>
          <p className="b-pdp__rating">
            <Stars rating={product.rating} count={product.review_count} />
            <span className="b-muted b-small">{product.sales_label}</span>
          </p>

          <PriceBlock product={product} sku={sku} quantity={quantity} />

          <div className="b-specs">
            {product.spec_dims.map((dim) => (
              <fieldset key={dim.name} className="b-spec">
                <legend>
                  {dim.name}
                  <span className="b-muted">{spec[dim.name]}</span>
                </legend>
                <div className="b-spec__values">
                  {dim.values.map((value) => {
                    const next = { ...spec, [dim.name]: value }
                    const match = product.skus.find((s) => product.spec_dims.every((d) => s.spec[d.name] === next[d.name]))
                    const anyWithValue = product.skus.filter((s) => s.spec[dim.name] === value)
                    const exists = Boolean(match) || anyWithValue.length > 0
                    const out = match ? match.stock_state === 'out' : anyWithValue.every((s) => s.stock_state === 'out')
                    return (
                      <button
                        key={value}
                        type="button"
                        className={clsx('b-spec__value', spec[dim.name] === value && 'is-on', out && 'is-out')}
                        aria-pressed={spec[dim.name] === value}
                        disabled={!exists}
                        onClick={() => setSpec(match ? next : anyWithValue[0].spec)}
                      >
                        {value}
                        {out && <span className="vc-visually-hidden">（缺货）</span>}
                      </button>
                    )
                  })}
                </div>
              </fieldset>
            ))}
          </div>

          {sku ? <BuyBox product={product} sku={sku} quantity={quantity} setQuantity={setQuantity} /> : <Note tone="warning">这个规格组合暂不提供，请换一个。</Note>}

          <div className="b-pdp__secondary">
            <FavoriteButton product={product} />
            <CompareToggle
              label
              product={{
                id: product.id,
                title: product.title,
                brand: product.brand,
                subtitle: product.subtitle,
                image: product.images[0],
                price_cents: Math.min(...product.skus.map((s) => s.price_cents)),
                rating: product.rating,
                review_count: product.review_count,
                sales_label: product.sales_label,
                shop_name: product.shop.name,
                tags: [],
              }}
            />
            <AskButton product={product} />
          </div>

          <AssistantInsight target={{ page: 'product', product_id: product.id }} />

          {product.coupons.length > 0 && <Coupons coupons={product.coupons} />}

          <Link to="/shop/$shopId" params={{ shopId: product.shop.id }} className="b-shopcard">
            <span className="b-shopcard__mark" aria-hidden>
              {product.shop.wordmark}
            </span>
            <span className="b-shopcard__text">
              <strong>{product.shop.name}</strong>
              <span className="vc-num">
                评分 {product.shop.rating.toFixed(1)} · {product.shop.followers.toLocaleString('zh-CN')} 人关注
              </span>
            </span>
            <Store aria-hidden />
          </Link>
        </div>
      </div>

      <section className="b-section b-pdp-detail">
        <div className="b-highlights">
          {product.highlights.map((h) => (
            <div key={h.label} className="b-highlight">
              <strong>{h.label}</strong>
              <p>{h.detail}</p>
            </div>
          ))}
        </div>
        <div className="b-pdp-detail__cols">
          <div>
            <h2 className="b-panel__title">商品介绍</h2>
            <p className="b-prose">{product.description}</p>
          </div>
          <div>
            <h2 className="b-panel__title">规格参数</h2>
            <dl className="b-attrs">
              {product.attributes.map((a) => (
                <div key={a.name}>
                  <dt>{a.name}</dt>
                  <dd>{a.value}</dd>
                </div>
              ))}
            </dl>
          </div>
        </div>
        <p className="b-muted b-small b-data-notice">{product.data_notice}</p>
      </section>

      <Reviews productId={product.id} />
      <SameShop shopId={product.shop.id} shopName={product.shop.name} exclude={product.id} />
    </>
  )
}

/** 价格区：普通价/划线价、秒杀价与倒计时、券后预估（服务端试算）。 */
function PriceBlock({ product, sku, quantity }: { product: ProductView; sku?: Sku; quantity: number }) {
  const signedIn = Boolean(useSession())
  const quote = useQuery({
    queryKey: ['quote', sku?.id, quantity],
    queryFn: () => client.request<Quote>('/pricing/quote', { method: 'POST', body: { items: [{ sku_id: sku!.id, quantity }] } }),
    enabled: signedIn && Boolean(sku) && sku?.stock_state !== 'out',
    staleTime: 30_000,
  })
  const flash = product.flash_sale
  if (!sku) return null
  return (
    <div className="b-pdp__price">
      {flash ? (
        <div className="b-flashline">
          <span className="b-flashline__label">秒杀价</span>
          <Price cents={flash.flash_price_cents} original={sku.price_cents} deal className="b-pdp__price-main" />
          <span className="b-muted b-small">
            距结束 <Countdown to={flash.ends_at} /> · 已抢 {Math.round(flash.sold_ratio * 100)}%
          </span>
          <Link to="/flash" className="b-more b-small">
            去秒杀会场抢购
          </Link>
        </div>
      ) : (
        <Price cents={sku.price_cents} original={sku.original_price_cents} className="b-pdp__price-main" />
      )}
      {quote.data && quote.data.after_coupon_cents < quote.data.price.items_cents && (
        <p className="b-after-coupon">
          券后预估 <strong className="vc-num">{formatCents(quote.data.after_coupon_cents)}</strong>
          {quantity > 1 && <span className="b-muted">（{quantity} 件）</span>}
        </p>
      )}
      {quote.isError && <p className="b-muted b-small">券后价暂时算不出来：{quote.error.message}</p>}
      {!signedIn && <p className="b-muted b-small">登录后查看券后预估价</p>}
    </div>
  )
}

function BuyBox({ product, sku, quantity, setQuantity }: { product: ProductView; sku: Sku; quantity: number; setQuantity: (n: number) => void }) {
  const gate = useLoginGate()
  const navigate = useNavigate()
  const toast = useUi((s) => s.toast)
  const [subscribed, setSubscribed] = useState(product.restock_alerts.includes(sku.id))
  useEffect(() => setSubscribed(product.restock_alerts.includes(sku.id)), [product.restock_alerts, sku.id])
  const addToCart = useAction((vars: { sku_id: string; quantity: number }, key) => client.request<{ count: number; quantity: number; notice?: string }>('/cart/items', { method: 'POST', body: vars, idempotencyKey: key }), {
    onSuccess: (result) => {
      toast(result.notice ?? '已加入购物车', 'success')
      void queryClient.invalidateQueries({ queryKey: ['cart'] })
      void queryClient.invalidateQueries({ queryKey: ['cart-count'] })
    },
  })
  const buyNow = useAction((vars: { sku_id: string; quantity: number }, key) => client.request<CheckoutSession>('/checkout/sessions', { method: 'POST', body: { source: 'buy_now', items: [vars] }, idempotencyKey: key }), {
    onSuccess: (session) => void navigate({ to: '/checkout', search: { session: session.id } }),
  })
  const alert = useAction((skuId: string, key) => client.request(`/me/restock-alerts/${skuId}`, { method: 'PUT', idempotencyKey: key }), {
    onSuccess: () => {
      setSubscribed(true)
      toast('到货后会通过站内信提醒你', 'success')
    },
  })

  if (sku.stock_state === 'out') {
    return (
      <div className="b-buybox">
        <p className="b-stock is-out">这个规格暂时缺货</p>
        <Button size="lg" block variant="secondary" disabled={subscribed} loading={alert.isPending} onClick={() => gate() && alert.mutate(sku.id)}>
          <Bell aria-hidden /> {subscribed ? '已订阅到货提醒' : '到货提醒我'}
        </Button>
        <ActionError error={alert.error} />
      </div>
    )
  }
  const vars = { sku_id: sku.id, quantity }
  return (
    <div className="b-buybox">
      <div className="b-buybox__qty">
        <Stepper value={quantity} max={sku.purchase_limit} onChange={setQuantity} />
        <span className={clsx('b-stock', sku.stock_state === 'low' && 'is-low')}>{sku.stock_hint ?? (sku.stock_state === 'low' ? '库存紧张' : '有货')}</span>
        <span className="b-muted b-small">限购 {sku.purchase_limit} 件</span>
      </div>
      <div className="b-buybox__actions">
        <Button size="lg" variant="secondary" loading={addToCart.isPending} onClick={() => gate() && addToCart.mutate(vars)}>
          加入购物车
        </Button>
        <Button size="lg" loading={buyNow.isPending} onClick={() => gate() && buyNow.mutate(vars)}>
          立即购买
        </Button>
      </div>
      <ActionError error={addToCart.error ?? buyNow.error} />
    </div>
  )
}

/** 收藏是可回滚的轻操作，按服务端结果更新详情缓存。 */
function FavoriteButton({ product }: { product: ProductView }) {
  const gate = useLoginGate()
  const toast = useUi((s) => s.toast)
  const toggle = useAction(
    (next: boolean, key) => client.request<{ favorited: boolean }>(`/me/favorites/${product.id}`, { method: next ? 'PUT' : 'DELETE', idempotencyKey: key }),
    {
      onSuccess: (result) => {
        queryClient.setQueryData<ProductView>(['product', product.id], (prev) => prev && { ...prev, favorited: result.favorited })
        void queryClient.invalidateQueries({ queryKey: ['favorites'] })
        void queryClient.invalidateQueries({ queryKey: ['overview'] })
      },
      onError: (error) => toast(error.message, 'danger'),
    },
  )
  return (
    <button type="button" className={clsx('b-chip', product.favorited && 'is-on')} aria-pressed={product.favorited} disabled={toggle.isPending} onClick={() => gate() && toggle.mutate(!product.favorited)}>
      <Heart aria-hidden fill={product.favorited ? 'currentColor' : 'none'} />
      {product.favorited ? '已收藏' : '收藏'}
    </button>
  )
}

function AskButton({ product }: { product: ProductView }) {
  const ask = useAsk()
  const signedIn = Boolean(useSession())
  const status = useAgentStatus()
  if (signedIn && status.data?.available === false) return null
  return (
    <button type="button" className="b-chip b-chip--ask" onClick={() => ask(`「${product.title}」值得买吗？有没有更合适的选择？`, { page: 'product', product_id: product.id })}>
      <Sparkles aria-hidden /> 问问助手
    </button>
  )
}

function Coupons({ coupons }: { coupons: CouponTemplate[] }) {
  return (
    <div className="b-pdp__coupons">
      <p className="b-label">可领优惠券</p>
      <div className="b-tickets">
        {coupons.map((c) => (
          <CouponTicket key={c.id} coupon={c} />
        ))}
      </div>
    </div>
  )
}

const REVIEW_FILTERS = [
  { value: 'all', label: '全部' },
  { value: 'positive', label: '好评' },
  { value: 'negative', label: '差评' },
  { value: 'with_images', label: '有图' },
] as const

function Reviews({ productId }: { productId: string }) {
  const [filter, setFilter] = useState<(typeof REVIEW_FILTERS)[number]['value']>('all')
  const query = useInfiniteQuery({
    queryKey: ['reviews', productId, filter],
    queryFn: ({ pageParam }) => client.request<ReviewPage>(`/products/${productId}/reviews`, { query: { filter, cursor: pageParam } }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.has_more ? last.next_cursor : undefined),
  })
  const summary = query.data?.pages[0].summary
  return (
    <section className="b-section" aria-labelledby="reviews-title">
      <div className="b-section__head">
        <h2 id="reviews-title" className="b-section__title">
          评价
        </h2>
      </div>
      {query.isPending ? (
        <Skeleton height={200} radius={24} />
      ) : query.isError && !query.data ? (
        <ErrorState error={query.error} title="评价没能加载出来" onRetry={() => void query.refetch()} />
      ) : (
        <div className="b-reviews">
          {summary && summary.count > 0 && (
            <div className="b-reviews__summary">
              <p className="b-reviews__avg vc-num">{summary.average.toFixed(1)}</p>
              <p className="b-muted b-small vc-num">{summary.count} 条评价</p>
              <ul className="b-bars">
                {(['5', '4', '3', '2', '1'] as const).map((star) => (
                  <li key={star}>
                    <span className="vc-num">{star}</span>
                    <span className="b-bars__track">
                      <span style={{ width: `${(summary.star_counts[star] / summary.count) * 100}%` }} />
                    </span>
                  </li>
                ))}
              </ul>
              {summary.tags.length > 0 && (
                <p className="b-reviews__tags">
                  {summary.tags.map((t) => (
                    <span key={t.label} className="b-pill">
                      {t.label} <span className="vc-num">{t.count}</span>
                    </span>
                  ))}
                </p>
              )}
            </div>
          )}
          <div className="b-reviews__list">
            <div className="b-segment" role="group" aria-label="筛选评价">
              {REVIEW_FILTERS.map((f) => (
                <button key={f.value} type="button" aria-pressed={filter === f.value} onClick={() => setFilter(f.value)}>
                  {f.label}
                </button>
              ))}
            </div>
            {query.data.pages[0].items.length === 0 ? (
              <EmptyState title={filter === 'all' ? '还没有人评价' : '没有符合条件的评价'} body={filter === 'all' ? '买过的朋友还没来得及写。' : '换个筛选看看。'} action={filter !== 'all' && <button type="button" className="vc-btn vc-btn--secondary" onClick={() => setFilter('all')}>看全部评价</button>} />
            ) : (
              <ul className="b-review-items">
                {query.data.pages.flatMap((p) => p.items).map((r) => (
                  <li key={r.id} className="b-review">
                    <div className="b-review__head">
                      <Stars rating={r.rating} />
                      <span className="b-muted b-small">
                        {r.author} · {r.spec} · {formatDate(r.created_at)}
                      </span>
                    </div>
                    <p>{r.content}</p>
                    {r.reply && <p className="b-review__reply">商家回复：{r.reply}</p>}
                  </li>
                ))}
              </ul>
            )}
            {query.hasNextPage && (
              <Button variant="secondary" loading={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>
                更多评价
              </Button>
            )}
            {query.isFetchNextPageError && <ActionError error={query.error} />}
          </div>
        </div>
      )}
    </section>
  )
}

function SameShop({ shopId, shopName, exclude }: { shopId: string; shopName: string; exclude: string }) {
  const query = useQuery({ queryKey: ['shop-products', shopId, 'sales', ''], queryFn: () => client.request<Feed>(`/shops/${shopId}/products`, { query: { sort: 'sales' } }) })
  return (
    <section className="b-section" aria-labelledby="same-shop">
      <div className="b-section__head">
        <h2 id="same-shop" className="b-section__title">
          {shopName} 的其他好物
        </h2>
        <Link to="/shop/$shopId" params={{ shopId }} className="b-more">
          进店看看
        </Link>
      </div>
      <Loadable query={query} skeleton={<ProductGridSkeleton count={4} />} empty={(d) => d.items.filter((p) => p.id !== exclude).length === 0 && <p className="b-muted">这家店暂时只有这一件商品。</p>}>
        {(data) => (
          <ProductGrid>
            {data.items
              .filter((p) => p.id !== exclude)
              .slice(0, 4)
              .map((p) => (
                <ProductCard key={p.id} product={p} compare />
              ))}
          </ProductGrid>
        )}
      </Loadable>
    </section>
  )
}
