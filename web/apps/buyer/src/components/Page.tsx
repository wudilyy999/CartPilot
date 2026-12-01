import { Link } from '@tanstack/react-router'
import { ApiError } from '@cartpilot/api-client'
import { useCountdown } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { ChevronLeft } from 'lucide-react'
import type { ReactNode } from 'react'

/** 页面标题区：大标题 + 一行说明，Apple 式留白。 */
export function PageHeader({ title, subtitle, back, actions, className }: { title: ReactNode; subtitle?: ReactNode; back?: { to: string; label: string }; actions?: ReactNode; className?: string }) {
  return (
    <header className={clsx('b-page-head', className)}>
      {back && (
        <Link to={back.to} className="b-back">
          <ChevronLeft aria-hidden />
          {back.label}
        </Link>
      )}
      <div className="b-page-head__row">
        <div className="b-page-head__text">
          <h1 className="b-page-title">{title}</h1>
          {subtitle && <p className="b-page-sub">{subtitle}</p>}
        </div>
        {actions && <div className="b-page-head__actions">{actions}</div>}
      </div>
    </header>
  )
}

export function Tabs<T extends string>({ value, items, onChange, label }: { value: T; items: { value: T; label: string; count?: number }[]; onChange: (value: T) => void; label: string }) {
  return (
    <div className="b-tabs" role="tablist" aria-label={label}>
      {items.map((item) => (
        <button key={item.value} type="button" role="tab" aria-selected={value === item.value} className={clsx('b-tab', value === item.value && 'is-active')} onClick={() => onChange(item.value)}>
          {item.label}
          {item.count !== undefined && item.count > 0 && <span className="b-tab__count vc-num">{item.count}</span>}
        </button>
      ))}
    </div>
  )
}

/** 写操作失败的内联说明：后端文案 + 请求号。 */
export function ActionError({ error, className }: { error: unknown; className?: string }) {
  if (!error) return null
  return (
    <p className={clsx('b-action-error', className)} role="alert">
      {(error as Error).message}
      {error instanceof ApiError && <span className="vc-num"> · 请求号 {error.body.request_id}</span>}
    </p>
  )
}

export function Countdown({ to, serverTime, prefix, className }: { to: string; serverTime?: string; prefix?: string; className?: string }) {
  const left = useCountdown(to, serverTime)
  return (
    <span className={clsx('vc-num', className)} role="timer">
      {prefix}
      {left.text}
    </span>
  )
}

/** 字段错误：来自后端 details.fields 或前端系统边界校验。 */
export function fieldError(error: unknown, field: string) {
  return error instanceof ApiError ? ((error.body.details?.fields as Record<string, string> | undefined)?.[field] ?? undefined) : undefined
}
