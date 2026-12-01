import { Link, useRouterState } from '@tanstack/react-router'
import type { ProductCard as Card } from '@cartpilot/contracts'
import { Price, ProductImage, Skeleton } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { Check, Plus } from 'lucide-react'
import type { ReactNode } from 'react'
import { useUi } from '../lib/ui'

/** 商品卡：图片优先，标题与价格分层；只保留一个低调的“眉标”，不堆角标。 */
export function ProductCard({ product, compare, footer, eager }: { product: Card; compare?: boolean; footer?: ReactNode; eager?: boolean }) {
  const path = useRouterState({ select: (s) => s.location.pathname })
  const source = path === '/search' || path === '/categories' ? 'search' : path.startsWith('/shop/') ? 'shop' : path === '/' || path.startsWith('/p/') ? 'feed' : undefined
  const eyebrow = product.tags.find((t) => t === '暂时缺货') ?? product.tags.find((t) => t === '限时直降')
  return (
    <article className="b-pcard">
      <Link to="/p/$spuId" params={{ spuId: product.id }} search={{ source }} className="b-pcard__link">
        <ProductImage image={product.image} alt={product.title} className="b-pcard__media" eager={eager} />
        <div className="b-pcard__body">
          {eyebrow && <span className={clsx('b-eyebrow', eyebrow === '限时直降' && 'is-deal')}>{eyebrow}</span>}
          <h3 className="b-pcard__title">{product.title}</h3>
          <p className="b-pcard__sub">{product.subtitle}</p>
          <p className="b-pcard__price">
            <Price cents={product.price_cents} original={product.original_price_cents} from />
          </p>
          <p className="b-pcard__meta vc-num">
            {product.rating.toFixed(1)} 分 · {product.sales_label}
          </p>
        </div>
      </Link>
      {compare && <CompareToggle product={product} />}
      {footer}
    </article>
  )
}

export function CompareToggle({ product, label }: { product: Card; label?: boolean }) {
  const selected = useUi((s) => s.compare.some((p) => p.id === product.id))
  const toggle = useUi((s) => s.toggleCompare)
  const toast = useUi((s) => s.toast)
  return (
    <button
      type="button"
      className={clsx('b-compare-toggle', selected && 'is-on', label && 'has-label')}
      aria-pressed={selected}
      aria-label={selected ? `从对比中移除 ${product.title}` : `加入对比 ${product.title}`}
      onClick={() => {
        if (!toggle(product)) toast('最多同时对比 4 件商品')
      }}
    >
      {selected ? <Check aria-hidden /> : <Plus aria-hidden />}
      {label ? (selected ? '已加入对比' : '对比') : <span className="b-compare-toggle__text">对比</span>}
    </button>
  )
}

export function ProductGrid({ children, dense }: { children: ReactNode; dense?: boolean }) {
  return <div className={clsx('b-grid', dense && 'is-dense')}>{children}</div>
}

export function ProductGridSkeleton({ count = 8, dense }: { count?: number; dense?: boolean }) {
  return (
    <ProductGrid dense={dense}>
      {Array.from({ length: count }, (_, i) => (
        <div key={i} className="b-pcard">
          <Skeleton style={{ aspectRatio: '1', height: 'auto', borderRadius: 18 }} />
          <div className="b-pcard__body">
            <Skeleton width="80%" height={18} />
            <Skeleton width="55%" height={14} />
            <Skeleton width="35%" height={18} />
          </div>
        </div>
      ))}
    </ProductGrid>
  )
}
