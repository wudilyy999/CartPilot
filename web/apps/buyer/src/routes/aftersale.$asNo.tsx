import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatTime } from '@cartpilot/api-client'
import { Button, Note, Price, Skeleton } from '@cartpilot/ui'
import { useState } from 'react'
import { LineSummary } from '../components/LineSummary'
import { Loadable } from '../components/Loadable'
import { Confirm, Modal } from '../components/Modal'
import { ActionError, Countdown, fieldError, PageHeader } from '../components/Page'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { requireLogin } from '../lib/guard'
import { AFTERSALE_STATUS, AFTERSALE_TYPE } from '../lib/labels'
import type { AftersaleView } from '../lib/types'

export const Route = createFileRoute('/aftersale/$asNo')({ beforeLoad: requireLogin, component: AftersalePage })

const ACTOR = { buyer: '我', merchant: '商家', platform: '平台', system: '系统', carrier: '承运商' }
const CARRIERS = ['顺丰速运', '中通快递', '圆通速递', '韵达快递', '京东物流', 'EMS']

function AftersalePage() {
  const { asNo } = Route.useParams()
  const query = useQuery({ queryKey: ['aftersale', asNo], queryFn: () => client.request<AftersaleView>(`/aftersales/${asNo}`) })
  return (
    <div className="b-wrap b-wrap--form">
      <Loadable
        query={query}
        errorTitle="售后详情没能加载出来"
        skeleton={
          <>
            <PageHeader title="售后详情" back={{ to: '/aftersale', label: '退款/售后' }} />
            <Skeleton height={300} radius={24} />
          </>
        }
      >
        {(as) => <AftersaleBody as={as} />}
      </Loadable>
    </div>
  )
}

