import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import { countdown, formatCents, formatTime } from '@cartpilot/api-client'
import type { MerchantOrderRow, OrderStatus, PagedList } from '@cartpilot/contracts'
import { ProductImage, Tag } from '@cartpilot/ui'
import { App, Button, DatePicker, Drawer, Input, Select, Table, Tabs, Tooltip } from 'antd'
import dayjs from 'dayjs'
import { AlarmClock, Download, Truck } from 'lucide-react'
import { useState } from 'react'
import { MerchantInsights } from '../../../components/MerchantInsights'
import { Empty, QueryBlock, TableSkeleton, WriteNotice } from '../../../components/state'
import { api } from '../../../lib/api'
import { useAssistant } from '../../../lib/assistant'
import { useExport } from '../../../lib/export'
import { ORDER_STATUS } from '../../../lib/labels'
import { useCan } from '../../../lib/me'
import { useWrite } from '../../../lib/write'

type Search = { status?: OrderStatus; q?: string; from?: string; to?: string; overdue?: 1; page?: number }
const TABS: OrderStatus[] = ['paid', 'shipped', 'completed', 'pending_payment', 'closed']
const CARRIERS = ['顺丰速运', '中通快递', '京东物流', '圆通速递', '韵达快递', 'EMS']

export const Route = createFileRoute('/_app/orders/')({
  validateSearch: (s: Record<string, unknown>): Search => ({
    status: TABS.includes(s.status as OrderStatus) ? (s.status as OrderStatus) : undefined,
    q: typeof s.q === 'string' && s.q ? s.q : undefined,
    from: typeof s.from === 'string' ? s.from : undefined,
    to: typeof s.to === 'string' ? s.to : undefined,
    overdue: s.overdue === 1 || s.overdue === '1' ? 1 : undefined,
    page: Number(s.page) > 1 ? Number(s.page) : undefined,
  }),
  component: Orders,
})

