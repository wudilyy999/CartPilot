import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import type { SearchResult } from '@cartpilot/contracts'
import { EmptyState, ErrorState } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { ChevronLeft, ChevronRight, SlidersHorizontal, Sparkles } from 'lucide-react'
import { useState } from 'react'
import { Degraded } from '../components/Loadable'
import { Modal } from '../components/Modal'
import { ProductCard, ProductGrid, ProductGridSkeleton } from '../components/ProductCard'
import { SearchBox } from '../components/SearchBox'
import { client } from '../lib/api'
import { useAgentStatus, useAsk } from '../lib/assistant'
import { useSession } from '../lib/session'

const SORTS = [
  { value: 'relevance', label: '综合' },
  { value: 'sales', label: '销量' },
  { value: 'price_asc', label: '价格从低到高' },
  { value: 'price_desc', label: '价格从高到低' },
  { value: 'newest', label: '新品' },
] as const

type Sort = (typeof SORTS)[number]['value']

interface SearchParams {
  q?: string
  cat?: string
  kind?: string
  brand?: string
  price?: string
  rating?: number
  in_stock?: boolean
  free_shipping?: boolean
  sort?: Sort
  page?: number
}

const text = (value: unknown) => (typeof value === 'string' && value ? value.slice(0, 100) : undefined)

export const Route = createFileRoute('/search')({
  validateSearch: (search: Record<string, unknown>): SearchParams => ({
    q: text(search.q),
    cat: text(search.cat),
    kind: text(search.kind),
    brand: text(search.brand),
    price: typeof search.price === 'string' && /^\d+-\d*$/.test(search.price) ? search.price : undefined,
    rating: Number(search.rating) >= 1 && Number(search.rating) <= 5 ? Number(search.rating) : undefined,
    in_stock: search.in_stock === true || search.in_stock === 'true' ? true : undefined,
    free_shipping: search.free_shipping === true || search.free_shipping === 'true' ? true : undefined,
    sort: SORTS.some((s) => s.value === search.sort) ? (search.sort as Sort) : undefined,
    page: Number(search.page) > 1 ? Math.min(50, Math.floor(Number(search.page))) : undefined,
  }),
  component: SearchPage,
})

type Result = SearchResult & { corrected_query?: string }

function priceLabel(min: number, max?: number) {
  if (min === 0) return `${(max ?? 0) / 100} 元以下`
  return max === undefined ? `${min / 100} 元以上` : `${min / 100}–${max / 100} 元`
}

