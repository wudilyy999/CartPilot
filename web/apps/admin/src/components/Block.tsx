import type { UseQueryResult } from '@tanstack/react-query'
import { ApiError } from '@cartpilot/api-client'
import { EmptyState, ErrorState, Note, Skeleton } from '@cartpilot/ui'
import { Lock } from 'lucide-react'
import type { ReactNode } from 'react'
import { DEGRADED_TEXT } from '../lib/format'

export function Forbidden({ inline }: { inline?: boolean }) {
  return (
    <div className={inline ? undefined : 'vc-forbidden'}>
      <EmptyState icon={<Lock className="vc-state__icon" aria-hidden />} title="没有访问权限" body="当前账号的角色不包含此功能的权限点。如需开通，请联系平台管理员调整角色。" />
    </div>
  )
}

export function BlockSkeleton({ rows = 5, height = 44 }: { rows?: number; height?: number }) {
  return (
    <div className="adm-skeleton" aria-busy="true" aria-label="正在加载">
      {Array.from({ length: rows }, (_, i) => (
        <Skeleton key={i} height={height} radius={10} style={{ opacity: 1 - i * 0.12 }} />
      ))}
    </div>
  )
}

interface EmptySpec<T> {
  when: (data: T) => boolean
  title: string
  body?: ReactNode
  action?: ReactNode
}

/**
 * 数据区块的通用状态（02 §2.1）：加载骨架、错误（文案 + 请求号 + 重试）、无权限、空态、降级提示。
 */
export function Block<T>({ query, children, empty, rows, height }: { query: UseQueryResult<T>; children: (data: T) => ReactNode; empty?: EmptySpec<T>; rows?: number; height?: number }) {
  if (query.isPending) return <BlockSkeleton rows={rows} height={height} />
  if (query.isError) {
    if (query.error instanceof ApiError && query.error.status === 403) return <Forbidden inline />
    return <ErrorState error={query.error} onRetry={() => void query.refetch()} />
  }
  const degraded = (query.data as { degraded?: string[] }).degraded
  return (
    <>
      {degraded?.map((key) => (
        <Note key={key} tone="warning" className="adm-degraded">
          {DEGRADED_TEXT[key]}
        </Note>
      ))}
      {empty?.when(query.data) ? <EmptyState title={empty.title} body={empty.body} action={empty.action} /> : children(query.data)}
    </>
  )
}

export function PageHead({ title, description, actions }: { title: string; description?: ReactNode; actions?: ReactNode }) {
  return (
    <header className="vc-page-head">
      <div>
        <h1>{title}</h1>
        {description && <p>{description}</p>}
      </div>
      {actions && <div className="vc-page-head__actions">{actions}</div>}
    </header>
  )
}

export function Panel({ title, hint, extra, children, flush }: { title?: ReactNode; hint?: ReactNode; extra?: ReactNode; children: ReactNode; flush?: boolean }) {
  return (
    <section className={flush ? 'vc-panel adm-panel--flush' : 'vc-panel'}>
      {(title || extra) && (
        <div className="vc-panel__head">
          <div>
            {title && <h2 className="vc-panel__title">{title}</h2>}
            {hint && <p className="vc-panel__hint">{hint}</p>}
          </div>
          {extra}
        </div>
      )}
      {children}
    </section>
  )
}
