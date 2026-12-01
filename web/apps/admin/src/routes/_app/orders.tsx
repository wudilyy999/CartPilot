import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatCents, formatTime } from '@cartpilot/api-client'
import type { AdminOrderRow, OrderStatus } from '@cartpilot/contracts'
import { ProductImage, Tag } from '@cartpilot/ui'
import { Button, DatePicker, Drawer, Form, Input, Select, Table, Timeline } from 'antd'
import type { Dayjs } from 'dayjs'
import { useState } from 'react'
import { Block, PageHead, Panel } from '../../components/Block'
import { api, type Paged } from '../../lib/api'
import { ORDER_STATUS } from '../../lib/format'

export const Route = createFileRoute('/_app/orders')({ component: OrdersPage })

interface OrderDetail {
  order_no: string
  trade_no: string
  shop_name: string
  buyer_masked: string
  status: OrderStatus
  lines: { title: string; image: string; spec_label: string; price_cents: number; quantity: number; pay_cents: number; refunded_cents: number }[]
  items_cents: number
  discount_cents: number
  platform_subsidy_cents: number
  shipping_cents: number
  pay_cents: number
  commission_cents?: number
  region?: string
  created_at: string
  timeline: { status: OrderStatus; time: string }[]
  shipment?: { carrier: string; waybill_no: string }
  aftersales?: { as_no: string; status: string; amount_cents: number }[]
  aftersale_status?: 'none' | 'in_progress' | 'partially_refunded' | 'refunded'
}

interface Filters {
  order_no?: string
  buyer_phone?: string
  shop_id?: string
  range?: [Dayjs, Dayjs]
}

const TONE: Record<OrderStatus, 'accent' | 'success' | 'neutral' | 'deal'> = { pending_payment: 'deal', paid: 'accent', shipped: 'accent', completed: 'success', closed: 'neutral' }

function OrdersPage() {
  const [filters, setFilters] = useState<Filters>({})
  const [page, setPage] = useState(1)
  const [openNo, setOpenNo] = useState<string>()
  const query = useQuery({
    queryKey: ['orders', filters, page],
    queryFn: () =>
      api<Paged<AdminOrderRow> & { shops?: { id: string; name: string }[] }>('/orders', {
        query: { order_no: filters.order_no, buyer_phone: filters.buyer_phone, shop_id: filters.shop_id, from: filters.range?.[0].startOf('day').toISOString(), to: filters.range?.[1].endOf('day').toISOString(), page },
      }),
  })
  const advancedSearch = !!query.data && !query.data.degraded?.some((source) => source === 'order_index' || source === 'order_platform_search')

  return (
    <>
      <PageHead title="订单检索" description="按完整订单号核对订单，详情展示脱敏后的信息。" />
      <Form<Filters> layout="inline" className="adm-toolbar" onFinish={(v) => { setFilters(advancedSearch ? v : { order_no: v.order_no }); setPage(1) }}>
        <Form.Item name="order_no"><Input aria-label="订单号" placeholder="订单号" allowClear style={{ width: 210 }} /></Form.Item>
        {advancedSearch && (
          <>
            <Form.Item name="buyer_phone" rules={[{ pattern: /^1\d{10}$/, message: '请输入完整的 11 位手机号' }]}><Input aria-label="买家手机号" placeholder="买家手机号（完整 11 位）" allowClear style={{ width: 210 }} /></Form.Item>
            <Form.Item name="shop_id"><Select aria-label="店铺" placeholder="全部店铺" allowClear style={{ width: 180 }} options={query.data?.shops?.map((s) => ({ value: s.id, label: s.name }))} /></Form.Item>
            <Form.Item name="range"><DatePicker.RangePicker aria-label="下单时间范围" /></Form.Item>
          </>
        )}
        <Button type="primary" htmlType="submit">检索</Button>
      </Form>
      <Panel flush>
        <Block query={query} rows={8} empty={{ when: (d) => d.items.length === 0, title: filters.order_no ? '没有找到订单' : '输入订单号检索', body: advancedSearch ? '检查订单号或手机号是否完整，或放宽时间范围。' : '运营主库支持完整订单号。' }}>
          {(d) => (
            <Table
              rowKey="order_no"
              dataSource={d.items}
              onRow={(r) => ({ onClick: () => setOpenNo(r.order_no), style: { cursor: 'pointer' } })}
              pagination={{ current: page, pageSize: d.page_size, total: d.total, onChange: setPage, showSizeChanger: false, showTotal: (t) => `共 ${t} 单` }}
              columns={[
                { title: '订单号', dataIndex: 'order_no', render: (v: string) => <span className="vc-mono">{v}</span> },
                { title: '买家', dataIndex: 'buyer_masked', render: (v: string) => <span className="adm-num">{v}</span> },
                { title: '店铺', dataIndex: 'shop_name' },
                { title: '实付', dataIndex: 'pay_cents', align: 'right', render: (v: number) => <span className="adm-num">{formatCents(v)}</span> },
                { title: '下单时间', dataIndex: 'created_at', render: (v: string) => <span className="adm-num adm-muted">{formatTime(v)}</span> },
                { title: '状态', dataIndex: 'status', align: 'right', render: (v: OrderStatus) => <Tag tone={TONE[v]}>{ORDER_STATUS[v]}</Tag> },
              ]}
            />
          )}
        </Block>
      </Panel>
      <Drawer open={!!openNo} onClose={() => setOpenNo(undefined)} size={600} title="订单详情（只读）" destroyOnHidden>
        {openNo && <OrderDetailView orderNo={openNo} />}
      </Drawer>
    </>
  )
}

