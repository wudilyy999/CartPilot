import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { ErrorState, Price, ProductImage, Skeleton, useCountdown } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { ArrowUp, ChevronRight, Coffee, Headphones, LayoutGrid, Luggage, PawPrint, Sofa, Sparkles, Tent, TicketPercent, Droplets, LampDesk, type LucideIcon } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Degraded, Loadable } from '../components/Loadable'
import { ProductCard, ProductGrid, ProductGridSkeleton } from '../components/ProductCard'
import { client, queryClient } from '../lib/api'
import { useAgentStatus, useAsk } from '../lib/assistant'
import { useSession } from '../lib/session'
import type { Feed, FlashSessionView, HomeData } from '../lib/types'

export const Route = createFileRoute('/')({ component: Home })

const CATEGORY_ICON: Record<string, LucideIcon> = {
  'c-digital': Headphones,
  'c-travel': Luggage,
  'c-outdoor': Tent,
  'c-home': Sofa,
  'c-kitchen': Coffee,
  'c-beauty': Droplets,
  'c-office': LampDesk,
  'c-family': PawPrint,
}

const FLASH_PHASE = {
  live: { eyebrow: '正在秒杀', until: '距结束', target: 'ends_at' },
  upcoming: { eyebrow: '即将开抢', until: '距开始', target: 'starts_at' },
} as const

/** 小标题、场次名与倒计时说明都由同一个场次状态决定；倒计时归零后重新取首页数据换场。 */
function FlashHead({ flash }: { flash: FlashSessionView }) {
  const phase = FLASH_PHASE[flash.status as keyof typeof FLASH_PHASE]
  const left = useCountdown(flash[phase.target], flash.server_time)
  useEffect(() => {
    if (left.total === 0) void queryClient.invalidateQueries({ queryKey: ['home'] })
  }, [left.total])
  return (
    <div className="b-flash-strip__head">
      <p className="b-eyebrow is-deal">{phase.eyebrow}</p>
      <h2 className="b-section__title">{flash.title}</h2>
      <p className="b-muted">
        {phase.until} <span className="vc-num b-flash-strip__clock" role="timer">{left.text}</span>
      </p>
      <Link to="/flash" className="b-more">
        进入秒杀会场 <ChevronRight aria-hidden />
      </Link>
    </div>
  )
}

function Home() {
  const home = useQuery({ queryKey: ['home'], queryFn: () => client.request<HomeData>('/home') })
  return (
    <div className="b-home">
      <Loadable query={home} skeleton={<HomeSkeleton />} errorTitle="首页没能加载出来">
        {(data) => {
          const byId = new Map(data.products.map((p) => [p.id, p]))
          return (
            <>
              <section className="b-wrap b-hero-grid" aria-label="精选">
                {data.hero.map((hero, index) => (
                  <Link key={hero.product_id} to="/p/$spuId" params={{ spuId: hero.product_id }} search={{ source: 'feed' }} className={clsx('b-hero', hero.theme === 'dark' && 'is-dark', index === 0 && 'is-lead')}>
                    <div className="b-hero__text">
                      <h2 className="b-hero__title">{hero.title}</h2>
                      <p className="b-hero__sub">{hero.subtitle}</p>
                      <span className="b-hero__cta">
                        了解更多 <ChevronRight aria-hidden />
                      </span>
                    </div>
                    <ProductImage image={hero.image} alt={byId.get(hero.product_id)?.title ?? hero.title} className="b-hero__media" eager={index === 0} />
                  </Link>
                ))}
              </section>

              <nav className="b-wrap b-cat-strip" aria-label="分类">
                {data.categories.map((cat) => {
                  const Icon = CATEGORY_ICON[cat.id] ?? LayoutGrid
                  return (
                    <Link key={cat.id} to="/search" search={{ cat: cat.id }} className="b-cat-strip__item">
                      <Icon aria-hidden />
                      <span>{cat.name}</span>
                    </Link>
                  )
                })}
                <Link to="/categories" className="b-cat-strip__item">
                  <LayoutGrid aria-hidden />
                  <span>全部分类</span>
                </Link>
              </nav>

              <AssistantEntry prompt={data.assistant_prompt} />

              {data.flash && (
                <section className="b-wrap b-section">
                  <div className="b-flash-strip">
                    <FlashHead flash={data.flash} />
                    <ul className="b-flash-strip__items">
                      {data.flash.items.slice(0, 4).map((item) => (
                        <li key={item.activity_sku_id}>
                          <Link to="/p/$spuId" params={{ spuId: item.product_id }} search={{ source: 'flash' }} className="b-flash-mini">
                            <ProductImage image={item.image} alt={item.title} className="b-flash-mini__media" />
                            <span className="b-flash-mini__title">{item.title}</span>
                            <Price cents={item.flash_price_cents} original={item.price_cents} deal />
                          </Link>
                        </li>
                      ))}
                    </ul>
                  </div>
                </section>
              )}

              {data.editorial.map((block) => (
                <section key={block.title} className="b-wrap b-section">
                  <div className="b-section__head">
                    <h2 className="b-section__title">
                      {block.title}
                      <small>{block.subtitle}</small>
                    </h2>
                  </div>
                  <ProductGrid>
                    {block.product_ids.map((id) => (
                      <ProductCard key={id} product={byId.get(id)!} compare />
                    ))}
                  </ProductGrid>
                </section>
              ))}

              <section className="b-wrap b-section">
                <Link to="/coupons" className="b-coupon-banner">
                  <TicketPercent aria-hidden />
                  <div>
                    <strong>领券中心</strong>
                    <span>平台券与店铺券，领了再买更划算。</span>
                  </div>
                  <ChevronRight aria-hidden />
                </Link>
              </section>
            </>
          )
        }}
      </Loadable>
      <RecommendFeed />
    </div>
  )
}

