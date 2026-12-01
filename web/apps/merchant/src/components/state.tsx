import type { UseQueryResult } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ApiError } from '@cartpilot/api-client'
import { EmptyState, ErrorState, Note, Skeleton } from '@cartpilot/ui'
import { LoaderCircle, Lock } from 'lucide-react'
import type { ReactNode } from 'react'
import type { WriteStatus } from '../lib/write'

/** 无权限页：直接访问没有权限的地址时显示。 */
export function Forbidden({ what }: { what?: string }) {
  return (
    <div className="vc-forbidden">
      <EmptyState
        icon={<Lock className="vc-state__icon" aria-hidden />}
        title="没有访问权限"
        body={`当前角色不能${what ? `查看「${what}」` : '使用这个页面'}。如需开通，请联系店主调整你的角色。`}
        action={
          <Link to="/" className="vc-btn vc-btn--secondary">
            回到工作台
          </Link>
        }
      />
    </div>
  )
}

export const isForbidden = (error: unknown) => error instanceof ApiError && error.code === 'PERMISSION_DENIED'

/**
 * 数据区块的通用状态（docs/platform/02 §2.1）：首次加载骨架、错误含请求号与重试、无权限；
 * 刷新失败但已有旧数据时保留旧数据并显示轻提示，不清空页面。
 */
export function QueryBlock<T>({ query, skeleton, children, title }: { query: UseQueryResult<T>; skeleton: ReactNode; children: (data: T) => ReactNode; title?: string }) {
  if (query.isPending) return <>{skeleton}</>
  if (query.isError && query.data === undefined) {
    if (isForbidden(query.error)) return <Forbidden />
    return <ErrorState error={query.error} title={title} onRetry={() => void query.refetch()} />
  }
  return (
    <>
      {query.isError && <StaleNote error={query.error} onRetry={() => void query.refetch()} />}
      {children(query.data as T)}
    </>
  )
}

function StaleNote({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  return (
    <Note tone="warning" className="m-stale">
      刷新失败，下面是上次加载的数据。{(error as Error).message}
      {error instanceof ApiError && <span className="vc-num"> · 请求号 {error.body.request_id}</span>}
      <button type="button" className="vc-link m-inline-btn" onClick={onRetry}>
        重试
      </button>
    </Note>
  )
}

/** 部分降级：服务端返回 degraded 或依赖服务不可用时的轻提示。 */
export function Degraded({ children }: { children: ReactNode }) {
  return <Note tone="info">{children}</Note>
}

export function TableSkeleton({ rows = 6, media = true }: { rows?: number; media?: boolean }) {
  return (
    <div className="m-table-skeleton" aria-busy>
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="m-table-skeleton__row">
          {media && <Skeleton width={44} height={44} radius={10} />}
          <div style={{ flex: 1, display: 'grid', gap: 8 }}>
            <Skeleton width="42%" height={14} />
            <Skeleton width="24%" height={12} />
          </div>
          <Skeleton width={96} height={14} />
          <Skeleton width={72} height={14} />
        </div>
      ))}
    </div>
  )
}

export function PanelSkeleton({ height = 240 }: { height?: number }) {
  return <Skeleton height={height} radius={14} />
}

/** 空态：说明为什么为空，并给出下一步。 */
export function Empty({ title, body, action }: { title: string; body?: ReactNode; action?: ReactNode }) {
  return <EmptyState title={title} body={body} action={action} />
}

export function requestIdOf(error: unknown) {
  return error instanceof ApiError ? error.body.request_id : undefined
}

/**
 * 写操作的结果提示：失败显示后端文案与请求号；结果未知时说明正在用同一请求号确认，
 * 用户点“再次确认”会复用同一个幂等键，不会产生第二笔。
 */
export function WriteNotice({ state, onRetry }: { state: WriteStatus; onRetry: () => void }) {
  if (state.status === 'unknown') {
    return (
      <Note tone="info" className="m-write-note">
        <span>
          <LoaderCircle className="m-spin" aria-hidden /> 请求已发出，但还没收到明确结果。已用同一请求号自动核对 2 次，你可以再确认一次，不会重复提交。
          {requestIdOf(state.error) && <span className="vc-num"> · 请求号 {requestIdOf(state.error)}</span>}
        </span>
        <button type="button" className="vc-link m-inline-btn" onClick={onRetry}>
          再次确认
        </button>
      </Note>
    )
  }
  if (state.status === 'error') {
    return (
      <Note tone="danger" className="m-write-note">
        {(state.error as Error).message}
        {requestIdOf(state.error) && <span className="vc-num"> · 请求号 {requestIdOf(state.error)}</span>}
      </Note>
    )
  }
  return null
}

/** 表单字段错误：服务端在 details.fields 中返回的字段级错误。 */
export function fieldErrors(error: unknown): Record<string, string> {
  return error instanceof ApiError ? ((error.body.details?.fields as Record<string, string> | undefined) ?? {}) : {}
}