function OrderDetailView({ orderNo }: { orderNo: string }) {
  const query = useQuery({ queryKey: ['order', orderNo], queryFn: () => api<OrderDetail>(`/orders/${orderNo}`) })
  return (
    <Block query={query} rows={8}>
      {(o) => (
        <>
          <div className="adm-row" style={{ justifyContent: 'space-between' }}>
            <div>
              <p className="vc-mono">{o.order_no}</p>
              <p className="adm-faint">交易号 {o.trade_no} · {formatTime(o.created_at)}</p>
            </div>
            <Tag tone={TONE[o.status]}>{ORDER_STATUS[o.status]}</Tag>
          </div>
          <section className="adm-section">
            <h3 className="adm-section__title">商品</h3>
            {o.lines.map((l) => (
              <div key={l.title + l.spec_label} className="adm-row" style={{ marginBottom: 12 }}>
                <ProductImage image={l.image} alt="" className="adm-thumb adm-thumb--lg" />
                <div style={{ flex: 1 }}>
                  <p className="vc-cell-title">{l.title}</p>
                  <p className="vc-cell-sub">{l.spec_label} · {formatCents(l.price_cents)} × {l.quantity}</p>
                  {l.refunded_cents > 0 && <p className="vc-cell-sub adm-bad">已退 {formatCents(l.refunded_cents)}</p>}
                </div>
                <span className="adm-num">{formatCents(l.pay_cents)}</span>
              </div>
            ))}
          </section>
          <section className="adm-section">
            <h3 className="adm-section__title">金额（服务端结算结果）</h3>
            <dl className="adm-kv">
              <dt>商品金额</dt><dd className="adm-num">{formatCents(o.items_cents)}</dd>
              <dt>优惠</dt><dd className="adm-num">{formatCents(-o.discount_cents)}</dd>
              <dt>其中平台补贴</dt><dd className="adm-num">{formatCents(o.platform_subsidy_cents)}</dd>
              <dt>运费</dt><dd className="adm-num">{formatCents(o.shipping_cents)}</dd>
              <dt>实付</dt><dd className="adm-num"><strong>{formatCents(o.pay_cents)}</strong></dd>
              {o.commission_cents !== undefined && <><dt>平台佣金</dt><dd className="adm-num">{formatCents(o.commission_cents)}</dd></>}
            </dl>
          </section>
          <section className="adm-section">
            <h3 className="adm-section__title">买家与履约</h3>
            <dl className="adm-kv">
              <dt>店铺</dt><dd>{o.shop_name}</dd>
              <dt>买家</dt><dd>{o.buyer_masked}{o.region && ` · ${o.region}`}</dd>
              {o.shipment && <><dt>物流</dt><dd>{o.shipment.carrier} <span className="vc-mono">{o.shipment.waybill_no}</span></dd></>}
              {!!o.aftersales?.length && <><dt>售后单</dt><dd>{o.aftersales.map((a) => <p key={a.as_no}><span className="vc-mono">{a.as_no}</span> · {formatCents(a.amount_cents)}</p>)}</dd></>}
              {o.aftersale_status && o.aftersale_status !== 'none' && (
                <><dt>售后状态</dt><dd>{{ in_progress: '处理中', partially_refunded: '部分退款', refunded: '已退款' }[o.aftersale_status]}</dd></>
              )}
            </dl>
          </section>
          <section className="adm-section">
            <h3 className="adm-section__title">状态流转</h3>
            <Timeline items={o.timeline.map((t) => ({ title: ORDER_STATUS[t.status], content: <span className="adm-faint">{formatTime(t.time)}</span> }))} />
          </section>
        </>
      )}
    </Block>
  )
}
