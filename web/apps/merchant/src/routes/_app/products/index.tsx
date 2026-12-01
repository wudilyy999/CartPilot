import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import { formatTime } from '@cartpilot/api-client'
import type { MerchantProductRow, MerchantProductStatus, PagedList } from '@cartpilot/contracts'
import { ProductImage, Tag } from '@cartpilot/ui'
import { App, Button, Input, Table, Tabs, Tooltip } from 'antd'
import { Download, Plus } from 'lucide-react'
import { useState } from 'react'
import { BatchPriceDrawer } from '../../../components/BatchPriceDrawer'
import { MerchantInsights } from '../../../components/MerchantInsights'
import { Empty, QueryBlock, TableSkeleton, WriteNotice } from '../../../components/state'
import { api } from '../../../lib/api'
import { useExport } from '../../../lib/export'
import { PRODUCT_STATUS } from '../../../lib/labels'
import { useCan } from '../../../lib/me'
import { useWrite } from '../../../lib/write'

type Row = MerchantProductRow & { pending_review: boolean; sku_count: number }
type BatchResult = { id: string; ok: boolean; code?: string; message?: string }

const TABS: MerchantProductStatus[] = ['on_sale', 'in_warehouse', 'auditing', 'rejected', 'taken_down', 'draft']

export const Route = createFileRoute('/_app/products/')({
  validateSearch: (search: Record<string, unknown>): { status?: MerchantProductStatus; q?: string; page?: number } => ({
    status: TABS.includes(search.status as MerchantProductStatus) ? (search.status as MerchantProductStatus) : undefined,
    q: typeof search.q === 'string' && search.q ? search.q : undefined,
    page: Number(search.page) > 1 ? Number(search.page) : undefined,
  }),
  component: Products,
})

