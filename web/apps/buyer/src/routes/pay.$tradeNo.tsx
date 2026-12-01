import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { ApiError, newIdempotencyKey } from '@cartpilot/api-client'
import type { PaymentResult } from '@cartpilot/contracts'
import { Button, EmptyState, ErrorState, Price, Skeleton, UnknownOutcomeState, useCountdown } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { CreditCard, Wallet } from 'lucide-react'
import { useRef, useState } from 'react'
import { ActionError, PageHeader } from '../components/Page'
import { mockPaymentPath, ResumePayment } from '../components/ResumePayment'
import { client, queryClient, uncertain } from '../lib/api'
import { requireLogin } from '../lib/guard'
import type { Cashier, PaymentStatusView } from '../lib/types'

export const Route = createFileRoute('/pay/$tradeNo')({ beforeLoad: requireLogin, component: PayPage })

function PayPage() {
  const { tradeNo } = Route.useParams()
  const cashier = useQuery({ queryKey: ['cashier', tradeNo], queryFn: () => client.request<Cashier>(`/trades/${tradeNo}/cashier`), retry: false })
  return (
    <div className="b-wrap b-wrap--form">
      <PageHeader title="收银台" />
      {cashier.isPending ? (
        <div className="b-card b-cashier">
          <Skeleton width="40%" height={16} />
          <Skeleton width="60%" height={56} />
          <Skeleton height={140} radius={16} />
        </div>
      ) : cashier.isError ? (
        cashier.error instanceof ApiError && (cashier.error.code === 'TRADE_CLOSED' || cashier.error.code === 'TRADE_ALREADY_PAID') ? (
          <EmptyState
            title={cashier.error.message}
            body={cashier.error.code === 'TRADE_CLOSED' ? '超过支付时间未付款，订单已自动关闭。商品还在的话可以重新下单。' : '无需重复支付，可以在订单里查看进度。'}
            action={
              cashier.error.code === 'TRADE_CLOSED' ? (
                <Link to="/orders" className="vc-btn vc-btn--primary">查看订单</Link>
              ) : (
                <Link to="/pay/result" search={{ trade: tradeNo }} className="vc-btn vc-btn--primary">查看支付结果</Link>
              )
            }
          />
        ) : (
          <ErrorState error={cashier.error} title="收银台没能打开" onRetry={() => void cashier.refetch()} />
        )
      ) : (
        <CashierBody cashier={cashier.data} onExpired={() => void cashier.refetch()} />
      )}
    </div>
  )
}

