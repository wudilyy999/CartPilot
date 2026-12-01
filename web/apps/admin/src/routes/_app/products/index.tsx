import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { relativeTime } from '@cartpilot/api-client'
import type { MerchantProductStatus } from '@cartpilot/contracts'
import { ProductImage, Tag } from '@cartpilot/ui'
import { Input, Select, Table } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api, type Paged } from '../../../lib/api'
import { count, priceRange } from '../../../lib/format'

export const Route = createFileRoute('/_app/products/')({ component: ProductsPage })

interface ProductRow {
  spu_id: string
  title: string
  image: string
  brand: string
  shop_id: string
  shop_name: string
  category: string
  min_price_cents?: number
  max_price_cents?: number
  pending_review: boolean
  sales: number
  status: MerchantProductStatus
  reason?: string
  updated_at: string
}

const STATUS: Record<MerchantProductStatus, { label: string; tone: 'success' | 'danger' | 'neutral' | 'accent' }> = {
  on_sale: { label: '在售', tone: 'success' },
  in_warehouse: { label: '仓库中', tone: 'neutral' },
  auditing: { label: '审核中', tone: 'accent' },
  rejected: { label: '审核驳回', tone: 'danger' },
  taken_down: { label: '违规下架', tone: 'danger' },
  draft: { label: '草稿', tone: 'neutral' },
}

function ProductsPage() {
  const [filters, setFilters] = useState({ q: '', shop_id: '', status: '', page: 1 })
  const query = useQuery({ queryKey: ['products', filters], queryFn: () => api<Paged<ProductRow>>('/products', { query: filters }) })

  return (
    <>
      <PageHead title="商品管理" description="全平台商品检索。强制下架立即对买家不可见，商家需整改后由运营恢复。" />
      <div className="adm-toolbar">
        <Input.Search aria-label="搜索商品" placeholder="商品名、品牌或编号" allowClear style={{ width: 280 }} onSearch={(q) => setFilters({ ...filters, q, page: 1 })} />
        <Input.Search aria-label="按店铺编号筛选" placeholder="店铺编号（选填）" allowClear inputMode="numeric" style={{ width: 200 }} onSearch={(shop_id) => setFilters({ ...filters, shop_id: shop_id.trim(), page: 1 })} />
        <Select
          aria-label="状态"
          style={{ width: 140 }}
          value={filters.status}
          onChange={(status) => setFilters({ ...filters, status, page: 1 })}
          options={[{ value: '', label: '全部状态' }, ...Object.entries(STATUS).map(([value, s]) => ({ value, label: s.label }))]}
        />
      </div>
      <Panel flush>
        <Block query={query} rows={8} empty={{ when: (d) => d.items.length === 0, title: '没有找到商品', body: '换个关键词或清除筛选条件再试试。' }}>
          {(d) => (
            <Table
              rowKey="spu_id"
              dataSource={d.items}
              pagination={{ current: filters.page, pageSize: d.page_size, total: d.total, onChange: (page) => setFilters({ ...filters, page }), showSizeChanger: false, showTotal: (t) => `共 ${t} 件` }}
              columns={[
                {
                  title: '商品',
                  render: (_, r) => (
                    <div className="adm-row">
                      <ProductImage image={r.image} alt="" className="adm-thumb" />
                      <div>
                        <p className="vc-cell-title adm-ellipsis" style={{ maxWidth: 340 }}>{r.title}</p>
                        <p className="vc-cell-sub"><span className="vc-mono">{r.spu_id}</span> · {r.brand} · {r.category}</p>
                      </div>
                    </div>
                  ),
                },
                { title: '店铺', render: (_, r) => <>{r.shop_name}<p className="vc-cell-sub vc-mono">{r.shop_id}</p></> },
                { title: '价格', align: 'right', render: (_, r) => <span className="adm-num">{priceRange(r.min_price_cents, r.max_price_cents)}</span> },
                { title: '销量', dataIndex: 'sales', align: 'right', render: (v: number) => <span className="adm-num">{count(v)}</span> },
                { title: '更新', dataIndex: 'updated_at', render: (v: string) => <span className="adm-faint">{relativeTime(v)}</span> },
                { title: '状态', dataIndex: 'status', render: (v: MerchantProductStatus, r) => <><Tag tone={STATUS[v].tone}>{STATUS[v].label}</Tag>{r.pending_review && <Tag tone="accent">修改稿待审</Tag>}{r.reason && <p className="vc-cell-sub adm-ellipsis" style={{ maxWidth: 160 }} title={r.reason}>{r.reason}</p>}</> },
                {
                  title: '',
                  align: 'right',
                  render: (_, r) =>
                    r.status === 'on_sale' ? (
                      <ActionButton
                        perm="product:takedown"
                        label="强制下架"
                        buttonProps={{ type: 'link', danger: true, size: 'small' }}
                        danger
                        title={`强制下架「${r.title}」`}
                        consequence="下架后商品立即对买家不可见，购物车中的该商品失效；商家不能自行重新上架，需运营恢复。"
                        reason={{ label: '下架原因', required: true, placeholder: '例如：详情页含医疗功效宣称' }}
                        okText="确认下架"
                        submit={(v: { reason: string }, key) => api(`/products/${r.spu_id}/takedown`, { method: 'POST', body: v, idempotencyKey: key })}
                        successText="已强制下架"
                      />
                    ) : r.status === 'taken_down' ? (
                      <ActionButton
                        perm="product:takedown"
                        label="恢复上架"
                        buttonProps={{ type: 'link', size: 'small' }}
                        title={`恢复「${r.title}」`}
                        consequence="恢复后商品重新在售，对买家可见。"
                        reason={{ label: '恢复原因', required: true, placeholder: '例如：商家已完成整改' }}
                        okText="确认恢复"
                        submit={(v: { reason: string }, key) => api(`/products/${r.spu_id}/restore`, { method: 'POST', body: v, idempotencyKey: key })}
                        successText="已恢复上架"
                      />
                    ) : null,
                },
              ]}
            />
          )}
        </Block>
      </Panel>
    </>
  )
}
