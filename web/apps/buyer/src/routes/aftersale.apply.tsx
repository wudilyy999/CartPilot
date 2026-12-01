import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import { formatCents, formatTime } from '@cartpilot/api-client'
import type { AftersaleType } from '@cartpilot/contracts'
import { Button, EmptyState, Skeleton, Stepper } from '@cartpilot/ui'
import { useState } from 'react'
import { LineSummary } from '../components/LineSummary'
import { Loadable } from '../components/Loadable'
import { ActionError, fieldError, PageHeader } from '../components/Page'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { requireLogin } from '../lib/guard'
import { AFTERSALE_TYPE } from '../lib/labels'
import type { AftersaleView, EligibilityView } from '../lib/types'

export const Route = createFileRoute('/aftersale/apply')({
  validateSearch: (search: Record<string, unknown>) => ({ item: typeof search.item === 'string' ? search.item : '' }),
  beforeLoad: requireLogin,
  component: ApplyPage,
})

function ApplyPage() {
  const { item } = Route.useSearch()
  const query = useQuery({ queryKey: ['aftersale-eligibility', item], queryFn: () => client.request<EligibilityView>('/aftersale/eligibility', { query: { order_item_id: item } }), enabled: Boolean(item) })
  return (
    <div className="b-wrap b-wrap--form">
      <PageHeader title="申请售后" />
      {!item ? (
        <EmptyState title="请从订单里选择要售后的商品" action={<Link to="/orders" className="vc-btn vc-btn--primary">我的订单</Link>} />
      ) : (
        <Loadable
          query={query}
          errorTitle="售后信息没能加载出来"
          skeleton={
            <div className="b-form">
              <Skeleton height={120} radius={24} />
              <Skeleton height={48} radius={12} />
              <Skeleton height={48} radius={12} />
            </div>
          }
          empty={(e) =>
            e.active_as_no ? (
              <EmptyState title="这件商品已有进行中的售后" body="同一件商品同时只能有一个售后申请。" action={<Link to="/aftersale/$asNo" params={{ asNo: e.active_as_no }} className="vc-btn vc-btn--primary">查看售后进度</Link>} />
            ) : (
              e.types.length === 0 && <EmptyState title="这件商品暂时不能申请售后" body={e.order_status === 'pending_payment' ? '订单还没付款，可以直接取消。' : '已全额退款或超过售后期限。'} action={<Link to="/orders/$orderNo" params={{ orderNo: e.order_no }} className="vc-btn vc-btn--secondary">回到订单</Link>} />
            )
          }
        >
          {(e) => <ApplyForm eligibility={e} />}
        </Loadable>
      )}
    </div>
  )
}

function ApplyForm({ eligibility }: { eligibility: EligibilityView }) {
  const navigate = useNavigate()
  const [type, setType] = useState<AftersaleType>(eligibility.types[0])
  const [reason, setReason] = useState('')
  const [quantity, setQuantity] = useState(eligibility.types[0] === 'return_refund' ? eligibility.max_quantity : eligibility.line.quantity)
  const maxQuantity = type === 'return_refund' ? eligibility.max_quantity : eligibility.line.quantity
  const [amount, setAmount] = useState((eligibility.max_amount_cents / 100).toFixed(2))
  const [description, setDescription] = useState('')
  const [local, setLocal] = useState<Record<string, string>>({})
  const submit = useAction(
    (body: { order_item_id: string; type: AftersaleType; reason: string; quantity: number; amount_cents: number; description: string }, key) =>
      client.request<AftersaleView>('/aftersales', { method: 'POST', body, idempotencyKey: key }),
    {
      onSuccess: (as) => {
        void queryClient.invalidateQueries({ queryKey: ['orders'] })
        void queryClient.invalidateQueries({ queryKey: ['order'] })
        void queryClient.invalidateQueries({ queryKey: ['aftersales'] })
        void queryClient.invalidateQueries({ queryKey: ['overview'] })
        void navigate({ to: '/aftersale/$asNo', params: { asNo: as.as_no }, replace: true })
      },
    },
  )
  function onSubmit() {
    const errors: Record<string, string> = {}
    const cents = Math.round(Number(amount) * 100)
    if (!reason) errors.reason = '请选择原因'
    if (!/^\d+(\.\d{1,2})?$/.test(amount) || cents <= 0) errors.amount_cents = '请输入正确的金额'
    else if (cents > eligibility.max_amount_cents) errors.amount_cents = `最多可退 ${formatCents(eligibility.max_amount_cents)}`
    setLocal(errors)
    if (Object.keys(errors).length) return
    submit.mutate({ order_item_id: eligibility.order_item_id, type, reason, quantity, amount_cents: cents, description: description.trim() })
  }
  const error = (field: string) => local[field] ?? fieldError(submit.error, field)
  return (
    <form
      className="b-form"
      onSubmit={(e) => {
        e.preventDefault()
        onSubmit()
      }}
    >
      <LineSummary line={eligibility.line} orderNo={eligibility.order_no} />
      <fieldset className="b-field">
        <legend className="b-label">售后类型</legend>
        <div className="b-choice">
          {eligibility.types.map((t) => (
            <label key={t} className="b-choice__item">
              <input type="radio" name="type" checked={type === t} onChange={() => { setType(t); setQuantity(Math.min(quantity, t === 'return_refund' ? eligibility.max_quantity : eligibility.line.quantity)) }} />
              <span>
                <strong>{AFTERSALE_TYPE[t]}</strong>
                <span className="b-muted b-small">{t === 'refund_only' ? '未收到货，或与商家协商不退货' : '已收到货，需要寄回商品'}</span>
              </span>
            </label>
          ))}
        </div>
      </fieldset>
      <label className="b-field">
        <span>原因</span>
        <select className="b-select" value={reason} aria-invalid={Boolean(error('reason'))} onChange={(e) => setReason(e.target.value)}>
          <option value="" disabled>
            请选择
          </option>
          {eligibility.reasons.map((r) => (
            <option key={r}>{r}</option>
          ))}
        </select>
        {error('reason') && <span className="b-field__error">{error('reason')}</span>}
      </label>
      {maxQuantity > 1 && (
        <div className="b-field">
          <span>数量</span>
          <Stepper value={quantity} max={maxQuantity} onChange={setQuantity} label="申请数量" />
        </div>
      )}
      <label className="b-field">
        <span>退款金额（元）</span>
        <input className="b-input vc-num" inputMode="decimal" value={amount} aria-invalid={Boolean(error('amount_cents'))} aria-describedby="amount-hint" onChange={(e) => setAmount(e.target.value)} />
        <span id="amount-hint" className="b-field__hint">
          最多可退 {formatCents(eligibility.max_amount_cents)}（含已分摊的优惠），申请截止 {formatTime(eligibility.deadline)}
        </span>
        {error('amount_cents') && <span className="b-field__error">{error('amount_cents')}</span>}
      </label>
      <label className="b-field">
        <span>补充说明</span>
        <textarea className="b-textarea" value={description} maxLength={500} placeholder="选填：描述问题，商家处理更快" onChange={(e) => setDescription(e.target.value)} />
        <span className="b-field__hint vc-num">{description.length} / 500</span>
      </label>
      <ActionError error={submit.error} />
      <Button type="submit" size="lg" block loading={submit.isPending}>
        提交申请
      </Button>
      <p className="b-muted b-small">提交后商家需在 48 小时内处理，超时将自动同意。</p>
    </form>
  )
}