function CashierBody({ cashier, onExpired }: { cashier: Cashier; onExpired: () => void }) {
  const [channel, setChannel] = useState(cashier.channels[0].id)
  const [phase, setPhase] = useState<'idle' | 'starting' | 'confirming'>('idle')
  const [error, setError] = useState<unknown>()
  const left = useCountdown(cashier.pay_deadline)
  /** 同一支付方式复用一个幂等键：通道超时后再点“去支付”不会重复发起支付。 */
  const attempt = useRef<{ channel: string; key: string } | undefined>(undefined)
  const expired = left.total === 0
  const statusKey = ['payment-status', cashier.trade_no] as const
  const current = useQuery({
    queryKey: statusKey,
    queryFn: ({ signal }) => client.request<PaymentStatusView>(`/trades/${cashier.trade_no}/payment-status`, { signal }),
    refetchInterval: (q) => q.state.data?.status === 'paying' ? 2000 : false,
  })

  async function pay() {
    if (attempt.current?.channel !== channel) attempt.current = { channel, key: newIdempotencyKey() }
    setPhase('starting')
    setError(undefined)
    try {
      const result = await client.request<PaymentResult>(`/trades/${cashier.trade_no}/payments`, { method: 'POST', body: { channel }, idempotencyKey: attempt.current.key })
      if (result.trade_no === cashier.trade_no && result.status === 'succeeded') window.location.assign(`/pay/result?trade=${encodeURIComponent(cashier.trade_no)}`)
      else window.location.assign(mockPaymentPath(result, cashier.trade_no))
    } catch (caught) {
      if (uncertain(caught)) {
        setPhase('confirming')
        try {
          const status = await waitForStatus(cashier.trade_no)
          if (status?.status === 'paying') {
            await queryClient.cancelQueries({ queryKey: statusKey, exact: true })
            queryClient.setQueryData(statusKey, status)
            setPhase('idle')
            return
          }
          if (status) {
            window.location.assign(`/pay/result?trade=${encodeURIComponent(cashier.trade_no)}`)
            return
          }
        } catch (checkError) {
          setPhase('idle')
          setError(checkError)
          return
        }
        setPhase('idle')
        setError(caught)
        return
      }
      attempt.current = undefined
      setPhase('idle')
      setError(caught)
    }
  }

  if (phase === 'confirming') {
    return (
      <div className="b-card b-cashier">
        <UnknownOutcomeState title="正在确认支付状态" body="支付通道还没回复。我们正在查询这笔交易的状态，不会重复扣款。" />
      </div>
    )
  }

  const payment = current.data
  if (phase === 'idle' && payment?.status === 'paying') {
    return (
      <div className="b-card b-cashier">
        <p className="b-muted">原模拟支付单待确认</p>
        <Price cents={cashier.pay_cents} className="b-cashier__amount" />
        {!expired && payment.resume_available && payment.payment_no ? (
          <ResumePayment tradeNo={cashier.trade_no} paymentNo={payment.payment_no} />
        ) : (
          <p className="b-muted">原模拟支付单暂不可继续，请查看支付状态。</p>
        )}
        <Link to="/pay/result" search={{ trade: cashier.trade_no }} className="vc-link">查看支付状态</Link>
      </div>
    )
  }
  if (phase === 'idle' && (payment?.status === 'succeeded' || payment?.status === 'closed')) {
    return <EmptyState title={payment.status === 'succeeded' ? '订单已支付' : '订单已关闭'} action={<Link to="/pay/result" search={{ trade: cashier.trade_no }} className="vc-btn vc-btn--primary">查看支付状态</Link>} />
  }

  return (
    <div className="b-card b-cashier">
      <p className="b-muted">应付金额</p>
      <Price cents={cashier.pay_cents} className="b-cashier__amount" />
      <p className={clsx('b-cashier__deadline', left.total < 300 && 'is-urgent')} role="timer">
        {expired ? (
          <>
            支付时间已到，订单正在关闭
            <button type="button" className="vc-link b-inline-btn" onClick={onExpired}>
              刷新
            </button>
          </>
        ) : (
          <>
            请在 <span className="vc-num">{left.text}</span> 内完成支付，超时订单自动关闭
          </>
        )}
      </p>
      {cashier.orders.length > 1 && (
        <ul className="b-cashier__orders">
          {cashier.orders.map((o) => (
            <li key={o.order_no}>
              <span>{o.shop_name}</span>
              <Price cents={o.pay_cents} />
            </li>
          ))}
        </ul>
      )}
      <fieldset className="b-channels">
        <legend className="b-label">支付方式</legend>
        {cashier.channels.map((c) => (
          <label key={c.id} className={clsx('b-channel', channel === c.id && 'is-on')}>
            <input type="radio" name="channel" value={c.id} checked={channel === c.id} onChange={() => setChannel(c.id)} />
            {c.id.includes('card') ? <CreditCard aria-hidden /> : <Wallet aria-hidden />}
            <span>
              <strong>{c.label}</strong>
              <span className="b-muted b-small">{c.description}</span>
            </span>
          </label>
        ))}
      </fieldset>
      <Button size="lg" block disabled={expired || current.isPending} loading={phase === 'starting'} onClick={() => void pay()}>
        去支付
      </Button>
      <ActionError error={error} />
      <p className="b-muted b-small">将跳转到模拟支付通道。付款完成后会自动回到 CartPilot。</p>
    </div>
  )
}

/** 支付发起结果未知时查询交易状态，最多 10 秒。 */
async function waitForStatus(tradeNo: string) {
  for (let i = 0; i < 5; i++) {
    await new Promise((resolve) => setTimeout(resolve, 2000))
    try {
      const status = await client.request<PaymentStatusView>(`/trades/${tradeNo}/payment-status`)
      if (status.status !== 'created') return status
    } catch (error) {
      if (!uncertain(error)) throw error
    }
  }
  return undefined
}
