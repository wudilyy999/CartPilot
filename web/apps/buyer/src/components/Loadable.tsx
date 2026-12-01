import type { UseQueryResult } from '@tanstack/react-query'
import { ErrorState, Note } from '@cartpilot/ui'
import type { ReactNode } from 'react'

/**
 * 数据区块的通用状态（docs/platform/02 §2.1）：加载骨架 → 错误（文案、请求号、重试）→ 空态 → 内容。
 * 已有数据但后台刷新失败时保留内容，只给出轻提示。
 */
export function Loadable<T>({
  query,
  skeleton,
  empty,
  errorTitle,
  children,
}: {
  query: UseQueryResult<T>
  skeleton: ReactNode
  empty?: (data: T) => ReactNode
  errorTitle?: string
  children: (data: T) => ReactNode
}) {
  if (query.isPending) return <div aria-busy="true">{skeleton}</div>
  if (query.isError && query.data === undefined) return <ErrorState error={query.error} title={errorTitle} onRetry={() => void query.refetch()} />
  const data = query.data as T
  return (
    <>
      {query.isError && (
        <Note tone="warning" className="b-stale-note">
          刷新失败：{query.error.message}
          <button type="button" className="vc-link b-inline-btn" onClick={() => void query.refetch()}>重试</button>
        </Note>
      )}
      {empty?.(data) || children(data)}
    </>
  )
}

const DEGRADED: Record<string, string> = {
  feed: '个性推荐暂不可用，已为你显示全站热销',
  semantic: '智能搜索暂不可用，已显示关键词匹配结果',
}

/** 后端返回 degraded 标记时的轻提示。 */
export function Degraded({ features }: { features?: string[] }) {
  if (!features?.length) return null
  return <Note className="b-degraded">{features.map((f) => DEGRADED[f] ?? `部分功能暂不可用（${f}）`).join('；')}</Note>
}
