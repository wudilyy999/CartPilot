import { useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { ApiError, countdown, formatCents, formatTime } from '@cartpilot/api-client'
import type { AftersaleStatus, AftersaleType, MerchantOrderDetail } from '@cartpilot/contracts'
import { Note, ProductImage, Skeleton, Tag } from '@cartpilot/ui'
import { App, Button, Form, Input, Modal, Select, Timeline } from 'antd'
import { Eye, MessageSquareText, Sparkles, Truck } from 'lucide-react'
import { useState } from 'react'
import { QueryBlock, WriteNotice } from '../../../components/state'
import { api } from '../../../lib/api'
import { useAssistant } from '../../../lib/assistant'
import { AFTERSALE_STATUS, AFTERSALE_TYPE, ORDER_STATUS } from '../../../lib/labels'
import { useCan } from '../../../lib/me'
import { useWrite } from '../../../lib/write'

export type OrderDetail = MerchantOrderDetail & {
  paid_at?: string
  refunded_cents: number
  notes: { text: string; by: string; time: string }[]
  active_aftersale?: { as_no: string; type: AftersaleType; status: AftersaleStatus }
  ship_deadline?: string
  overdue_risk: boolean
  close_reason?: string
  carriers: string[]
}

export const Route = createFileRoute('/_app/orders/$orderNo')({ component: OrderPage })

function OrderPage() {
  const { orderNo } = Route.useParams()
  const detail = useQuery({ queryKey: ['orders', 'detail', orderNo], queryFn: () => api<OrderDetail>(`/orders/${orderNo}`) })
  return (
    <QueryBlock
      query={detail}
      title="订单没能加载出来"
      skeleton={
        <div className="m-stack">
          <Skeleton width={320} height={30} />
          <div className="m-grid-main">
            <Skeleton height={360} radius={18} />
            <Skeleton height={360} radius={18} />
          </div>
        </div>
      }
    >
      {(order) => <Detail order={order} />}
    </QueryBlock>
  )
}

function Detail({ order }: { order: OrderDetail }) {
  const can = useCan()
  const assistant = useAssistant()
  const [shipOpen, setShipOpen] = useState(false)
  const blocked = order.aftersale === 'in_progress' || order.aftersale === 'refunded' || order.active_aftersale?.type === 'refund_only'
  const pastDue = order.ship_deadline !== undefined && Date.parse(order.ship_deadline) <= Date.now()
  const p = order.price

  return (
    <>
      <div className="vc-page-head">
        <div>
          <p className="m-crumb">
            <Link to="/orders" className="vc-link">
              订单
            </Link>{' '}
            / <span className="vc-mono">{order.order_no}</span>
          </p>
          <h1 className="m-row" style={{ gap: 12 }}>
            {ORDER_STATUS[order.status][0]}
            {order.aftersale === 'in_progress' && <Tag tone="danger">售后中</Tag>}
            {order.aftersale === 'refunded' && <Tag>已全额退款</Tag>}
            {order.aftersale === 'partially_refunded' && <Tag>部分退款</Tag>}
          </h1>
          <p>
            下单 {formatTime(order.created_at)}
            {order.paid_at && ` · 付款 ${formatTime(order.paid_at)}`}
            {order.close_reason && ` · ${order.close_reason}`}
          </p>
        </div>
        <div className="vc-page-head__actions">
          {assistant.available && (
            <Button icon={<Sparkles size={15} />} onClick={() => assistant.open(`帮我看看订单 ${order.order_no} 有没有需要注意的地方`, { page: 'order', order_no: order.order_no })}>
              问问助手
            </Button>
          )}
          {order.status === 'paid' && can('orders.ship') && (
            <Button type="primary" icon={<Truck size={15} />} disabled={blocked} onClick={() => setShipOpen(true)}>
              发货
            </Button>
          )}
        </div>
      </div>

      <div className="m-stack" style={{ marginBottom: 20 }}>
        {order.status === 'paid' && order.ship_deadline && (
          <Note tone={order.overdue_risk ? 'danger' : 'neutral'}>
            发货截止 {formatTime(order.ship_deadline)}。{pastDue ? '已超时。' : `剩余 ${countdown(order.ship_deadline).text}。`}
          </Note>
        )}
        {order.active_aftersale && (
          <Note tone="warning">
            <span>
              买家申请了{AFTERSALE_TYPE[order.active_aftersale.type]}（{AFTERSALE_STATUS[order.active_aftersale.status][0]}）。
              {blocked && order.status === 'paid' && '请先处理售后。'}
              {can('aftersale.view') && (
                <Link to="/aftersale/$asNo" params={{ asNo: order.active_aftersale.as_no }} className="vc-link" style={{ marginLeft: 8 }}>
                  去处理
                </Link>
              )}
            </span>
          </Note>
        )}
        {blocked && !order.active_aftersale && order.status === 'paid' && (
          <Note tone="warning">{order.aftersale === 'refunded' ? '订单已退款，请核对售后状态。' : '请先处理订单正在进行的售后。'}</Note>
        )}
      </div>

      <div className="m-grid-main">
        <div className="m-col">
          <section className="vc-panel">
            <div className="vc-panel__head">
              <h2 className="vc-panel__title">商品</h2>
              <span className="vc-panel__hint">交易号 <span className="vc-mono">{order.trade_no}</span></span>
            </div>
            <ul className="m-lines">
              {order.lines.map((line) => (
                <li key={line.id} className="m-line">
                  <ProductImage image={line.image} alt="" />
                  <div className="m-line__main">
                    <p className="vc-cell-title">{line.title}</p>
                    <p className="vc-cell-sub">{line.spec_label}</p>
                  </div>
                  <span className="m-muted vc-num">
                    {formatCents(line.price_cents)} × {line.quantity}
                  </span>
                  <span className="m-money m-line__pay">{formatCents(line.pay_cents)}</span>
                </li>
              ))}
            </ul>
            {order.remark && (
              <div className="m-remark">
                <MessageSquareText size={15} aria-hidden />
                <span>
                  <b>买家留言：</b>
                  {order.remark}
                </span>
              </div>
            )}
          </section>

          <section className="vc-panel">
            <div className="vc-panel__head">
              <h2 className="vc-panel__title">物流</h2>
              {order.shipment && (
                <span className="vc-panel__hint">
                  {order.shipment.carrier} · <span className="vc-mono">{order.shipment.waybill_no}</span>
                </span>
              )}
            </div>
            {order.shipment ? (
              order.shipment.events.length === 0 ? (
                <p className="m-muted">已发货，等待承运商揽收后更新轨迹。</p>
              ) : (
                <Timeline items={order.shipment.events.map((e, i) => ({ color: i === 0 ? 'blue' : 'gray', content: (<><p className={i === 0 ? '' : 'm-muted'}>{e.description}</p><span className="m-faint vc-num">{formatTime(e.time)} · {e.status}</span></>) }))} />
              )
            ) : (
              <p className="m-muted">{order.status === 'paid' ? '还没有发货。' : '无物流信息。'}</p>
            )}
          </section>

          <Notes order={order} />
        </div>

        <div className="m-col">
          <Receiver key={`${order.order_no}:${can('orders.reveal')}`} order={order} />
          <section className="vc-panel">
            <h2 className="vc-panel__title m-panel-gap">金额</h2>
            <dl className="m-amounts">
              <dt>商品金额</dt>
              <dd>{formatCents(p.items_cents)}</dd>
              <dt>店铺优惠</dt>
              <dd>{formatCents(-p.shop_discount_cents)}</dd>
              <dt>平台优惠</dt>
              <dd>{formatCents(-p.platform_discount_cents)}</dd>
              <dt>运费</dt>
              <dd>{formatCents(p.shipping_cents)}</dd>
              <dt className="is-total">买家实付</dt>
              <dd className="is-total">{formatCents(p.payable_cents)}</dd>
            </dl>
            <dl className="m-amounts m-amounts--sub">
              <dt>平台补贴</dt>
              <dd>{formatCents(p.platform_subsidy_cents, { sign: true })}</dd>
              <dt>平台佣金</dt>
              <dd>{formatCents(-p.commission_cents)}</dd>
              {order.refunded_cents > 0 && (
                <>
                  <dt>已退款</dt>
                  <dd>{formatCents(-order.refunded_cents)}</dd>
                </>
              )}
              <dt className="is-total">预计结算</dt>
              <dd className="is-total">{formatCents(p.settle_cents)}</dd>
            </dl>
            <p className="m-faint" style={{ marginTop: 12 }}>
              金额由平台计算；确认收货后进入待结算，按结算周期转入可提现。
            </p>
          </section>
          <section className="vc-panel">
            <h2 className="vc-panel__title m-panel-gap">进度</h2>
            <Timeline items={order.timeline.slice().reverse().map((t, i) => ({ color: i === 0 ? 'blue' : 'gray', content: (<><p>{ORDER_STATUS[t.status][0]}</p><span className="m-faint vc-num">{formatTime(t.time)}</span></>) }))} />
          </section>
        </div>
      </div>
      {shipOpen && <ShipModal order={order} onClose={() => setShipOpen(false)} />}
    </>
  )
}

function ShipModal({ order, onClose }: { order: OrderDetail; onClose: () => void }) {
  const queryClient = useQueryClient()
  const { message } = App.useApp()
  const [form] = Form.useForm<{ carrier: string; waybill_no: string }>()
  const ship = useWrite(
    (input: { carrier: string; waybill_no: string }, key) => api<OrderDetail>(`/orders/${order.order_no}/shipment`, { method: 'POST', body: input, idempotencyKey: key }),
    (result) => {
      queryClient.setQueryData(['orders', 'detail', order.order_no], result)
      void queryClient.invalidateQueries({ queryKey: ['orders'] })
      void queryClient.invalidateQueries({ queryKey: ['todos'] })
      void queryClient.invalidateQueries({ queryKey: ['agent-insights'] })
      message.success('已发货，买家会收到物流通知')
      onClose()
    },
  )
  const blocked = ship.state.status === 'error' && ship.state.error instanceof ApiError && ship.state.error.code === 'AFTERSALE_IN_PROGRESS'
  return (
    <Modal
      open
      title="发货"
      okText="确认发货"
      onCancel={onClose}
      confirmLoading={ship.pending}
      okButtonProps={{ disabled: blocked }}
      onOk={() => void form.validateFields().then((v) => ship.run({ carrier: v.carrier, waybill_no: v.waybill_no.trim().toUpperCase() }))}
      destroyOnHidden
    >
      <p className="m-muted" style={{ marginBottom: 16 }}>
        发货后买家会收到通知，运单号提交后不能撤回。买家 10 天内未确认收货将自动确认。
      </p>
      <Form form={form} layout="vertical" requiredMark={false} disabled={ship.pending}>
        <Form.Item name="carrier" label="承运商" rules={[{ required: true, message: '请选择承运商' }]}>
          <Select placeholder="选择承运商" options={order.carriers.map((c) => ({ value: c, label: c }))} />
        </Form.Item>
        <Form.Item name="waybill_no" label="运单号" rules={[{ required: true, message: '请填写运单号' }, { pattern: /^\s*[A-Za-z0-9]{8,20}\s*$/, message: '运单号为 8–20 位字母或数字' }]}>
          <Input className="vc-mono" placeholder="例如 SF1234567890" />
        </Form.Item>
      </Form>
      <WriteNotice state={ship.state} onRetry={ship.retry} />
    </Modal>
  )
}

function Receiver({ order }: { order: OrderDetail }) {
  const can = useCan()
  const { modal } = App.useApp()
  const [full, setFull] = useState<{ name: string; phone: string; address: string; remaining_today: number }>()
  const reveal = useWrite((_: string, key) => api<NonNullable<typeof full>>(`/orders/${order.order_no}/receiver-reveal`, { method: 'POST', idempotencyKey: key }), setFull)
  const allowed = can('orders.reveal')
  const visible = allowed ? full : undefined

  return (
    <section className="vc-panel">
      <div className="vc-panel__head">
        <h2 className="vc-panel__title">收货信息</h2>
        {allowed && !visible && (
          <Button
            size="small"
            type="text"
            icon={<Eye size={14} />}
            loading={reveal.pending}
            onClick={() =>
              modal.confirm({
                title: '查看完整收货信息？',
                content: '查看记录会写入审计日志（含你的账号与时间），每人每天最多 50 次。仅用于发货与售后联系，不得外传。',
                okText: '查看',
                onOk: () => reveal.run(order.order_no),
              })
            }
          >
            查看完整
          </Button>
        )}
      </div>
      <dl className="m-dl m-dl--compact">
        <dt>收货人</dt>
        <dd>{visible?.name ?? order.receiver.name}</dd>
        <dt>手机号</dt>
        <dd className="vc-num">{visible?.phone ?? order.receiver.phone_masked}</dd>
        <dt>地址</dt>
        <dd>{visible?.address ?? order.receiver.address_masked}</dd>
      </dl>
      {visible && <p className="m-faint" style={{ marginTop: 10 }}>已记录本次查看，今天还可查看 {visible.remaining_today} 次。</p>}
      <WriteNotice state={reveal.state} onRetry={reveal.retry} />
    </section>
  )
}

function Notes({ order }: { order: OrderDetail }) {
  const queryClient = useQueryClient()
  const [text, setText] = useState('')
  const add = useWrite(
    (input: string, key) => api<{ notes: OrderDetail['notes'] }>(`/orders/${order.order_no}/notes`, { method: 'POST', body: { text: input }, idempotencyKey: key }),
    ({ notes }) => {
      queryClient.setQueryData<OrderDetail>(['orders', 'detail', order.order_no], (prev) => prev && { ...prev, notes })
      setText('')
    },
  )
  return (
    <section className="vc-panel">
      <div className="vc-panel__head">
        <h2 className="vc-panel__title">商家备注</h2>
        <span className="vc-panel__hint">仅店铺员工可见</span>
      </div>
      {order.notes.length > 0 && (
        <ul className="m-notes">
          {order.notes.map((n, i) => (
            <li key={i}>
              <p>{n.text}</p>
              <span className="m-faint">
                {n.by} · {formatTime(n.time)}
              </span>
            </li>
          ))}
        </ul>
      )}
      <div className="m-row" style={{ alignItems: 'flex-start' }}>
        <Input.TextArea value={text} onChange={(e) => setText(e.target.value)} rows={2} maxLength={200} placeholder="例如：买家电话确认改为周末送达" disabled={add.pending} />
        <Button onClick={() => void add.run(text.trim())} disabled={!text.trim()} loading={add.pending}>
          添加
        </Button>
      </div>
      <WriteNotice state={add.state} onRetry={add.retry} />
    </section>
  )
}