function SearchPage() {
  const search = Route.useSearch()
  const navigate = useNavigate({ from: '/search' })
  const [filtersOpen, setFiltersOpen] = useState(false)
  const [low, high] = (search.price ?? '').split('-')
  const result = useQuery({
    queryKey: ['search', search],
    queryFn: () =>
      client.request<Result>('/search', {
        query: {
          q: search.q,
          category_id: search.cat,
          kind: search.kind,
          brand: search.brand,
          price_min_cents: low || undefined,
          price_max_cents: high || undefined,
          rating_min: search.rating,
          in_stock: search.in_stock,
          free_shipping: search.free_shipping,
          sort: search.sort,
          page: search.page,
          page_size: 24,
        },
      }),
    placeholderData: keepPreviousData,
  })
  const set = (patch: Partial<SearchParams>) => void navigate({ search: (prev) => ({ ...prev, page: undefined, ...patch }) })
  const hasFilters = Boolean(search.cat || search.kind || search.brand || search.price || search.rating || search.in_stock || search.free_shipping)
  const clear = () => void navigate({ search: { q: search.q, sort: search.sort } })
  const data = result.data
  const title = search.q ? `“${search.q}”` : search.cat ? (data?.facets.categories.find((c) => c.id === search.cat)?.name ?? '分类') : '全部商品'

  const filters = data && (
    <div className="b-filters">
      <FilterGroup title="分类">
        <button type="button" className={clsx('b-filter', !search.cat && 'is-on')} onClick={() => set({ cat: undefined, kind: undefined, brand: undefined })}>
          不限
        </button>
        {data.facets.categories.map((c) => (
          <button key={c.id} type="button" className={clsx('b-filter', search.cat === c.id && 'is-on')} onClick={() => set({ cat: c.id, kind: undefined, brand: undefined })}>
            {c.name}
            <span className="vc-num">{c.count}</span>
          </button>
        ))}
      </FilterGroup>
      {data.facets.brands.length > 0 && (
        <FilterGroup title="品牌">
          <button type="button" className={clsx('b-filter', !search.brand && 'is-on')} onClick={() => set({ brand: undefined })}>
            不限
          </button>
          {data.facets.brands.map((b) => (
            <button key={b.name} type="button" className={clsx('b-filter', search.brand === b.name && 'is-on')} onClick={() => set({ brand: b.name })}>
              {b.name}
              <span className="vc-num">{b.count}</span>
            </button>
          ))}
        </FilterGroup>
      )}
      <FilterGroup title="价格">
        <button type="button" className={clsx('b-filter', !search.price && 'is-on')} onClick={() => set({ price: undefined })}>
          不限
        </button>
        {data.facets.price_ranges.map((r) => {
          const value = `${r.min_cents}-${r.max_cents ?? ''}`
          return (
            <button key={value} type="button" className={clsx('b-filter', search.price === value && 'is-on')} disabled={r.count === 0} onClick={() => set({ price: value })}>
              {priceLabel(r.min_cents, r.max_cents)}
              <span className="vc-num">{r.count}</span>
            </button>
          )
        })}
      </FilterGroup>
      <FilterGroup title="评分">
        {[undefined, 4.5, 4].map((r) => (
          <button key={r ?? 0} type="button" className={clsx('b-filter', search.rating === r && 'is-on')} onClick={() => set({ rating: r })}>
            {r ? `${r} 分以上` : '不限'}
          </button>
        ))}
      </FilterGroup>
      <FilterGroup title="服务">
        <label className="b-check">
          <input type="checkbox" checked={Boolean(search.in_stock)} onChange={(e) => set({ in_stock: e.target.checked || undefined })} />
          仅看有货
        </label>
        <label className="b-check">
          <input type="checkbox" checked={Boolean(search.free_shipping)} onChange={(e) => set({ free_shipping: e.target.checked || undefined })} />
          包邮
        </label>
      </FilterGroup>
      {hasFilters && (
        <button type="button" className="vc-link b-filters__clear" onClick={clear}>
          清除筛选
        </button>
      )}
    </div>
  )

  return (
    <div className="b-wrap">
      <div className="b-only-mobile b-search-mobile">
        <SearchBox initial={search.q ?? ''} large />
      </div>
      <header className="b-page-head">
        <div className="b-page-head__row">
          <div className="b-page-head__text">
            <h1 className="b-page-title">{title}</h1>
            <p className="b-page-sub vc-num" aria-live="polite">
              {data ? `${data.total} 件商品` : ' '}
              {data?.corrected_query && <span className="b-small"> · 已为你搜索“{data.corrected_query}”</span>}
            </p>
          </div>
          <div className="b-search-tools">
            <button type="button" className="b-chip b-search-tools__filter" onClick={() => setFiltersOpen(true)}>
              <SlidersHorizontal aria-hidden /> 筛选{hasFilters ? ' · 已选' : ''}
            </button>
            <label className="b-sort">
              <span className="vc-visually-hidden">排序</span>
              <select className="b-select" value={search.sort ?? 'relevance'} onChange={(e) => set({ sort: e.target.value === 'relevance' ? undefined : (e.target.value as Sort) })}>
                {SORTS.map((s) => (
                  <option key={s.value} value={s.value}>
                    {s.label}
                  </option>
                ))}
              </select>
            </label>
          </div>
        </div>
      </header>

      <div className="b-search-layout">
        <aside className="b-search-aside" aria-label="筛选">
          {filters}
        </aside>
        <div className="b-search-results" aria-busy={result.isFetching}>
          {result.isPending ? (
            <ProductGridSkeleton dense count={9} />
          ) : result.isError && !data ? (
            <ErrorState error={result.error} title="搜索没能完成" onRetry={() => void result.refetch()} />
          ) : (
            data && (
              <>
                <Degraded features={data.degraded} />
                {data.items.length === 0 ? (
                  <NoResult q={search.q} hasFilters={hasFilters} onClear={clear} />
                ) : (
                  <>
                    <ProductGrid dense>
                      {data.items.map((p) => (
                        <ProductCard key={p.id} product={p} compare />
                      ))}
                    </ProductGrid>
                    <Pager page={data.page} pages={Math.ceil(data.total / data.page_size)} onPage={(page) => set({ page: page > 1 ? page : undefined })} />
                  </>
                )}
              </>
            )
          )}
        </div>
      </div>

      <Modal open={filtersOpen} onOpenChange={setFiltersOpen} title="筛选" footer={<button type="button" className="vc-btn vc-btn--primary vc-btn--block" onClick={() => setFiltersOpen(false)}>查看 {data?.total ?? 0} 件商品</button>}>
        {filters}
      </Modal>
    </div>
  )
}

function FilterGroup({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <fieldset className="b-filter-group">
      <legend>{title}</legend>
      <div className="b-filter-group__items">{children}</div>
    </fieldset>
  )
}

function Pager({ page, pages, onPage }: { page: number; pages: number; onPage: (page: number) => void }) {
  if (pages <= 1) return null
  return (
    <nav className="b-pager" aria-label="分页">
      <button type="button" className="b-icon-btn" aria-label="上一页" disabled={page <= 1} onClick={() => onPage(page - 1)}>
        <ChevronLeft aria-hidden />
      </button>
      <span className="vc-num">
        {page} / {pages}
      </span>
      <button type="button" className="b-icon-btn" aria-label="下一页" disabled={page >= pages} onClick={() => onPage(page + 1)}>
        <ChevronRight aria-hidden />
      </button>
    </nav>
  )
}

/** 无结果：清除筛选、改写建议，以及“问问助手”。 */
function NoResult({ q, hasFilters, onClear }: { q?: string; hasFilters: boolean; onClear: () => void }) {
  const ask = useAsk()
  const signedIn = Boolean(useSession())
  const status = useAgentStatus()
  const agentUp = !signedIn || status.data?.available !== false
  return (
    <EmptyState
      title={hasFilters ? '没有符合这些条件的商品' : `没有找到“${q ?? ''}”相关的商品`}
      body={hasFilters ? '试试放宽价格或去掉一些筛选条件。' : '换个说法试试，比如用品类代替型号；或者把需求告诉助手。'}
      action={
        <>
          {hasFilters && (
            <button type="button" className="vc-btn vc-btn--secondary" onClick={onClear}>
              清除筛选
            </button>
          )}
          {q && agentUp && (
            <button type="button" className="vc-btn vc-btn--primary" onClick={() => ask(`帮我找：${q}`, { page: 'search', query: q })}>
              <Sparkles aria-hidden /> 问问助手
            </button>
          )}
          {!hasFilters && (
            <Link to="/categories" className="vc-btn vc-btn--secondary">
              逛逛分类
            </Link>
          )}
        </>
      }
    />
  )
}
