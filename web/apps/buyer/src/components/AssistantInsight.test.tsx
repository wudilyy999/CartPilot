import { QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from '@tanstack/react-router'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { AgentInsight } from '@cartpilot/contracts'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { queryClient } from '../lib/api'
import { AssistantInsight } from './AssistantInsight'

vi.hoisted(() => {
  localStorage.setItem('vc.buyer.session.v2', JSON.stringify({ access_token: 't', refresh_token: 'r', user: { id: 'u-1001', nickname: '林知夏' } }))
})

const price = (items: number, discount: number, payable: number) => ({ items_cents: items, shop_discount_cents: discount, platform_discount_cents: 0, shipping_cents: 0, payable_cents: payable })

/** 金额刻意与“前端自己能算出的数”不一致，页面必须原样展示平台试算结果。 */
const insight: AgentInsight = {
  headline: '再加 ¥39，一共能多省 ¥30.90',
  detail: '领券直接省 ¥15.90，凑单再省 ¥15。',
  tone: 'positive',
  sources: ['平台价格试算'],
  verified_at: new Date().toISOString(),
  ask: { label: '还有更省的吗', prompt: '帮我凑单省钱' },
  card: {
    kind: 'savings',
    title: '凑单与用券方案',
    source: '平台价格试算',
    verified_at: new Date().toISOString(),
    before: price(89500, 3000, 86511),
    after: price(93400, 6090, 87322),
    steps: [
      { kind: 'claim', template_id: 'ct-s2', label: '领取「数码 95 折」', detail: '声电研究所', gain_cents: 1590 },
      { kind: 'add', sku_id: 'SKU-9', product_id: 'P9', label: '防水鞋袋两只装', detail: '灰色', image: 'shoe-bags', price_cents: 3900, gain_cents: 1500 },
    ],
  },
}

let insightResponse: { status: number; body: unknown }
const calls: { path: string; method: string; key: string | null }[] = []

beforeEach(() => {
  calls.length = 0
  insightResponse = { status: 200, body: { insight } }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init: RequestInit) => {
      const path = new URL(url, 'http://localhost').pathname
      calls.push({ path, method: init.method ?? 'GET', key: (init.headers as Record<string, string>)['Idempotency-Key'] ?? null })
      const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
      if (path === '/api/buyer/v1/agent/status') return json(200, { available: true, model_label: '测试' })
      if (path === '/api/buyer/v1/agent/insights') return json(insightResponse.status, insightResponse.body)
      if (path === '/api/buyer/v1/coupons/ct-s2/claims') return json(201, { id: 'uc-9' })
      throw new Error(`测试未准备的接口：${path}`)
    }),
  )
})

afterEach(() => {
  cleanup()
  queryClient.clear()
  vi.unstubAllGlobals()
})

function renderInsight() {
  const root = createRootRoute({ component: () => <AssistantInsight target={{ page: 'cart' }} defaultOpen /> })
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ['/'] }) })
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router as never} />
    </QueryClientProvider>,
  )
}

describe('页面内助手提示', () => {
  it('凑单明细原样展示平台试算的应付与每步优惠', async () => {
    renderInsight()
    expect(await screen.findByText('再加 ¥39，一共能多省 ¥30.90')).toBeTruthy()
    expect(screen.getByText('¥865.11')).toBeTruthy()
    expect(screen.getByText('¥873.22')).toBeTruthy()
    expect(screen.getByText('省 ¥15.90')).toBeTruthy()
    expect(screen.getByText('省 ¥15.00')).toBeTruthy()
    expect(screen.getByText('多省 ¥30.90')).toBeTruthy()
    expect(screen.getAllByText(/刚刚核对/)).toHaveLength(2)
  })

  it('一键领券走领券接口并带幂等键，成功后重新获取提示', async () => {
    renderInsight()
    fireEvent.click(await screen.findByRole('button', { name: '领取「数码 95 折」' }))
    await waitFor(() => expect(calls.some((c) => c.path === '/api/buyer/v1/coupons/ct-s2/claims' && c.method === 'POST' && c.key)).toBe(true))
    await waitFor(() => expect(calls.filter((c) => c.path === '/api/buyer/v1/agent/insights')).toHaveLength(2))
  })

  it('助手降级（503）时整块不出现', async () => {
    insightResponse = { status: 503, body: { code: 'DEGRADED', message: '助手暂时不可用', request_id: 'req_1', retryable: true } }
    renderInsight()
    await waitFor(() => expect(calls.some((c) => c.path === '/api/buyer/v1/agent/insights')).toBe(true))
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(screen.queryByLabelText('助手提示')).toBeNull()
    expect(screen.queryByRole('status')).toBeNull()
  })
})
