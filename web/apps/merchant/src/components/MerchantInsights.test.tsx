import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { AgentInsight, PageContext } from '@cartpilot/contracts'
import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest'
import { AssistantContext } from '../lib/assistant'
import { MerchantInsights } from './MerchantInsights'

/** 截止时间、建议补货量都与“前端自己能算出的数”无关，页面必须原样展示平台计算结果。 */
const restock: AgentInsight = {
  headline: '3 个规格已售罄，2 个不够卖 7 天',
  detail: '最该先补的是「硅胶食品保鲜袋」雾灰，近 30 天每天卖 9.8 件。',
  tone: 'attention',
  sources: ['实时库存', '近 30 天销量'],
  verified_at: new Date().toISOString(),
  ask: { label: '生成补货单', prompt: '帮我按销量生成补货单' },
  link: { label: '去库存', to: '/inventory?low_only=1' },
  card: {
    kind: 'restock',
    title: '补货清单',
    source: '实时库存 · 近 30 天销量',
    verified_at: new Date().toISOString(),
    total: 5,
    items: [
      { sku_id: 'R24-42', product_id: 'R24', title: '硅胶食品保鲜袋', spec_label: '雾灰', image: 'food-bag', available: 0, daily_sales: 9.8, suggested: 295, link: '/inventory?q=R24-42' },
      { sku_id: 'R02-3', product_id: 'R02', title: 'U 型航空颈枕', spec_label: '石墨黑', image: 'neck-pillow', available: 27, daily_sales: 9.3, suggested: 253, link: '/inventory?q=R02-3' },
    ],
  },
}

/** 一条已过期、一条到期会自动同意：截止与自动处理文字都来自平台。 */
const aftersale: AgentInsight = {
  headline: '2 个售后 12 小时内要处理',
  detail: '最急的是「降噪蓝牙耳机」：买家已寄回，等你确认收货，已超过处理时限 2 小时，到期自动确认收货并退款。',
  tone: 'attention',
  sources: ['售后状态', '平台超时规则'],
  verified_at: new Date().toISOString(),
  ask: { label: '先处理哪几个', prompt: '哪些售后快到处理时限了，先处理哪几个？' },
  link: { label: '去处理', to: '/aftersale' },
  card: {
    kind: 'aftersale_deadline',
    title: '快到处理时限的售后',
    source: '售后状态 · 平台超时规则',
    verified_at: new Date().toISOString(),
    total: 2,
    items: [
      { as_no: 'R1', title: '降噪蓝牙耳机 · 曜石黑', image: 'headphones', type: 'return_refund', stage: 'returned', reason: '质量问题', amount_cents: 59900, deadline: new Date(Date.now() - 2.5 * 3600_000).toISOString(), on_expire: '到期自动确认收货并退款', link: '/aftersale/R1' },
      { as_no: 'R2', title: '铝框万向轮行李箱 · 28寸', image: 'suitcase', type: 'refund_only', stage: 'requested', reason: '尺码或规格不合适', amount_cents: 56900, deadline: new Date(Date.now() + 10.5 * 3600_000).toISOString(), on_expire: '到期自动同意并退款', link: '/aftersale/R2' },
    ],
  },
}

let response: { status: number; body: unknown }
const calls: string[] = []
let open: Mock<(prompt?: string, context?: PageContext) => void>

beforeEach(() => {
  calls.length = 0
  open = vi.fn<(prompt?: string, context?: PageContext) => void>()
  response = { status: 200, body: { items: [restock] } }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      const parsed = new URL(url, 'http://localhost')
      calls.push(parsed.pathname + parsed.search)
      if (parsed.pathname === '/api/merchant/v1/agent/insights') return new Response(JSON.stringify(response.body), { status: response.status, headers: { 'content-type': 'application/json' } })
      throw new Error(`测试未准备的接口：${parsed.pathname}`)
    }),
  )
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function renderAt(available = true) {
  const root = createRootRoute()
  const home = createRoute({ getParentRoute: () => root, path: '/', component: () => <MerchantInsights page="dashboard" /> })
  const inventory = createRoute({ getParentRoute: () => root, path: '/inventory', component: () => <p>库存页</p> })
  const detail = createRoute({ getParentRoute: () => root, path: '/aftersale/$asNo', component: () => <p>售后详情</p> })
  const router = createRouter({ routeTree: root.addChildren([home, inventory, detail]), history: createMemoryHistory({ initialEntries: ['/'] }) })
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <AssistantContext.Provider value={{ available, open }}>
        <RouterProvider router={router as never} />
      </AssistantContext.Provider>
    </QueryClientProvider>,
  )
  return router
}

describe('商家主动提示', () => {
  it('按页面请求提示，展开后原样展示平台给出的库存与建议补货量', async () => {
    renderAt()
    expect(await screen.findByText('3 个规格已售罄，2 个不够卖 7 天')).toBeTruthy()
    expect(calls).toEqual(['/api/merchant/v1/agent/insights?page=dashboard'])
    fireEvent.click(screen.getByRole('button', { name: '查看补货清单' }))
    expect(screen.getByText('已售罄')).toBeTruthy()
    expect(screen.getByText('建议补 295')).toBeTruthy()
    expect(screen.getByText('可售 27')).toBeTruthy()
    expect(screen.getByText('共 5 个规格，这里列出最急的 2 个规格')).toBeTruthy()
  })

  it('追问带着页面上下文打开助手，“去库存”与清单行跳到处理页面', async () => {
    const router = renderAt()
    fireEvent.click(await screen.findByRole('button', { name: '生成补货单' }))
    expect(open).toHaveBeenCalledWith('帮我按销量生成补货单', { page: 'dashboard' })
    fireEvent.click(screen.getByRole('button', { name: /去库存/ }))
    await waitFor(() => expect(router.state.location.href).toBe('/inventory?low_only=1'))
  })

  it('售后提示列出剩余时间、到期后的自动处理，清单行打开售后详情', async () => {
    response = { status: 200, body: { items: [aftersale] } }
    const router = renderAt()
    fireEvent.click(await screen.findByRole('button', { name: '查看售后' }))
    expect(screen.getByText('已超时 2 小时')).toBeTruthy()
    expect(screen.getByText('还剩 10 小时')).toBeTruthy()
    expect(screen.getByText('到期自动确认收货并退款')).toBeTruthy()
    expect(screen.getByText('到期自动同意并退款')).toBeTruthy()
    expect(screen.getByText(/买家已寄回，待确认收货/)).toBeTruthy()
    expect(screen.getByText(/仅退款 · 尺码或规格不合适/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: /铝框万向轮行李箱/ }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/aftersale/R2'))
  })

  it('助手不可用时不请求；接口返回 503 时整块不出现', async () => {
    renderAt(false)
    await new Promise((resolve) => setTimeout(resolve, 30))
    expect(calls).toHaveLength(0)
    cleanup()
    response = { status: 503, body: { code: 'DEGRADED', message: '助手暂时不可用', request_id: 'req_1', retryable: true } }
    renderAt()
    await waitFor(() => expect(calls).toHaveLength(1))
    await new Promise((resolve) => setTimeout(resolve, 30))
    expect(screen.queryByLabelText('助手提示')).toBeNull()
    expect(screen.queryByRole('status')).toBeNull()
  })
})
