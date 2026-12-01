import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { EmptyState, ErrorState, Price, Skeleton, UnknownOutcomeState } from '@cartpilot/ui'
import { CircleCheck, CircleX, Clock } from 'lucide-react'
import { useEffect } from 'react'
import { ResumePayment } from '../components/ResumePayment'
import { client, queryClient } from '../lib/api'
import { requireLogin } from '../lib/guard'
import type { PaymentStatusView } from '../lib/types'

export const Route = createFileRoute('/pay/result')({
  validateSearch: (search: Record<string, unknown>) => ({ trade: typeof search.trade === 'string' ? search.trade : '' }),
  beforeLoad: requireLogin,
  component: PayResult,
})

/** 支付结果（P-B09）：处理中每 2 秒刷新；回调丢失时服务端会主动查询通道补偿。 */
function PayResult() {
  const { trade } = Route.useSearch()
  const status = useQuery({
    queryKey: ['payment-status', trade],
    queryFn: ({ signal }) => client.request<PaymentStatusView>(`/trades/${trade}/payment-status`, { signal }),
    enabled: Boolean(trade),
    refetchInterval: (q) => (q.state.data && ['created', 'paying'].includes(q.state.data.status) ? 2000 : false),
  })
  const done = status.data?.status === 'succeeded'
  useEffect(() => {
    if (!done) return
    void queryClient.invalidateQueries({ queryKey: ['orders'] })
    void queryClient.invalidateQueries({ queryKey: ['overview'] })
  }, [done])
  return (
    <div className="b-wrap b-wrap--form">
      <div className="b-card b-result">
        {!trade ? (
          <EmptyState title="缺少交易单号" body="从订单列表进入可以查看支付结果。" action={<Link to="/orders" className="vc-btn vc-btn--primary">我的订单</Link>} />
        ) : status.isPending ? (
          <div className="b-result__skeleton">
            <Skeleton width={64} height={64} radius={32} />
            <Skeleton width="50%" height={28} />
          </div>
        ) : status.isError ? (
          <ErrorState error={status.error} title="支付结果没能查到" onRetry={() => void status.refetch()} />
        ) : status.data.status === 'succeeded' ? (
          <>
            <CircleCheck className="b-result__icon is-success" aria-hidden />
            <h1 className="b-result__title">支付成功</h1>
            <Price cents={status.data.pay_cents} className="b-result__amount" />
            <p className="b-muted">商家会尽快发货，你可以在订单里随时查看进度。</p>
            <div className="b-result__actions">
              <Link to="/orders/$orderNo" params={{ orderNo: status.data.first_order_no }} className="vc-btn vc-btn--primary">
                查看订单
              </Link>
              <Link to="/" className="vc-btn vc-btn--secondary">
                继续购物
              </Link>
            </div>
          </>
        ) : status.data.status === 'failed' ? (
          <>
            <CircleX className="b-result__icon is-danger" aria-hidden />
            <h1 className="b-result__title">支付没有成功</h1>
            <p className="b-muted">没有扣款。订单还在，支付时间内可以重新支付。</p>
            <div className="b-result__actions">
              <Link to="/pay/$tradeNo" params={{ tradeNo: trade }} className="vc-btn vc-btn--primary">
                重新支付
              </Link>
            </div>
          </>
        ) : status.data.status === 'closed' ? (
          <>
            <Clock className="b-result__icon" aria-hidden />
            <h1 className="b-result__title">订单已关闭</h1>
            <p className="b-muted">超过支付时间未付款，库存和优惠券已释放。</p>
            <div className="b-result__actions">
              <Link to="/orders" className="vc-btn vc-btn--primary">
                查看订单
              </Link>
            </div>
          </>
        ) : (
          <>
            <UnknownOutcomeState title="正在确认支付结果" body={status.data.status === 'paying' && status.data.resume_available ? '原模拟支付单可以继续付款。页面会自动更新支付状态。' : '页面会自动刷新支付状态。'} />
            <div className="b-result__actions">
              {status.data.status === 'paying' && status.data.resume_available && status.data.payment_no && (
                <ResumePayment tradeNo={trade} paymentNo={status.data.payment_no} />
              )}
              <Link to="/orders" className="vc-btn vc-btn--secondary">
                稍后在订单里查看
              </Link>
            </div>
          </>
        )}
      </div>
    </div>
  )
}