function Products() {
  const search = Route.useSearch()
  const navigate = useNavigate({ from: Route.fullPath })
  const queryClient = useQueryClient()
  const { modal, message } = App.useApp()
  const can = useCan()
  const [selected, setSelected] = useState<string[]>([])
  const [pricing, setPricing] = useState(false)
  const exporter = useExport('/products/export')

  const list = useQuery({
    queryKey: ['products', search],
    queryFn: () => api<PagedList<Row> & { counts: Record<MerchantProductStatus, number> }>('/products', { query: { status: search.status, q: search.q, page: search.page, page_size: 20 } }),
    placeholderData: keepPreviousData,
  })

  const shelve = useWrite(
    (input: { to: 'on-shelf' | 'off-shelf'; ids: string[] }, key) => api<{ results: BatchResult[] }>(`/products/batch/${input.to}`, { method: 'POST', body: { ids: input.ids }, idempotencyKey: key }),
    ({ results }, input) => {
      const failed = results.filter((r) => !r.ok)
      void queryClient.invalidateQueries({ queryKey: ['products'] })
      setSelected([])
      if (failed.length === 0) message.success(`已${input.to === 'on-shelf' ? '上架' : '下架'} ${results.length} 件商品`)
      else
        modal.warning({
          title: `${results.length - failed.length} 件成功，${failed.length} 件未处理`,
          content: (
            <ul className="m-confirm-list">
              {failed.map((f) => (
                <li key={f.id}>
                  {list.data?.items.find((r) => r.id === f.id)?.title ?? f.id}：{f.message}
                </li>
              ))}
            </ul>
          ),
        })
    },
  )

  function confirmShelf(to: 'on-shelf' | 'off-shelf') {
    modal.confirm({
      title: to === 'on-shelf' ? `上架 ${selected.length} 件商品？` : `下架 ${selected.length} 件商品？`,
      content: to === 'on-shelf' ? '上架后买家立即可以搜索和购买。只有审核通过且有库存的商品能上架。' : '下架后买家无法再购买，已在购物车里的会显示失效；未完成的订单不受影响。',
      okText: to === 'on-shelf' ? '上架' : '下架',
      okButtonProps: { danger: to === 'off-shelf' },
      onOk: () => shelve.run({ to, ids: selected }),
    })
  }

  const counts = list.data?.counts
  return (
    <>
      <div className="vc-page-head">
        <div>
          <h1>商品管理</h1>
          <p>上架商品需要审核；已上架商品修改标题、类目或图片会生成待审版本，线上版本继续售卖。</p>
        </div>
        <div className="vc-page-head__actions">
          <Button icon={<Download size={15} />} loading={exporter.running} onClick={() => void exporter.start({ status: search.status })}>
            导出
          </Button>
          {can('products.edit') && (
            <Button type="primary" icon={<Plus size={15} />} onClick={() => void navigate({ to: '/products/new' })}>
              发布商品
            </Button>
          )}
        </div>
      </div>
      {!search.status && !search.q && <MerchantInsights page="products" />}
      <section className="vc-panel m-panel-flush">
        <Tabs
          className="m-tabs"
          activeKey={search.status ?? 'all'}
          onChange={(key) => {
            setSelected([])
            void navigate({ search: { status: key === 'all' ? undefined : (key as MerchantProductStatus), q: search.q } })
          }}
          items={[
            { key: 'all', label: '全部' },
            ...TABS.map((s) => ({
              key: s,
              label: (
                <>
                  {PRODUCT_STATUS[s][0]}
                  {counts && <span className="m-tab-count">{counts[s]}</span>}
                </>
              ),
            })),
          ]}
        />
        <div className="m-toolbar">
          <Input.Search
            allowClear
            defaultValue={search.q}
            placeholder="标题、商品 ID 或规格编码"
            aria-label="搜索商品"
            style={{ width: 320 }}
            onSearch={(q) => void navigate({ search: { status: search.status, q: q || undefined } })}
          />
        </div>
        {selected.length > 0 && can('products.edit') && (
          <div className="m-batch">
            已选 <b>{selected.length}</b> 件
            <span className="m-gap" />
            <Button size="small" onClick={() => confirmShelf('on-shelf')} loading={shelve.pending}>
              上架
            </Button>
            <Button size="small" onClick={() => confirmShelf('off-shelf')}>
              下架
            </Button>
            <Button size="small" onClick={() => setPricing(true)}>
              批量改价
            </Button>
            <Button size="small" type="text" onClick={() => setSelected([])}>
              取消选择
            </Button>
          </div>
        )}
        <div style={{ padding: '0 16px' }}>
          <WriteNotice state={shelve.state} onRetry={shelve.retry} />
        </div>
        <QueryBlock query={list} skeleton={<TableSkeleton />}>
          {(data) =>
            data.items.length === 0 ? (
              search.q || search.status ? (
                <Empty title="没有符合条件的商品" body="换个关键词或状态试试。" action={<Button onClick={() => void navigate({ search: {} })}>清除筛选</Button>} />
              ) : (
                <Empty title="还没有商品" body="发布第一件商品，审核通过后即可上架。" action={can('products.edit') && <Link to="/products/new" className="vc-btn vc-btn--primary">发布商品</Link>} />
              )
            ) : (
              <Table<Row>
                rowKey="id"
                dataSource={data.items}
                loading={list.isFetching && list.isPlaceholderData}
                rowSelection={can('products.edit') ? { selectedRowKeys: selected, onChange: (keys) => setSelected(keys as string[]) } : undefined}
                pagination={{ current: data.page, pageSize: data.page_size, total: data.total, showSizeChanger: false, onChange: (page) => void navigate({ search: { ...search, page } }) }}
                columns={[
                  {
                    title: '商品',
                    render: (_, row) => (
                      <div className="m-thumb-cell">
                        <ProductImage image={row.image} alt="" />
                        <div>
                          <p className="vc-cell-title">{row.title}</p>
                          <p className="vc-cell-sub">
                            <span className="vc-mono">{row.id}</span> · {row.category} · {row.sku_count} 个规格
                          </p>
                        </div>
                      </div>
                    ),
                  },
                  { title: '价格', dataIndex: 'price_range', width: 170, render: (v: string) => <span className="m-money">{v}</span> },
                  { title: '可售库存', dataIndex: 'stock', width: 100, align: 'right', render: (v: number) => <span className={v === 0 ? 'm-danger-text vc-num' : 'vc-num'}>{v}</span> },
                  { title: '销量', dataIndex: 'sales', width: 90, align: 'right', render: (v: number) => <span className="vc-num">{v.toLocaleString('zh-CN')}</span> },
                  {
                    title: '状态',
                    width: 150,
                    render: (_, row) => (
                      <div className="m-status-cell">
                        <Tag tone={PRODUCT_STATUS[row.status][1]}>{PRODUCT_STATUS[row.status][0]}</Tag>
                        {row.pending_review && (
                          <Tooltip title="修改的标题、类目或图片正在审核，线上仍是原版本">
                            <Tag tone="accent">修改待审</Tag>
                          </Tooltip>
                        )}
                        {row.reject_reason && (
                          <Tooltip title={row.reject_reason}>
                            <p className="vc-cell-sub m-ellipsis">{row.reject_reason}</p>
                          </Tooltip>
                        )}
                      </div>
                    ),
                  },
                  { title: '更新时间', dataIndex: 'updated_at', width: 120, render: (v: string) => <span className="m-faint vc-num">{formatTime(v)}</span> },
                  ...(can('products.edit')
                    ? [
                        {
                          title: '',
                          width: 72,
                          render: (_: unknown, row: Row) =>
                            row.status !== 'auditing' && (
                              <Link to="/products/$spuId/edit" params={{ spuId: row.id }} className="vc-link">
                                编辑
                              </Link>
                            ),
                        },
                      ]
                    : []),
                ]}
              />
            )
          }
        </QueryBlock>
      </section>
      {pricing && (
        <BatchPriceDrawer
          ids={selected}
          onClose={(done) => {
            setPricing(false)
            if (done) {
              setSelected([])
              void queryClient.invalidateQueries({ queryKey: ['products'] })
            }
          }}
        />
      )}
    </>
  )
}
