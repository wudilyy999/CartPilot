import { keepPreviousData, useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { formatTime } from '@cartpilot/api-client'
import type { CursorPage, InventoryRow, PagedList, StockLedgerEntry } from '@cartpilot/contracts'
import { ErrorState, ProductImage } from '@cartpilot/ui'
import { App, Button, Drawer, Form, Input, InputNumber, Modal, Radio, Segmented, Table } from 'antd'
import { clsx } from 'clsx'
import { useState } from 'react'
import { MerchantInsights } from '../../components/MerchantInsights'
import { Empty, QueryBlock, TableSkeleton, WriteNotice } from '../../components/state'
import { api } from '../../lib/api'
import { useCan } from '../../lib/me'
import { useWrite } from '../../lib/write'

export const Route = createFileRoute('/_app/inventory')({
  validateSearch: (search: Record<string, unknown>): { low_only?: 1; q?: string; page?: number } => ({
    low_only: search.low_only === 1 || search.low_only === '1' ? 1 : undefined,
    q: typeof search.q === 'string' && search.q ? search.q : undefined,
    page: Number(search.page) > 1 ? Number(search.page) : undefined,
  }),
  component: Inventory,
})

const BIZ: Record<StockLedgerEntry['biz_type'], string> = {
  order_reserve: '下单预占',
  order_release: '取消释放',
  order_confirm: '支付扣减',
  adjust: '手工调整',
  flash_allocate: '秒杀划拨',
  aftersale_return: '退货入库',
}

function Inventory() {
  const search = Route.useSearch()
  const navigate = useNavigate({ from: Route.fullPath })
  const can = useCan()
  const [adjusting, setAdjusting] = useState<InventoryRow>()
  const [threshold, setThreshold] = useState<InventoryRow>()
  const [ledger, setLedger] = useState<InventoryRow>()
  const list = useQuery({
    queryKey: ['inventory', search],
    queryFn: () => api<PagedList<InventoryRow> & { low_count: number }>('/inventory', { query: { ...search, page_size: 20 } }),
    placeholderData: keepPreviousData,
  })

  return (
    <>
      <div className="vc-page-head">
        <div>
          <h1>库存</h1>
          <p>可售为买家可以下单的数量；预占为已下单未支付；已售为已支付。入库与调整都会记入流水。</p>
        </div>
      </div>
      <MerchantInsights page="inventory" />
      <section className="vc-panel m-panel-flush">
        <div className="m-toolbar">
          <Segmented
            value={search.low_only ? 'low' : 'all'}
            onChange={(value) => void navigate({ search: { q: search.q, low_only: value === 'low' ? 1 : undefined } })}
            options={[
              { value: 'all', label: '全部规格' },
              { value: 'low', label: `库存预警${list.data ? ` ${list.data.low_count}` : ''}` },
            ]}
          />
          <Input.Search allowClear defaultValue={search.q} placeholder="商品标题或规格编码" aria-label="搜索库存" style={{ width: 280 }} onSearch={(q) => void navigate({ search: { low_only: search.low_only, q: q || undefined } })} />
        </div>
        <QueryBlock query={list} skeleton={<TableSkeleton />}>
          {(data) =>
            data.items.length === 0 ? (
              search.low_only ? (
                <Empty title="没有低于预警的规格" body="所有在售规格的可售库存都高于预警阈值。" />
              ) : (
                <Empty title="没有符合条件的规格" action={<Button onClick={() => void navigate({ search: {} })}>清除筛选</Button>} />
              )
            ) : (
              <Table<InventoryRow>
                rowKey="sku_id"
                dataSource={data.items}
                pagination={{ current: data.page, pageSize: data.page_size, total: data.total, showSizeChanger: false, onChange: (page) => void navigate({ search: { ...search, page } }) }}
                columns={[
                  {
                    title: '商品规格',
                    render: (_, row) => (
                      <div className="m-thumb-cell">
                        <ProductImage image={row.image} alt="" />
                        <div>
                          <p className="vc-cell-title">{row.title}</p>
                          <p className="vc-cell-sub">
                            {row.spec_label} · <span className="vc-mono">{row.sku_id}</span>
                          </p>
                        </div>
                      </div>
                    ),
                  },
                  {
                    title: '可售',
                    dataIndex: 'available',
                    width: 110,
                    align: 'right',
                    render: (v: number, row) => <span className={clsx('vc-num m-stock', v <= row.alert_threshold && 'is-low', v === 0 && 'is-zero')}>{v}</span>,
                  },
                  { title: '预占', dataIndex: 'reserved', width: 90, align: 'right', render: (v: number) => <span className="vc-num m-muted">{v}</span> },
                  { title: '已售', dataIndex: 'sold', width: 90, align: 'right', render: (v: number) => <span className="vc-num m-muted">{v}</span> },
                  {
                    title: '预警阈值',
                    dataIndex: 'alert_threshold',
                    width: 110,
                    align: 'right',
                    render: (v: number, row) =>
                      can('inventory.adjust') ? (
                        <button type="button" className="m-link-btn vc-num" onClick={() => setThreshold(row)}>
                          {v}
                        </button>
                      ) : (
                        <span className="vc-num">{v}</span>
                      ),
                  },
                  {
                    title: '',
                    width: 140,
                    align: 'right',
                    render: (_, row) => (
                      <span className="m-actions">
                        {can('inventory.adjust') && (
                          <button type="button" className="vc-link m-link-btn" onClick={() => setAdjusting(row)}>
                            调整
                          </button>
                        )}
                        <button type="button" className="vc-link m-link-btn" onClick={() => setLedger(row)}>
                          流水
                        </button>
                      </span>
                    ),
                  },
                ]}
              />
            )
          }
        </QueryBlock>
      </section>
      {adjusting && <AdjustModal row={adjusting} onClose={() => setAdjusting(undefined)} />}
      {threshold && <ThresholdModal row={threshold} onClose={() => setThreshold(undefined)} />}
      <LedgerDrawer row={ledger} onClose={() => setLedger(undefined)} />
    </>
  )
}

function AdjustModal({ row, onClose }: { row: InventoryRow; onClose: () => void }) {
  const queryClient = useQueryClient()
  const { message } = App.useApp()
  const [form] = Form.useForm<{ direction: 'in' | 'out'; quantity: number; reason: string }>()
  const direction = Form.useWatch('direction', form)
  const adjust = useWrite(
    (input: { sku_id: string; delta: number; reason: string }, key) => api<{ item: InventoryRow }>('/inventory/adjustments', { method: 'POST', body: input, idempotencyKey: key }),
    ({ item }) => {
      message.success(`已调整，当前可售 ${item.available}`)
      void queryClient.invalidateQueries({ queryKey: ['inventory'] })
      void queryClient.invalidateQueries({ queryKey: ['ledger', row.sku_id] })
      void queryClient.invalidateQueries({ queryKey: ['todos'] })
      void queryClient.invalidateQueries({ queryKey: ['agent-insights'] })
      onClose()
    },
  )
  return (
    <Modal
      open
      title="调整库存"
      okText="确认调整"
      onCancel={onClose}
      confirmLoading={adjust.pending}
      onOk={() => void form.validateFields().then((v) => adjust.run({ sku_id: row.sku_id, delta: v.direction === 'in' ? v.quantity : -v.quantity, reason: v.reason.trim() }))}
      destroyOnHidden
    >
      <p className="m-muted" style={{ marginBottom: 16 }}>
        {row.title} · {row.spec_label}，当前可售 <b className="vc-num">{row.available}</b>
      </p>
      <Form form={form} layout="vertical" requiredMark={false} initialValues={{ direction: 'in' }} disabled={adjust.pending}>
        <Form.Item name="direction">
          <Radio.Group optionType="button" options={[{ value: 'in', label: '入库（增加）' }, { value: 'out', label: '出库（减少）' }]} />
        </Form.Item>
        <Form.Item name="quantity" label="数量" rules={[{ required: true, message: '请填写数量' }]} extra={direction === 'out' ? `最多减少 ${row.available} 件；已预占的库存不能调整。` : undefined}>
          <InputNumber min={1} max={direction === 'out' ? row.available : 999999} precision={0} style={{ width: '100%' }} />
        </Form.Item>
        <Form.Item name="reason" label="原因" rules={[{ required: true, whitespace: true, message: '请填写调整原因，会记入库存流水' }]}>
          <Input maxLength={100} placeholder="例如：采购入库 PO-1108、盘点差异、破损报废" />
        </Form.Item>
      </Form>
      <WriteNotice state={adjust.state} onRetry={adjust.retry} />
    </Modal>
  )
}

function ThresholdModal({ row, onClose }: { row: InventoryRow; onClose: () => void }) {
  const queryClient = useQueryClient()
  const [value, setValue] = useState<number | null>(row.alert_threshold)
  const save = useWrite(
    (input: number, key) => api<InventoryRow>(`/inventory/${row.sku_id}/alert-threshold`, { method: 'PUT', body: { alert_threshold: input }, idempotencyKey: key }),
    () => {
      void queryClient.invalidateQueries({ queryKey: ['inventory'] })
      void queryClient.invalidateQueries({ queryKey: ['todos'] })
      void queryClient.invalidateQueries({ queryKey: ['agent-insights'] })
      onClose()
    },
  )
  return (
    <Modal open title="预警阈值" okText="保存" onCancel={onClose} confirmLoading={save.pending} okButtonProps={{ disabled: value === null }} onOk={() => void save.run(value!)} destroyOnHidden>
      <p className="m-muted" style={{ marginBottom: 16 }}>
        {row.title} · {row.spec_label}。可售库存不高于阈值时，在工作台与菜单上提醒。
      </p>
      <InputNumber min={0} max={99999} precision={0} value={value} onChange={setValue} style={{ width: '100%' }} addonAfter="件" />
      <WriteNotice state={save.state} onRetry={save.retry} />
    </Modal>
  )
}

function LedgerDrawer({ row, onClose }: { row?: InventoryRow; onClose: () => void }) {
  const ledger = useInfiniteQuery({
    queryKey: ['ledger', row?.sku_id],
    queryFn: ({ pageParam }) => api<CursorPage<StockLedgerEntry>>(`/inventory/${row!.sku_id}/ledger`, { query: { cursor: pageParam } }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.has_more ? last.next_cursor : undefined),
    enabled: Boolean(row),
  })
  const items = ledger.data?.pages.flatMap((p) => p.items) ?? []
  return (
    <Drawer open={Boolean(row)} onClose={onClose} size="large" title={row ? `库存流水 · ${row.spec_label}` : ''} destroyOnHidden>
      {row && <p className="m-muted" style={{ marginBottom: 12 }}>{row.title}</p>}
      {ledger.isPending ? (
        <TableSkeleton media={false} rows={5} />
      ) : ledger.isError ? (
        <ErrorState error={ledger.error} onRetry={() => void ledger.refetch()} />
      ) : items.length === 0 ? (
        <Empty title="还没有流水" body="下单、取消、调整、秒杀划拨与退货入库都会记录在这里。" />
      ) : (
        <>
          <Table<StockLedgerEntry>
            rowKey="id"
            size="small"
            pagination={false}
            dataSource={items}
            columns={[
              { title: '时间', dataIndex: 'time', width: 110, render: (v: string) => <span className="vc-num m-muted">{formatTime(v)}</span> },
              {
                title: '业务',
                render: (_, e) => (
                  <>
                    <p>{BIZ[e.biz_type]}</p>
                    <p className="vc-cell-sub">{e.reason ?? <span className="vc-mono">{e.biz_no}</span>}</p>
                  </>
                ),
              },
              { title: '可售', dataIndex: 'delta_available', width: 70, align: 'right', render: (v: number) => <Delta value={v} /> },
              { title: '预占', dataIndex: 'delta_reserved', width: 70, align: 'right', render: (v: number) => <Delta value={v} /> },
              { title: '操作人', dataIndex: 'operator', width: 90, render: (v: string) => <span className="m-muted">{v}</span> },
            ]}
          />
          {ledger.hasNextPage && (
            <div className="m-more">
              <Button type="text" loading={ledger.isFetchingNextPage} onClick={() => void ledger.fetchNextPage()}>
                加载更多
              </Button>
            </div>
          )}
        </>
      )}
    </Drawer>
  )
}

function Delta({ value }: { value: number }) {
  if (value === 0) return <span className="m-faint">—</span>
  return <span className={clsx('vc-num', value > 0 ? 'm-success-text' : 'm-danger-text')}>{value > 0 ? `+${value}` : value}</span>
}
