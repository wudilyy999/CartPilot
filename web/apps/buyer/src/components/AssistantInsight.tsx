import { useQuery } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { ApiError } from '@cartpilot/api-client'
import { InsightStrip } from '@cartpilot/agent-ui'
import type { AgentInsight, PageContext, SavingsStep } from '@cartpilot/contracts'
import { Button } from '@cartpilot/ui'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { useAgentStatus, useAsk } from '../lib/assistant'
import { useSession } from '../lib/session'
import { useUi } from '../lib/ui'

type Target = { page: 'product'; product_id: string } | { page: 'cart' } | { page: 'order'; order_no: string }

const refresh = () => {
  for (const key of ['agent-insight', 'cart', 'cart-count', 'quote', 'my-coupons', 'overview']) void queryClient.invalidateQueries({ queryKey: [key] })
}

/** 凑单步骤的一键操作：领券、加购走与页面按钮相同的接口，结果以服务端为准后重新试算。 */
function StepAction({ step }: { step: SavingsStep }) {
  const toast = useUi((s) => s.toast)
  const run = useAction(
    (_: null, key) =>
      step.kind === 'claim'
        ? client.request(`/coupons/${step.template_id}/claims`, { method: 'POST', idempotencyKey: key })
        : client.request<{ notice?: string }>('/cart/items', { method: 'POST', body: { sku_id: step.sku_id, quantity: 1 }, idempotencyKey: key }),
    {
      onSuccess: () => {
        toast(step.kind === 'claim' ? '已领取，结算时自动使用' : '已加入购物车', 'success')
        refresh()
      },
      onError: (error) => toast(error.message, 'danger', error instanceof ApiError ? `请求号 ${error.body.request_id}` : undefined),
    },
  )
  return (
    <Button size="sm" variant="secondary" loading={run.isPending} onClick={() => run.mutate(null)} aria-label={step.kind === 'claim' ? step.label : `加购「${step.label}」`}>
      {step.kind === 'claim' ? '领取' : '加购'}
    </Button>
  )
}

/**
 * 页面内的助手提示（P-B04/P-B06/P-B11）：数字由平台规则直接算出，不经过模型；
 * 展开可看对比表、凑单明细或可退金额，“问问助手”才会带着页面上下文启动一次对话。
 * 助手降级（503）时整块不出现，页面其他功能不受影响。
 */
export function AssistantInsight({ target, defaultOpen = false }: { target: Target; defaultOpen?: boolean }) {
  const signedIn = Boolean(useSession())
  const agent = useAgentStatus()
  const ask = useAsk()
  const navigate = useNavigate()
  const id = target.page === 'product' ? target.product_id : target.page === 'order' ? target.order_no : ''
  const query = useQuery({
    queryKey: ['agent-insight', target.page, id],
    queryFn: () => client.request<{ insight: AgentInsight | null }>('/agent/insights', { query: target }),
    enabled: signedIn && agent.data?.available === true,
    staleTime: 20_000,
  })
  if (query.isError) {
    if (query.error instanceof ApiError && query.error.status === 503) return null
    return (
      <p className="vc-ag-insight-error" role="status">
        助手提示没能加载：{query.error.message}
        <button type="button" className="vc-link" onClick={() => void query.refetch()}>
          重试
        </button>
      </p>
    )
  }
  const insight = query.data?.insight
  if (!insight) return null
  const context: PageContext = target
  return (
    <InsightStrip
      insight={insight}
      defaultOpen={defaultOpen}
      onAsk={(prompt) => ask(prompt, context)}
      onOpenProduct={(p) => void navigate({ to: '/p/$spuId', params: { spuId: p.id }, search: { source: 'assistant' } })}
      stepAction={(step) => <StepAction step={step} />}
    />
  )
}
