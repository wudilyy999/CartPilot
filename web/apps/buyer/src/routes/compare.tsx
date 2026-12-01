import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { EmptyState, Price, ProductImage, Skeleton } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { X } from 'lucide-react'
import { useState } from 'react'
import { Loadable } from '../components/Loadable'
import { PageHeader } from '../components/Page'
import { client } from '../lib/api'
import type { CompareResult } from '../lib/types'
import { useUi } from '../lib/ui'

export const Route = createFileRoute('/compare')({ component: Compare })

/** 商品对比（P-B28）：最多 4 件，参数逐行对比，差异高亮；对比清单存在本地对比栏。 */
function Compare() {
  const list = useUi((s) => s.compare)
  const remove = useUi((s) => s.removeCompare)
  const [onlyDiff, setOnlyDiff] = useState(false)
  const ids = list.map((p) => p.id)
  const query = useQuery({ queryKey: ['compare', ids], queryFn: () => client.request<CompareResult>('/products/compare', { method: 'POST', body: { spu_ids: ids } }), enabled: ids.length >= 2 })
  if (ids.length < 2) {
    return (
      <div className="b-wrap">
        <PageHeader title="商品对比" />
        <EmptyState title={ids.length ? '再选 1 件商品就能对比' : '还没有选择要对比的商品'} body="在商品卡片或详情页点“对比”，最多同时对比 4 件。" action={<Link to="/search" className="vc-btn vc-btn--primary">去挑选</Link>} />
      </div>
    )
  }
  return (
    <div className="b-wrap">
      <PageHeader
        title="商品对比"
        subtitle={`${ids.length} 件商品`}
        actions={
          <label className="b-check">
            <input type="checkbox" checked={onlyDiff} onChange={(e) => setOnlyDiff(e.target.checked)} />
            只看不同项
          </label>
        }
      />
      <Loadable query={query} errorTitle="对比结果没能加载出来" skeleton={<Skeleton height={480} radius={24} />}>
        {(data) => (
          <div className="b-compare" style={{ '--b-cols': data.products.length } as React.CSSProperties}>
            <table className="b-compare__table">
              <thead>
                <tr>
                  <th scope="col" className="b-compare__corner">
                    <span className="vc-visually-hidden">参数</span>
                  </th>
                  {data.products.map((p) => (
                    <th key={p.id} scope="col" className="b-compare__product">
                      <button type="button" className="b-icon-btn b-compare__remove" aria-label={`移除 ${p.title}`} onClick={() => remove(p.id)}>
                        <X aria-hidden />
                      </button>
                      <Link to="/p/$spuId" params={{ spuId: p.id }}>
                        <ProductImage image={p.image} alt={p.title} className="b-compare__media" />
                        <span className="b-compare__title">{p.title}</span>
                      </Link>
                      <Price cents={p.price_cents} original={p.original_price_cents} from />
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {data.rows
                  .filter((r) => !onlyDiff || r.different)
                  .map((row) => (
                    <tr key={row.name} className={clsx(row.different && 'is-diff')}>
                      <th scope="row">{row.name}</th>
                      {row.values.map((v, i) => (
                        <td key={data.products[i].id}>{v ?? <span className="b-muted">—</span>}</td>
                      ))}
                    </tr>
                  ))}
              </tbody>
            </table>
          </div>
        )}
      </Loadable>
    </div>
  )
}
