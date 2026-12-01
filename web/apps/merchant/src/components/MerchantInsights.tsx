import { useQuery } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { ApiError } from '@cartpilot/api-client'
import { InsightStrip } from '@cartpilot/agent-ui'
import type { AgentInsight } from '@cartpilot/contracts'
import { api } from '../lib/api'
import { useAssistant } from '../lib/assistant'

export type InsightPage = 'dashboard' | 'orders' | 'aftersale' | 'inventory' | 'products'

/**
 * 经营助手的主动提示（M-AG-07）：发货时限、售后处理时限、补货、周转慢。数字由平台从实时库存、销量和订单状态算出，不经过模型；
 * 追问带着页面上下文打开助手，“去处理”直接到对应页面。助手不可用（503）时整块不出现。
 */
export function MerchantInsights({ page }: { page: InsightPage }) {
  const assistant = useAssistant()
  const navigate = useNavigate()
  const query = useQuery({
    queryKey: ['agent-insights', page],
    queryFn: () => api<{ items: AgentInsight[]; unavailable?: string[] }>('/agent/insights', { query: { page } }),
    enabled: assistant.available,
    refetchInterval: 60_000,
  })
  if (query.isError) {
    if (query.error instanceof ApiError && query.error.status === 503) return null
    return (
      <p className="vc-ag-insight-error" role="status">
        经营提示没能加载：{query.error.message}
        <button type="button" className="vc-link" onClick={() => void query.refetch()}>
          重试
        </button>
      </p>
    )
  }
  if (!query.data || (!query.data.items.length && !query.data.unavailable?.length)) return null
  return (
    <div className={page === 'dashboard' ? 'm-insights is-grouped' : 'm-insights'} role={page === 'dashboard' ? 'group' : undefined} aria-label={page === 'dashboard' ? '经营提示' : undefined}>
      {query.data.items.map((insight) => (
        <InsightStrip key={insight.headline} insight={insight} onAsk={(prompt) => assistant.open(prompt, { page: page === 'dashboard' ? 'dashboard' : 'other' })} onOpenLink={(to) => void navigate({ to })} />
      ))}
      {!!query.data.unavailable?.length && (
        <p className="vc-ag-insight-error" role="status">
          部分经营提示暂时无法核对。
          <button type="button" className="vc-link" onClick={() => void query.refetch()}>重试</button>
        </p>
      )}
    </div>
  )
}