function HomeSkeleton() {
  return (
    <div className="b-wrap b-hero-grid">
      <Skeleton height={560} radius={28} style={{ gridColumn: '1 / -1' }} />
      <Skeleton height={420} radius={28} />
      <Skeleton height={420} radius={28} />
    </div>
  )
}

/** 助手入口卡（docs/platform/02 P-B01）：输入后打开侧栏并预填问题。助手不可用时隐藏。 */
function AssistantEntry({ prompt }: { prompt: HomeData['assistant_prompt'] }) {
  const ask = useAsk()
  const signedIn = Boolean(useSession())
  const status = useAgentStatus()
  const [text, setText] = useState('')
  if (signedIn && status.data && !status.data.available) return null
  return (
    <section className="b-wrap b-section">
      <div className="b-ask-card">
        <Sparkles className="b-ask-card__icon" aria-hidden />
        <h2 className="b-ask-card__title">{prompt.title}</h2>
        <p className="b-muted">告诉助手预算和用途，它会帮你比价、凑单，需要操作时会先请你确认。</p>
        <form
          className="b-ask-card__form"
          onSubmit={(event) => {
            event.preventDefault()
            if (!text.trim()) return
            ask(text.trim(), { page: 'home' })
            setText('')
          }}
        >
          <input className="b-ask-card__input" value={text} maxLength={500} placeholder={prompt.placeholder} aria-label="向助手提问" onChange={(event) => setText(event.target.value)} />
          <button type="submit" className="b-ask-card__send" aria-label="发送" disabled={!text.trim()}>
            <ArrowUp aria-hidden />
          </button>
        </form>
        <div className="b-ask-card__chips">
          {prompt.suggestions.map((s) => (
            <button key={s} type="button" className="b-chip" onClick={() => ask(s, { page: 'home' })}>
              {s}
            </button>
          ))}
        </div>
      </div>
    </section>
  )
}

/** 为你推荐（B-HOME-02）：游标分页、滚动到底自动加载；降级时提示已显示热销。 */
function RecommendFeed() {
  const signedIn = Boolean(useSession())
  const feed = useInfiniteQuery({
    queryKey: ['home-feed', signedIn],
    queryFn: ({ pageParam }) => client.request<Feed>('/home/feed', { query: { cursor: pageParam } }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.has_more ? last.next_cursor : undefined),
  })
  const sentinel = useRef<HTMLDivElement>(null)
  const { hasNextPage, isFetchingNextPage, fetchNextPage, isError } = feed
  useEffect(() => {
    const el = sentinel.current
    if (!el || !hasNextPage || isError) return
    const observer = new IntersectionObserver((entries) => {
      if (entries[0].isIntersecting && !isFetchingNextPage) void fetchNextPage()
    }, { rootMargin: '600px' })
    observer.observe(el)
    return () => observer.disconnect()
  }, [hasNextPage, isFetchingNextPage, fetchNextPage, isError])

  return (
    <section className="b-wrap b-section" aria-labelledby="feed-title">
      <div className="b-section__head">
        <h2 id="feed-title" className="b-section__title">
          {signedIn ? '为你推荐' : '大家都在买'}
          <small>{signedIn ? '根据你最近的浏览挑选。' : '全站热销，按销量排序。'}</small>
        </h2>
      </div>
      {feed.isPending ? (
        <ProductGridSkeleton />
      ) : feed.isError && !feed.data ? (
        <ErrorState error={feed.error} title="推荐没能加载出来" onRetry={() => void feed.refetch()} />
      ) : (
        <>
          <Degraded features={feed.data?.pages[0].degraded} />
          <ProductGrid>
            {feed.data?.pages.flatMap((page) => page.items).map((p) => (
              <ProductCard key={p.id} product={p} compare />
            ))}
          </ProductGrid>
          <div ref={sentinel} className="b-feed-end">
            {feed.isFetchingNextPage && <ProductGridSkeleton count={4} />}
            {feed.isFetchNextPageError && <ErrorState error={feed.error} title="更多推荐没能加载出来" onRetry={() => void feed.fetchNextPage()} />}
            {!feed.hasNextPage && <p className="b-muted b-small">已经到底了</p>}
          </div>
        </>
      )}
    </section>
  )
}
