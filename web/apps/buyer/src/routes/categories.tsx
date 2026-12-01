import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { ProductImage, Skeleton } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { useState } from 'react'
import { Loadable } from '../components/Loadable'
import { PageHeader } from '../components/Page'
import { client } from '../lib/api'
import type { CategoryNode } from '../lib/types'

export const Route = createFileRoute('/categories')({ component: Categories })

/** 全部类目（P-B03）：类目 › 形态 › 品牌三级；手机为左右分栏。 */
function Categories() {
  const query = useQuery({ queryKey: ['categories'], queryFn: () => client.request<{ items: CategoryNode[] }>('/categories') })
  const [active, setActive] = useState<string>()
  return (
    <div className="b-wrap">
      <PageHeader title="全部分类" subtitle="按你要用的场景，找到合适的东西。" className="b-only-desktop-head" />
      <Loadable
        query={query}
        skeleton={
          <div className="b-cats">
            <div className="b-cats__rail">{Array.from({ length: 6 }, (_, i) => <Skeleton key={i} height={44} radius={12} />)}</div>
            <div className="b-cats__grid">{Array.from({ length: 6 }, (_, i) => <Skeleton key={i} height={220} radius={20} />)}</div>
          </div>
        }
      >
        {({ items }) => {
          const current = items.find((c) => c.id === active) ?? items[0]
          return (
            <div className="b-cats">
              <nav className="b-cats__rail" aria-label="一级分类">
                {items.map((cat) => (
                  <button key={cat.id} type="button" className={clsx('b-cats__tab', cat.id === current.id && 'is-active')} aria-current={cat.id === current.id} onClick={() => setActive(cat.id)}>
                    {cat.name}
                  </button>
                ))}
              </nav>
              <section className="b-cats__body" aria-labelledby="cat-title">
                <div className="b-cats__head">
                  <h2 id="cat-title" className="b-panel__title">
                    {current.name}
                  </h2>
                  <p className="b-muted b-small">{current.tagline}</p>
                  <Link to="/search" search={{ cat: current.id }} className="b-more">
                    查看全部 {current.product_count} 件
                  </Link>
                </div>
                <div className="b-cats__grid">
                  {current.children.map((kind) => (
                    <div key={kind.id} className="b-kind">
                      <Link to="/search" search={{ cat: current.id, kind: kind.id }} className="b-kind__main">
                        <ProductImage image={kind.image} alt="" className="b-kind__media" />
                        <strong>{kind.name}</strong>
                        <span className="b-muted b-small vc-num">{kind.product_count} 件</span>
                      </Link>
                      <div className="b-kind__brands">
                        {kind.brands.map((brand) => (
                          <Link key={brand} to="/search" search={{ cat: current.id, kind: kind.id, brand }}>
                            {brand}
                          </Link>
                        ))}
                      </div>
                    </div>
                  ))}
                </div>
              </section>
            </div>
          )
        }}
      </Loadable>
    </div>
  )
}