function Orders() {
  const search = Route.useSearch()
  const navigate = useNavigate({ from: Route.fullPath })
  const can = useCan()
  const assistant = useAssistant()
  const [selected, setSelected] = useState<MerchantOrderRow[]>([])
  const [shipping, setShipping] = useState(false)
  const exporter = useExport('/orders/export')
  const list = useQuery({
    queryKey: ['orders', search],
    queryFn: () =>
      api<PagedList<MerchantOrderRow> & { counts: Record<OrderStatus, number>; overdue_count: number; past_due_count?: number | null; view_updated_at: string }>('/orders', {
        query: { ...search, from: search.from && `${search.from}T00:00:00+08:00`, to: search.to && `${search.to}T23:59:59+08:00`, page_size: 20 },
      }),
    placeholderData: keepPreviousData,
    refetchInterval: 30_000,
  })
  const set = (patch: Partial<Search>) => {
    setSelected([])
    void navigate({ search: { ...search, page: undefined, ...patch } })
  }
  const canShip = can('orders.ship') && search.status === 'paid'

  return (
    <>
      <div className="vc-page-head">
        <div>
          <h1>订单</h1>
          <p>付款后 48 小时内需发货。{list.data && `列表数据更新于 ${formatTime(list.data.view_updated_at)}，可能有几秒延迟。`}</p>
        </div>
        <div className="vc-page-head__actions">
          {can('orders.export') && (
            <Button icon={<Download size={15} />} loading={exporter.running} onClick={() => void exporter.start({})}>
              导出
            </Button>
          )}
        </div>
      </div>
      {assistant.available && !search.overdue && <MerchantInsights page="orders" />}
      {!assistant.available && list.data && list.data.overdue_count > 0 && !search.overdue && (
        <button type="button" className="m-alert-bar" onClick={() => set({ status: 'paid', overdue: 1 })}>
          <AlarmClock size={16} aria-hidden />
          <span>
            <b className="vc-num">{list.data.overdue_count}</b> 笔订单临近或已过发货时限
            {!!list.data.past_due_count && `，其中 ${list.data.past_due_count} 笔已超时`}
          </span>
          <span className="m-gap" />
          <span className="vc-link">查看</span>
        </button>
      )}
      <section className="vc-panel m-panel-flush">
        <Tabs
          className="m-tabs"
          activeKey={search.status ?? 'all'}
          onChange={(key) => set({ status: key === 'all' ? undefined : (key as OrderStatus), overdue: undefined })}
          items={[
            { key: 'all', label: '全部' },
            ...TABS.map((s) => ({
              key: s,
              label: (
                <>
                  {ORDER_STATUS[s][0]}
                  {list.data && <span className="m-tab-count">{list.data.counts[s]}</span>}
                </>
              ),
            })),
          ]}
        />
        <div className="m-toolbar">
          <Input.Search allowClear defaultValue={search.q} placeholder="订单号、手机号后四位或商品名" aria-label="搜索订单" style={{ width: 300 }} onSearch={(q) => set({ q: q || undefined })} />
          <DatePicker.RangePicker
            aria-label="下单日期范围"
            value={search.from && search.to ? [dayjs(search.from), dayjs(search.to)] : null}
            onChange={(range) => set({ from: range?.[0]?.format('YYYY-MM-DD'), to: range?.[1]?.format('YYYY-MM-DD') })}
            disabledDate={(d) => d.isAfter(dayjs(), 'day')}
          />
          {search.overdue && (
            <Tag tone="danger">
              发货临期或超时
              <button type="button" className="m-tag-x" aria-label="清除发货时限筛选" onClick={() => set({ overdue: undefined })}>
                ×
              </button>
            </Tag>
          )}
        </div>
        {selected.length > 0 && (
          <div className="m-batch">
            已选 <b>{selected.length}</b> 笔待发货订单
            <span className="m-gap" />
            <Button size="small" type="primary" icon={<Truck size={14} />} onClick={() => setShipping(true)}>
              批量发货
            </Button>
            <Button size="small" type="text" onClick={() => setSelected([])}>
              取消选择
            </Button>
          </div>
        )}
        <QueryBlock query={list} skeleton={<TableSkeleton />}>
          {(data) =>
            data.items.length === 0 ? (
              search.q || search.from || search.overdue ? (
                <Empty title="没有符合条件的订单" action={<Button onClick={() => void navigate({ search: { status: search.status } })}>清除筛选</Button>} />
              ) : (
                <Empty title={search.status === 'paid' ? '没有待发货的订单' : '这里还没有订单'} body="买家付款后，新订单会实时提醒并出现在这里。" />
              )
            ) : (
              <Table<MerchantOrderRow>
                rowKey="order_no"
                dataSource={data.items}
                rowSelection={
                  canShip
                    ? { selectedRowKeys: selected.map((o) => o.order_no), onChange: (_, rows) => setSelected(rows), getCheckboxProps: (row) => ({ disabled: row.aftersale === 'in_progress' || row.aftersale === 'refunded' }) }
                    : undefined
                }
                onRow={(row) => ({ onClick: (event) => !(event.target as HTMLElement).closest('a,button,label,.ant-checkbox-wrapper') && void navigate({ to: '/orders/$orderNo', params: { orderNo: row.order_no } }), className: 'm-click-row' })}
                pagination={{ current: data.page, pageSize: data.page_size, total: data.total, showSizeChanger: false, onChange: (page) => void navigate({ search: { ...search, page } }) }}
                columns={[
                  {
                    title: '商品',
                    render: (_, row) => (
                      <div className="m-thumb-cell">
                        <ProductImage image={row.image} alt="" />
                        <div>
                          <p className="vc-cell-title">{row.item_summary}</p>
                          <p className="vc-cell-sub">
                            <Link to="/orders/$orderNo" params={{ orderNo: row.order_no }} className="vc-mono m-sub-link">
                              {row.order_no}
                            </Link>{' '}
                            · 共 {row.quantity} 件
                          </p>
                        </div>
                      </div>
                    ),
                  },
                  { title: '买家', dataIndex: 'buyer_masked', width: 150, render: (v: string) => <span className="m-muted">{v}</span> },
                  { title: '实付', dataIndex: 'pay_cents', width: 110, align: 'right', render: (v: number) => <span className="m-money">{formatCents(v)}</span> },
                  {
                    title: '状态',
                    width: 170,
                    render: (_, row) => (
                      <div className="m-status-cell">
                        <span className="m-row" style={{ gap: 6 }}>
                          <Tag tone={ORDER_STATUS[row.status][1]}>{ORDER_STATUS[row.status][0]}</Tag>
                          {row.aftersale === 'in_progress' && <Tag tone="danger">售后中</Tag>}
                          {row.aftersale === 'refunded' && <Tag>已退款</Tag>}
                          {row.aftersale === 'partially_refunded' && <Tag>部分退款</Tag>}
                        </span>
                        {row.ship_deadline && (
                          <Tooltip title={`发货截止 ${formatTime(row.ship_deadline)}`}>
                            <span className={row.overdue_risk ? 'm-danger-text m-small' : 'm-faint'}>
                              {Date.parse(row.ship_deadline) <= Date.now() ? '已超时' : `${row.overdue_risk ? '即将超时 · ' : ''}剩 ${countdown(row.ship_deadline).text}`}
                            </span>
                          </Tooltip>
                        )}
                      </div>
                    ),
                  },
                  { title: '下单时间', dataIndex: 'created_at', width: 120, render: (v: string) => <span className="m-faint vc-num">{formatTime(v)}</span> },
                ]}
              />
            )
          }
        </QueryBlock>
      </section>
      {shipping && (
        <BatchShipDrawer
          orders={selected}
          onClose={(done) => {
            setShipping(false)
            if (done) setSelected([])
          }}
        />
      )}
    </>
  )
}

