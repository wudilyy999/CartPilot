import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { countdown, formatCents, formatTime } from '@cartpilot/api-client'
import type { MerchantAftersaleRow, PagedList } from '@cartpilot/contracts'
import { ProductImage, Tag } from '@cartpilot/ui'
import { Table, Tabs } from 'antd'
import { clsx } from 'clsx'
import { MerchantInsights } from '../../../components/MerchantInsights'
import { Empty, QueryBlock, TableSkeleton } from '../../../components/state'
import { api } from '../../../lib/api'
import { AFTERSALE_STATUS, AFTERSALE_TYPE } from '../../../lib/labels'

type Group = 'pending' | 'returning' | 'to_confirm' | 'escalated' | 'done'
const GROUPS: [Group, string][] = [
  ['pending', '待处理'],
  ['to_confirm', '待确认收货'],
  ['returning', '买家退货中'],
  ['escalated', '平台介入'],
  ['done', '已结束'],
]

export const Route = createFileRoute('/_app/aftersale/')({
  validateSearch: (s: Record<string, unknown>): { status?: Group; page?: number } => ({
    status: GROUPS.some(([g]) => g === s.status) ? (s.status as Group) : undefined,
    page: Number(s.page) > 1 ? Number(s.page) : undefined,
  }),
  component: Aftersales,
})

function Aftersales() {
  const search = Route.useSearch()
  const navigate = useNavigate({ from: Route.fullPath })
  const list = useQuery({
    queryKey: ['aftersales', search],
    queryFn: () => api<PagedList<MerchantAftersaleRow> & { counts: Record<Group, number> }>('/aftersales', { query: { ...search, page_size: 20 } }),
    placeholderData: keepPreviousData,
    refetchInterval: 30_000,
  })
  return (
    <>
      <div className="vc-page-head">
        <div>
          <h1>售后</h1>
          <p>按处理截止时间排序。仅退款申请 48 小时未处理将自动同意；买家寄回后 7 天未确认收货将自动确认并退款。</p>
        </div>
      </div>
      {!search.status && <MerchantInsights page="aftersale" />}
      <section className="vc-panel m-panel-flush">
        <Tabs
          className="m-tabs"
          activeKey={search.status ?? 'all'}
          onChange={(key) => void navigate({ search: { status: key === 'all' ? undefined : (key as Group) } })}
          items={[
            { key: 'all', label: '全部' },
            ...GROUPS.map(([g, label]) => ({
              key: g,
              label: (
                <>
                  {label}
                  {list.data && <span className="m-tab-count">{list.data.counts[g]}</span>}
                </>
              ),
            })),
          ]}
        />
        <div style={{ height: 8 }} />
        <QueryBlock query={list} skeleton={<TableSkeleton />}>
          {(data) =>
            data.items.length === 0 ? (
              <Empty title={search.status === 'pending' ? '没有待处理的售后' : '这里还没有售后单'} body="买家提交售后申请后会实时提醒并出现在这里。" />
            ) : (
              <Table<MerchantAftersaleRow>
                rowKey="as_no"
                dataSource={data.items}
                onRow={(row) => ({ onClick: () => void navigate({ to: '/aftersale/$asNo', params: { asNo: row.as_no } }), className: 'm-click-row' })}
                pagination={{ current: data.page, pageSize: data.page_size, total: data.total, showSizeChanger: false, onChange: (page) => void navigate({ search: { ...search, page } }) }}
                columns={[
                  {
                    title: '商品',
                    render: (_, row) => (
                      <div className="m-thumb-cell">
                        <ProductImage image={row.image} alt="" />
                        <div>
                          <p className="vc-cell-title">{row.item_title}</p>
                          <p className="vc-cell-sub">
                            <span className="vc-mono">{row.as_no}</span> · 订单 <span className="vc-mono">{row.order_no}</span>
                          </p>
                        </div>
                      </div>
                    ),
                  },
                  {
                    title: '类型与原因',
                    width: 180,
                    render: (_, row) => (
                      <>
                        <p>{AFTERSALE_TYPE[row.type]}</p>
                        <p className="vc-cell-sub">{row.reason}</p>
                      </>
                    ),
                  },
                  { title: '申请金额', dataIndex: 'amount_cents', width: 110, align: 'right', render: (v: number) => <span className="m-money">{formatCents(v)}</span> },
                  { title: '状态', dataIndex: 'status', width: 120, render: (v: MerchantAftersaleRow['status']) => <Tag tone={AFTERSALE_STATUS[v][1]}>{AFTERSALE_STATUS[v][0]}</Tag> },
                  {
                    title: '处理截止',
                    dataIndex: 'deadline_at',
                    width: 140,
                    render: (v: string | undefined) => {
                      if (!v) return <span className="m-faint">—</span>
                      const left = countdown(v)
                      return (
                        <span className={clsx('vc-num', left.total < 12 * 3600 ? 'm-danger-text' : 'm-muted')} title={formatTime(v)}>
                          {left.total === 0 ? '已到期' : `剩 ${left.text}`}
                        </span>
                      )
                    },
                  },
                ]}
              />
            )
          }
        </QueryBlock>
      </section>
    </>
  )
}
