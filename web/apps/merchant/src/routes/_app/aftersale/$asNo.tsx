import { useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { ApiError, countdown, formatCents, formatTime } from '@cartpilot/api-client'
import type { AftersaleAdvice, MerchantAftersaleRow, OrderStatus } from '@cartpilot/contracts'
import { Note, ProductImage, Skeleton, Tag } from '@cartpilot/ui'
import { App, Button, Input, Modal, Radio, Timeline } from 'antd'
import { clsx } from 'clsx'
import { Sparkles } from 'lucide-react'
import { useState } from 'react'
import { ReturnInspection } from '../../../components/ReturnInspection'
import { QueryBlock, WriteNotice } from '../../../components/state'
import { api } from '../../../lib/api'
import { useAssistant } from '../../../lib/assistant'
import { AFTERSALE_STATUS, AFTERSALE_TYPE, ORDER_STATUS } from '../../../lib/labels'
import { useCan } from '../../../lib/me'
import { useWrite } from '../../../lib/write'

type Action = 'approve_refund' | 'approve_return' | 'reject' | 'confirm_return'
type Detail = MerchantAftersaleRow & {
  description?: string
  quantity: number
  line: { title: string; image: string; spec_label: string; price_cents: number; quantity: number; pay_cents: number }
  order_status?: OrderStatus
  return_address?: string
  return_waybill?: string
  merchant_claim?: string
  ruling?: string
  logs: { time: string; actor: 'buyer' | 'merchant' | 'platform' | 'system' | 'carrier'; action: string; note?: string }[]
  actions: Action[]
}
type ReturnAddress = { id: string; receiver: string; phone: string; region: string; detail: string; is_default: boolean }

const ACTOR = { buyer: '买家', merchant: '商家', platform: '平台', system: '系统', carrier: '承运商' }
const RECOMMEND: Record<AftersaleAdvice['recommendation'], [string, string]> = { approve: ['建议同意', 'is-approve'], reject: ['建议拒绝', 'is-reject'], negotiate: ['建议先协商', 'is-negotiate'] }

export const Route = createFileRoute('/_app/aftersale/$asNo')({ component: AftersalePage })

function AftersalePage() {
  const { asNo } = Route.useParams()
  const detail = useQuery({ queryKey: ['aftersales', 'detail', asNo], queryFn: () => api<Detail>(`/aftersales/${asNo}`) })
  return (
    <QueryBlock
      query={detail}
      title="售后单没能加载出来"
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
      {(data) => <AftersaleDetail detail={data} />}
    </QueryBlock>
  )
}

function AftersaleDetail({ detail }: { detail: Detail }) {
  const can = useCan()
  const assistant = useAssistant()
  const queryClient = useQueryClient()
  const { modal, message } = App.useApp()
  const [rejecting, setRejecting] = useState(false)
  const [approving, setApproving] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const decide = can('aftersale.decide')

  const done = (result: Detail, text: string) => {
    queryClient.setQueryData(['aftersales', 'detail', detail.as_no], result)
    void queryClient.invalidateQueries({ queryKey: ['aftersales'] })
    void queryClient.invalidateQueries({ queryKey: ['todos'] })
    void queryClient.invalidateQueries({ queryKey: ['agent-insights'] })
    void queryClient.invalidateQueries({ queryKey: ['orders'] })
    message.success(text)
  }
  const approve = useWrite(
    (input: { return_address_id?: string }, key) => api<Detail>(`/aftersales/${detail.as_no}/approve`, { method: 'POST', body: input, idempotencyKey: key }),
    (result) => {
      setApproving(false)
      done(result, detail.type === 'refund_only' ? '已同意退款，款项将原路退回买家' : '已同意退货，买家会收到退货地址')
    },
  )
  const confirm = useWrite(
    (restock: boolean, key) => api<Detail>(`/aftersales/${detail.as_no}/confirm-return`, { method: 'POST', body: { restock }, idempotencyKey: key }),
    (result) => { setConfirming(false); done(result, '已确认收货，退款已受理') },
  )

  const deadline = detail.deadline_at && countdown(detail.deadline_at)
  return (
    <>
      <div className="vc-page-head">
        <div>
          <p className="m-crumb">
            <Link to="/aftersale" className="vc-link">
              售后
            </Link>{' '}
            / <span className="vc-mono">{detail.as_no}</span>
          </p>
          <h1 className="m-row" style={{ gap: 12 }}>
            {AFTERSALE_TYPE[detail.type]}
            <Tag tone={AFTERSALE_STATUS[detail.status][1]}>{AFTERSALE_STATUS[detail.status][0]}</Tag>
          </h1>
          <p>
            申请于 {formatTime(detail.created_at)}
            {deadline && (
              <span className={deadline.total < 12 * 3600 ? 'm-danger-text' : ''}>
                {' '}
                · {deadline.total === 0 ? '已到处理截止时间' : `剩 ${deadline.text} 需处理，逾期按平台规则自动处理`}
              </span>
            )}
          </p>
        </div>
        {decide && detail.actions.length > 0 && (
          <div className="vc-page-head__actions">
            {detail.actions.includes('reject') && (
              <Button danger onClick={() => setRejecting(true)}>
                拒绝
              </Button>
            )}
            {detail.actions.includes('approve_refund') && (
              <Button
                type="primary"
                loading={approve.pending}
                onClick={() =>
                  modal.confirm({
                    title: `同意退款 ${formatCents(detail.amount_cents)}？`,
                    content: '款项将原路退回买家，从待结算或可提现余额中扣除，操作后不可撤销。',
                    okText: '同意退款',
                    onOk: () => approve.run({}),
                  })
                }
              >
                同意退款
              </Button>
            )}
            {detail.actions.includes('approve_return') && (
              <Button type="primary" onClick={() => setApproving(true)}>
                同意退货
              </Button>
            )}
            {detail.actions.includes('confirm_return') && (
              <Button
                type="primary"
                loading={confirm.pending}
                onClick={() => setConfirming(true)}
              >
                确认收货并退款
              </Button>
            )}
          </div>
        )}
      </div>

      <div className="m-stack" style={{ marginBottom: 20 }}>
        <WriteNotice state={approve.state.status !== 'idle' && !approving ? approve.state : confirm.state} onRetry={approve.state.status !== 'idle' ? approve.retry : confirm.retry} />
        {detail.ruling && <Note tone="info">平台裁决：{detail.ruling}</Note>}
      </div>

      <div className="m-grid-main">
        <div className="m-col">
          <section className="vc-panel">
            <div className="vc-panel__head">
              <h2 className="vc-panel__title">申请内容</h2>
              <Link to="/orders/$orderNo" params={{ orderNo: detail.order_no }} className="vc-link m-small-link">
                订单 <span className="vc-mono">{detail.order_no}</span>{detail.order_status && ` · ${ORDER_STATUS[detail.order_status][0]}`}
              </Link>
            </div>
            <div className="m-line">
              <ProductImage image={detail.line.image} alt="" />
              <div className="m-line__main">
                <p className="vc-cell-title">{detail.line.title}</p>
                <p className="vc-cell-sub">
                  {detail.line.spec_label} · 购买 {detail.line.quantity} 件，实付 {formatCents(detail.line.pay_cents)}
                </p>
              </div>
            </div>
            <dl className="m-dl" style={{ marginTop: 16 }}>
              <dt>退款金额</dt>
              <dd className="m-money" style={{ fontWeight: 600 }}>
                {formatCents(detail.amount_cents)}（{detail.quantity} 件{detail.shipping_refund_cents ? `，含运费 ${formatCents(detail.shipping_refund_cents)}` : ''}）
              </dd>
              <dt>原因</dt>
              <dd>{detail.reason}</dd>
              {detail.description && (
                <>
                  <dt>买家说明</dt>
                  <dd>{detail.description}</dd>
                </>
              )}
              {detail.return_address && (
                <>
                  <dt>退货地址</dt>
                  <dd>{detail.return_address}</dd>
                </>
              )}
              {detail.return_waybill && (
                <>
                  <dt>退货运单</dt>
                  <dd className="vc-mono">{detail.return_waybill}</dd>
                </>
              )}
              {detail.merchant_claim && (
                <>
                  <dt>商家说明</dt>
                  <dd>{detail.merchant_claim}</dd>
                </>
              )}
            </dl>
          </section>
          <section className="vc-panel">
            <h2 className="vc-panel__title m-panel-gap">协商记录</h2>
            <Timeline
              items={detail.logs
                .slice()
                .reverse()
                .map((log, i) => ({
                  color: i === 0 ? 'blue' : 'gray',
                  content: (
                    <>
                      <p>
                        <b className="m-actor">{ACTOR[log.actor]}</b>
                        {log.action}
                      </p>
                      {log.note && <p className="m-muted">{log.note}</p>}
                      <span className="m-faint vc-num">{formatTime(log.time)}</span>
                    </>
                  ),
                }))}
            />
          </section>
        </div>
        <div className="m-col">
          <Advice asNo={detail.as_no} status={detail.status} onAsk={assistant.available ? () => assistant.open(`售后单 ${detail.as_no} 应该怎么处理？`, { page: 'aftersale', as_no: detail.as_no, order_no: detail.order_no }) : undefined} />
        </div>
      </div>
      {confirming && (
        <ReturnInspection amount={detail.amount_cents} state={confirm.state} onCancel={() => setConfirming(false)} onConfirm={confirm.run} retry={confirm.retry} />
      )}
      {rejecting && (
        <RejectModal
          detail={detail}
          onClose={(result) => {
            setRejecting(false)
            if (result) done(result, '已拒绝，买家可以修改申请或申请平台介入')
          }}
        />
      )}
      {approving && <ApproveReturnModal detail={detail} write={approve} onClose={() => setApproving(false)} />}
    </>
  )
}

/** 处理建议（M-AG-04）：只读，不会自动执行。 */
function Advice({ asNo, status, onAsk }: { asNo: string; status: string; onAsk?: () => void }) {
  const advice = useQuery({ queryKey: ['aftersale-advice', asNo, status], queryFn: () => api<AftersaleAdvice & { disclaimer: string }>(`/agent/aftersale-advice/${asNo}`), retry: false })
  const degraded = advice.error instanceof ApiError && advice.error.code === 'DEGRADED'
  return (
    <section className="vc-panel m-advice">
      <div className="m-smart__head">
        <span className="m-smart__icon">
          <Sparkles size={16} aria-hidden />
        </span>
        <div>
          <h2 className="vc-panel__title">处理建议</h2>
          <p className="m-faint">综合订单、物流、买家售后记录与店铺规则</p>
        </div>
      </div>
      {advice.isPending ? (
        <div style={{ display: 'grid', gap: 10 }}>
          <Skeleton width={96} height={24} radius={8} />
          <Skeleton height={60} />
          <Skeleton height={120} />
        </div>
      ) : advice.isError ? (
        degraded ? (
          <Note tone="info">助手暂时不可用，请根据订单与物流信息自行判断。其他功能不受影响。</Note>
        ) : (
          <Note tone="danger" className="m-write-note">
            <div>
              <span>
                {advice.error.message}
                {advice.error instanceof ApiError && <span className="vc-num"> · 请求号 {advice.error.body.request_id}</span>}
              </span>
              <Button size="small" onClick={() => void advice.refetch()}>
                重试
              </Button>
            </div>
          </Note>
        )
      ) : (
        <>
          <span className={clsx('m-advice__badge', RECOMMEND[advice.data.recommendation][1])}>{RECOMMEND[advice.data.recommendation][0]}</span>
          <p className="m-advice__summary">{advice.data.summary}</p>
          <dl className="m-advice__facts">
            {advice.data.facts.map((f) => (
              <div key={f.label}>
                <dt>{f.label}</dt>
                <dd>{f.value}</dd>
              </div>
            ))}
          </dl>
          <p className="m-faint">{advice.data.disclaimer}</p>
          {onAsk && (
            <Button size="small" icon={<Sparkles size={13} />} onClick={onAsk}>
              继续问助手
            </Button>
          )}
        </>
      )}
    </section>
  )
}

function ApproveReturnModal({ detail, write, onClose }: { detail: Detail; write: ReturnType<typeof useWrite<{ return_address_id?: string }, Detail>>; onClose: () => void }) {
  const addresses = useQuery({ queryKey: ['return-addresses'], queryFn: () => api<{ items: ReturnAddress[] }>('/shop/return-addresses') })
  const [chosen, setChosen] = useState<string>()
  const selected = chosen ?? addresses.data?.items.find((a) => a.is_default)?.id
  return (
    <Modal
      open
      title="同意退货"
      okText="同意并发送退货地址"
      onCancel={onClose}
      confirmLoading={write.pending}
      okButtonProps={{ disabled: !selected }}
      onOk={() => void write.run({ return_address_id: selected })}
      destroyOnHidden
    >
      <p className="m-muted" style={{ marginBottom: 16 }}>
        买家会收到所选退货地址并寄回商品。收到退货验货无误后，再确认收货并退款 {formatCents(detail.amount_cents)}。
      </p>
      <QueryBlock query={addresses} skeleton={<Skeleton height={120} />}>
        {(data) =>
          data.items.length === 0 ? (
            <Note tone="warning">还没有退货地址，请店主在店铺设置中添加。</Note>
          ) : (
            <Radio.Group value={selected} onChange={(e) => setChosen(e.target.value as string)} className="m-radio-cards">
              {data.items.map((a) => (
                <Radio key={a.id} value={a.id}>
                  <span className="m-radio-card__title">
                    {a.receiver} · {a.phone} {a.is_default && <Tag>默认</Tag>}
                  </span>
                  <span className="m-radio-card__sub">
                    {a.region} {a.detail}
                  </span>
                </Radio>
              ))}
            </Radio.Group>
          )
        }
      </QueryBlock>
      <WriteNotice state={write.state} onRetry={write.retry} />
    </Modal>
  )
}

function RejectModal({ detail, onClose }: { detail: Detail; onClose: (result?: Detail) => void }) {
  const [reason, setReason] = useState('')
  const reject = useWrite((input: string, key) => api<Detail>(`/aftersales/${detail.as_no}/reject`, { method: 'POST', body: { reason: input }, idempotencyKey: key }), (result) => onClose(result))
  return (
    <Modal
      open
      title="拒绝售后申请"
      okText="确认拒绝"
      okButtonProps={{ danger: true, disabled: reason.trim().length < 5 }}
      onCancel={() => onClose()}
      confirmLoading={reject.pending}
      onOk={() => void reject.run(reason.trim())}
      destroyOnHidden
    >
      <p className="m-muted" style={{ marginBottom: 16 }}>
        买家会看到你填写的理由，可以修改申请或申请平台介入。理由不充分的拒绝可能在平台介入后被判定退款，并影响店铺评分。
      </p>
      <Input.TextArea value={reason} onChange={(e) => setReason(e.target.value)} rows={4} maxLength={300} showCount placeholder="至少 5 个字，例如：商品已拆封使用，影响二次销售，详见买家上传的图片" disabled={reject.pending} />
      <WriteNotice state={reject.state} onRetry={reject.retry} />
    </Modal>
  )
}