type BatchResult = { id: string; ok: boolean; code?: string; message?: string }

function BatchShipDrawer({ orders, onClose }: { orders: MerchantOrderRow[]; onClose: (done: boolean) => void }) {
  const queryClient = useQueryClient()
  const { message } = App.useApp()
  const [carrier, setCarrier] = useState<string>()
  const [waybills, setWaybills] = useState<Record<string, string>>({})
  const [results, setResults] = useState<Record<string, BatchResult>>({})
  const pendingOrders = orders.filter((o) => !results[o.order_no]?.ok)
  const ready = carrier && pendingOrders.every((o) => /^[A-Za-z0-9]{8,20}$/.test((waybills[o.order_no] ?? '').trim()))

  const ship = useWrite(
    (items: { order_no: string; carrier: string; waybill_no: string }[], key) => api<{ results: BatchResult[] }>('/orders/shipments/batch', { method: 'POST', body: { items }, idempotencyKey: key }),
    (data) => {
      const next = { ...results, ...Object.fromEntries(data.results.map((r) => [r.id, r])) }
      setResults(next)
      void queryClient.invalidateQueries({ queryKey: ['orders'] })
      void queryClient.invalidateQueries({ queryKey: ['todos'] })
      void queryClient.invalidateQueries({ queryKey: ['agent-insights'] })
      if (data.results.every((r) => r.ok)) {
        message.success(`已发货 ${data.results.length} 笔`)
        onClose(true)
      }
    },
  )

  return (
    <Drawer
      open
      size="large"
      title={`批量发货 · ${orders.length} 笔`}
      onClose={() => onClose(Object.values(results).some((r) => r.ok))}
      destroyOnHidden
      footer={
        <div className="m-row">
          <span className="m-faint">发货后买家会收到通知，运单号提交后不能撤回。</span>
          <span className="m-gap" />
          <Button
            type="primary"
            disabled={!ready}
            loading={ship.pending}
            onClick={() => void ship.run(pendingOrders.map((o) => ({ order_no: o.order_no, carrier: carrier!, waybill_no: waybills[o.order_no].trim().toUpperCase() })))}
          >
            确认发货 {pendingOrders.length} 笔
          </Button>
        </div>
      }
    >
      <div className="m-row" style={{ marginBottom: 16 }}>
        <span className="m-muted">承运商</span>
        <Select value={carrier} onChange={setCarrier} placeholder="选择承运商" style={{ width: 200 }} options={CARRIERS.map((c) => ({ value: c, label: c }))} />
      </div>
      <WriteNotice state={ship.state} onRetry={ship.retry} />
      <ul className="m-ship-list">
        {orders.map((o) => {
          const result = results[o.order_no]
          return (
            <li key={o.order_no}>
              <div className="m-thumb-cell" style={{ flex: 1 }}>
                <ProductImage image={o.image} alt="" />
                <div>
                  <p className="vc-cell-title">{o.item_summary}</p>
                  <p className="vc-cell-sub vc-mono">{o.order_no}</p>
                </div>
              </div>
              {result?.ok ? (
                <span className="m-success-text">已发货</span>
              ) : (
                <div className="m-ship-input">
                  <Input
                    value={waybills[o.order_no] ?? ''}
                    onChange={(e) => setWaybills({ ...waybills, [o.order_no]: e.target.value })}
                    placeholder="运单号"
                    className="vc-mono"
                    status={result && !result.ok ? 'error' : undefined}
                  />
                  {result && !result.ok && <span className="m-danger-text m-small">{result.message}</span>}
                </div>
              )}
            </li>
          )
        })}
      </ul>
    </Drawer>
  )
}
