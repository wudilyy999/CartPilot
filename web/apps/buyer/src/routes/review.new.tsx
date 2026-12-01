import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import { formatTime } from '@cartpilot/api-client'
import { Button, EmptyState, Skeleton } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { Star } from 'lucide-react'
import { useState } from 'react'
import { LineSummary } from '../components/LineSummary'
import { Loadable } from '../components/Loadable'
import { ActionError, fieldError, PageHeader } from '../components/Page'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { requireLogin } from '../lib/guard'
import type { ReviewEligibility } from '../lib/types'
import { useUi } from '../lib/ui'

export const Route = createFileRoute('/review/new')({
  validateSearch: (search: Record<string, unknown>) => ({ item: typeof search.item === 'string' ? search.item : '' }),
  beforeLoad: requireLogin,
  component: ReviewPage,
})

const RATING_LABEL = ['', '很差', '较差', '一般', '满意', '非常满意']

function ReviewPage() {
  const { item } = Route.useSearch()
  const query = useQuery({ queryKey: ['review-eligibility', item], queryFn: () => client.request<ReviewEligibility>('/reviews/eligibility', { query: { order_item_id: item } }), enabled: Boolean(item) })
  return (
    <div className="b-wrap b-wrap--form">
      <PageHeader title="评价" />
      {!item ? (
        <EmptyState title="请从订单里选择要评价的商品" action={<Link to="/orders" search={{ status: 'to_review' }} className="vc-btn vc-btn--primary">待评价订单</Link>} />
      ) : (
        <Loadable
          query={query}
          errorTitle="评价信息没能加载出来"
          skeleton={<Skeleton height={320} radius={24} />}
          empty={(e) =>
            (!e.allowed || !e.submission_available) && (
              <EmptyState
                title={e.reviewed ? '这件商品已经评价过了' : !e.submission_available ? '评价暂未开放' : '现在还不能评价'}
                body={e.reviewed ? '感谢你的分享。' : !e.submission_available ? undefined : '订单完成后 15 天内可以评价。'}
                action={<Link to="/orders/$orderNo" params={{ orderNo: e.order_no }} className="vc-btn vc-btn--secondary">回到订单</Link>}
              />
            )
          }
        >
          {(e) => <ReviewForm eligibility={e} />}
        </Loadable>
      )}
    </div>
  )
}

function ReviewForm({ eligibility }: { eligibility: ReviewEligibility }) {
  const navigate = useNavigate()
  const toast = useUi((s) => s.toast)
  const [rating, setRating] = useState(0)
  const [content, setContent] = useState('')
  const [anonymous, setAnonymous] = useState(false)
  const [local, setLocal] = useState<Record<string, string>>({})
  const submit = useAction((body: { order_item_id: string; rating: number; content: string; anonymous: boolean }, key) => client.request<{ status: string }>('/reviews', { method: 'POST', body, idempotencyKey: key }), {
    onSuccess: ({ status }) => {
      void queryClient.invalidateQueries({ queryKey: ['orders'] })
      void queryClient.invalidateQueries({ queryKey: ['order', eligibility.order_no] })
      void queryClient.invalidateQueries({ queryKey: ['reviews', eligibility.line.product_id] })
      void queryClient.invalidateQueries({ queryKey: ['overview'] })
      toast(status === 'pending' ? '评价已提交，等待审核' : '评价已发布，谢谢你的分享', 'success')
      void navigate({ to: '/orders/$orderNo', params: { orderNo: eligibility.order_no }, replace: true })
    },
  })
  function onSubmit() {
    const errors: Record<string, string> = {}
    if (!rating) errors.rating = '请先打分'
    if (content.trim().length < 5) errors.content = '至少写 5 个字'
    setLocal(errors)
    if (!Object.keys(errors).length) submit.mutate({ order_item_id: eligibility.line.id, rating, content: content.trim(), anonymous })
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
        <legend className="b-label">整体评分</legend>
        <div className="b-rate" role="radiogroup" aria-label="评分">
          {[1, 2, 3, 4, 5].map((n) => (
            <button key={n} type="button" role="radio" aria-checked={rating === n} aria-label={`${n} 星`} className={clsx(n <= rating && 'is-on')} onClick={() => setRating(n)}>
              <Star aria-hidden />
            </button>
          ))}
          <span className="b-muted">{RATING_LABEL[rating]}</span>
        </div>
        {error('rating') && <span className="b-field__error">{error('rating')}</span>}
      </fieldset>
      <label className="b-field">
        <span>说说你的使用感受</span>
        <textarea className="b-textarea" rows={6} value={content} maxLength={500} aria-invalid={Boolean(error('content'))} placeholder="做工、手感、和描述是否一致……" onChange={(e) => setContent(e.target.value)} />
        <span className="b-field__hint vc-num">{content.length} / 500</span>
        {error('content') && <span className="b-field__error">{error('content')}</span>}
      </label>
      <label className="b-check">
        <input type="checkbox" checked={anonymous} onChange={(e) => setAnonymous(e.target.checked)} />
        匿名评价
      </label>
      <ActionError error={submit.error} />
      <Button type="submit" size="lg" block loading={submit.isPending}>
        发布评价
      </Button>
      {eligibility.deadline && <p className="b-muted b-small vc-num">评价截止 {formatTime(eligibility.deadline)}</p>}
    </form>
  )
}
