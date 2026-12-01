import { useQuery } from '@tanstack/react-query'
import { useNavigate, useRouterState } from '@tanstack/react-router'
import type { AgentStatus, PageContext } from '@cartpilot/contracts'
import { client } from './api'
import { useSession } from './session'
import { useUi } from './ui'

/** 助手可用状态（GET /agent/status）；仅登录后查询。 */
export function useAgentStatus() {
  const signedIn = Boolean(useSession())
  return useQuery({ queryKey: ['agent-status'], queryFn: () => client.request<AgentStatus>('/agent/status'), enabled: signedIn, staleTime: 30_000 })
}

/** 当前页面上下文：助手面板自动携带（docs/platform/02 §3）。 */
export function usePageContext(): PageContext {
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  const search = useRouterState({ select: (s) => s.location.search as Record<string, unknown> })
  const product = pathname.match(/^\/p\/([^/]+)/)
  if (product) return { page: 'product', product_id: product[1] }
  const order = pathname.match(/^\/orders\/([^/]+)/)
  if (order) return { page: 'order', order_no: order[1] }
  const as = pathname.match(/^\/aftersale\/(R[^/]+)/)
  if (as) return { page: 'aftersale', as_no: as[1] }
  if (pathname === '/cart') return { page: 'cart' }
  if (pathname === '/checkout') return { page: 'checkout' }
  if (pathname === '/search') return { page: 'search', query: typeof search.q === 'string' ? search.q : undefined }
  if (pathname === '/') return { page: 'home' }
  return { page: 'other' }
}

/** 页面内入口：打开侧栏并预填问题；未登录先去登录。 */
export function useAsk() {
  const signedIn = Boolean(useSession())
  const navigate = useNavigate()
  const href = useRouterState({ select: (s) => s.location.href })
  const ask = useUi((s) => s.askAssistant)
  return (prompt?: string, context?: PageContext) => {
    if (!signedIn) {
      void navigate({ to: '/login', search: { redirect: href } })
      return
    }
    ask(prompt, context)
  }
}
