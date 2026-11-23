import { CircleAlert, Inbox, LoaderCircle } from 'lucide-react'
import type { ReactNode } from 'react'
import { Button } from './Button'

export function EmptyState({ icon, title, body, action }: { icon?: ReactNode; title: string; body?: ReactNode; action?: ReactNode }) {
  return (
    <div className="vc-state" role="status">
      {icon ?? <Inbox className="vc-state__icon" aria-hidden />}
      <p className="vc-state__title">{title}</p>
      {body && <p className="vc-state__body">{body}</p>}
      {action && <div className="vc-state__actions">{action}</div>}
    </div>
  )
}

/** 错误态：展示后端文案与请求号，提供重试。 */
export function ErrorState({ error, onRetry, title = '没能加载出来' }: { error: unknown; onRetry?: () => void; title?: string }) {
  const body = error as { message?: string; body?: { request_id?: string } }
  return (
    <div className="vc-state" role="alert">
      <CircleAlert className="vc-state__icon" aria-hidden />
      <p className="vc-state__title">{title}</p>
      <p className="vc-state__body">{body?.message ?? '网络好像出了点问题。'}</p>
      {body?.body?.request_id && <p className="vc-state__meta">请求号 {body.body.request_id}</p>}
      {onRetry && (
        <div className="vc-state__actions">
          <Button variant="secondary" onClick={onRetry}>重试</Button>
        </div>
      )}
    </div>
  )
}

/** 写操作结果未知：提示正在确认，禁止让用户换新键重复提交。 */
export function UnknownOutcomeState({ title = '正在确认结果', body = '请求已发出，但还没收到明确回复。我们正在用同一个请求号核对，不会重复提交。' }: { title?: string; body?: string }) {
  return (
    <div className="vc-state" role="status" aria-live="polite">
      <LoaderCircle className="vc-state__icon" style={{ animation: 'vc-spin 1.2s linear infinite' }} aria-hidden />
      <p className="vc-state__title">{title}</p>
      <p className="vc-state__body">{body}</p>
    </div>
  )
}