function AftersaleBody({ as }: { as: AftersaleView }) {
  const [dialog, setDialog] = useState<'cancel' | 'ship' | 'escalate'>()
  const [carrier, setCarrier] = useState(CARRIERS[0])
  const [waybill, setWaybill] = useState('')
  const [note, setNote] = useState('')
  const act = useAction(
    (vars: { action: 'cancel' } | { action: 'ship'; carrier: string; waybill_no: string } | { action: 'escalate'; note: string }, key) => {
      const base = `/aftersales/${as.as_no}`
      if (vars.action === 'cancel') return client.request<AftersaleView>(`${base}/cancel`, { method: 'POST', idempotencyKey: key })
      if (vars.action === 'ship') return client.request<AftersaleView>(`${base}/return-shipment`, { method: 'POST', body: { carrier: vars.carrier, waybill_no: vars.waybill_no }, idempotencyKey: key })
      return client.request<AftersaleView>(`${base}/escalate`, { method: 'POST', body: { note: vars.note }, idempotencyKey: key })
    },
    {
      onSuccess: (next) => {
        queryClient.setQueryData(['aftersale', as.as_no], next)
        void queryClient.invalidateQueries({ queryKey: ['aftersales'] })
        void queryClient.invalidateQueries({ queryKey: ['orders'] })
        void queryClient.invalidateQueries({ queryKey: ['order', as.order_no] })
        setDialog(undefined)
      },
    },
  )
  const open = (d: typeof dialog) => {
    act.reset()
    setDialog(d)
  }
  return (
    <>
      <PageHeader
        title={AFTERSALE_STATUS[as.status]}
        back={{ to: '/aftersale', label: '退款/售后' }}
        subtitle={
          as.deadline_at ? (
            <>
              {as.status === 'returning' ? '请在 ' : '商家需在 '}
              <Countdown to={as.deadline_at} />
              {as.status === 'returning' ? ' 内寄回并填写运单号' : ' 内处理，超时自动同意'}
            </>
          ) : undefined
        }
      />
      <div className="b-form">
        <LineSummary line={as.line} orderNo={as.order_no} />
        {as.status === 'returning' && as.return_address && (
          <Note tone="info">
            寄回地址：{as.return_address}。请不要寄到付，保留好运单号。
          </Note>
        )}
        {as.ruling && <Note>平台裁决：{as.ruling}</Note>}
        {as.merchant_claim && as.status === 'rejected' && <Note tone="warning">商家拒绝理由：{as.merchant_claim}</Note>}

        <section className="b-card b-co-section">
          <dl className="b-attrs">
            <div>
              <dt>售后单号</dt>
              <dd className="vc-num">{as.as_no}</dd>
            </div>
            <div>
              <dt>类型</dt>
              <dd>{AFTERSALE_TYPE[as.type]}</dd>
            </div>
            <div>
              <dt>原因</dt>
              <dd>{as.reason}</dd>
            </div>
            <div>
              <dt>数量</dt>
              <dd className="vc-num">{as.quantity}</dd>
            </div>
            <div>
              <dt>退款金额</dt>
              <dd>
                <Price cents={as.amount_cents} />
                {as.shipping_refund_cents ? <>（含原运费 <Price cents={as.shipping_refund_cents} />）</> : null}
              </dd>
            </div>
            {as.description && (
              <div>
                <dt>说明</dt>
                <dd>{as.description}</dd>
              </div>
            )}
            {as.return_waybill && (
              <div>
                <dt>退货运单</dt>
                <dd className="vc-num">{as.return_waybill}</dd>
              </div>
            )}
          </dl>
        </section>

        <section className="b-card b-co-section" aria-labelledby="log-title">
          <h2 id="log-title" className="b-co-section__title">
            协商记录
          </h2>
          <ol className="b-track">
            {as.logs.map((log, i) => (
              <li key={`${log.time}-${i}`} className={i === 0 ? 'is-latest' : undefined}>
                <strong>
                  {ACTOR[log.actor]} · {log.action}
                </strong>
                {log.note && <span>{log.note}</span>}
                <span className="b-muted b-small vc-num">{formatTime(log.time)}</span>
              </li>
            ))}
          </ol>
        </section>

        {as.actions.length > 0 && (
          <div className="b-actions">
            {as.actions.includes('cancel') && (
              <Button variant="secondary" onClick={() => open('cancel')}>
                撤销申请
              </Button>
            )}
            {as.actions.includes('escalate') && (
              <Button variant="secondary" onClick={() => open('escalate')}>
                申请平台介入
              </Button>
            )}
            {as.actions.includes('ship_return') && <Button onClick={() => open('ship')}>填写退货运单</Button>}
          </div>
        )}
      </div>

      <Confirm open={dialog === 'cancel'} onOpenChange={(o) => !o && setDialog(undefined)} title="撤销售后申请？" consequence="撤销后这次申请关闭；售后期内仍可重新申请。" confirmLabel="撤销" danger loading={act.isPending} onConfirm={() => act.mutate({ action: 'cancel' })}>
        <ActionError error={act.error} />
      </Confirm>
      <Modal
        open={dialog === 'ship'}
        onOpenChange={(o) => !o && setDialog(undefined)}
        title="填写退货运单"
        footer={
          <Button block loading={act.isPending} onClick={() => act.mutate({ action: 'ship', carrier, waybill_no: waybill.trim() })}>
            提交
          </Button>
        }
      >
        <label className="b-field">
          <span>快递公司</span>
          <select className="b-select" value={carrier} onChange={(e) => setCarrier(e.target.value)}>
            {CARRIERS.map((c) => (
              <option key={c}>{c}</option>
            ))}
          </select>
        </label>
        <label className="b-field">
          <span>运单号</span>
          <input className="b-input vc-num" value={waybill} maxLength={20} aria-invalid={Boolean(fieldError(act.error, 'waybill_no'))} placeholder="8–20 位字母或数字" onChange={(e) => setWaybill(e.target.value)} />
        </label>
        <ActionError error={act.error} />
      </Modal>
      <Modal
        open={dialog === 'escalate'}
        onOpenChange={(o) => !o && setDialog(undefined)}
        title="申请平台介入"
        description="平台客服会查看双方的协商记录并在 3 个工作日内给出裁决。"
        footer={
          <Button block loading={act.isPending} onClick={() => act.mutate({ action: 'escalate', note: note.trim() })}>
            提交申请
          </Button>
        }
      >
        <label className="b-field">
          <span>介入理由</span>
          <textarea className="b-textarea" value={note} maxLength={500} aria-invalid={Boolean(fieldError(act.error, 'note'))} placeholder="说明你不认同商家处理的原因" onChange={(e) => setNote(e.target.value)} />
        </label>
        <ActionError error={act.error} />
      </Modal>
    </>
  )
}
