import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import type { MerchantDashboard } from '@cartpilot/contracts'
import { afterEach, expect, it, vi } from 'vitest'
import { meQuery } from '../../lib/me'
import { Route } from './index'

vi.mock('../../components/Chart', () => ({ Chart: () => null }))
vi.mock('../../components/MerchantInsights', () => ({ MerchantInsights: () => null }))

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

it.each([
  { name: '有权限且有公告', canRead: true, items: [{ id: '5', title: '测试：平台通知', created_at: '2026-11-18T16:00:00Z' }] },
  { name: '有权限但没有公告', canRead: true, items: [] },
  { name: '没有消息权限', canRead: false, items: [] },
])('区分真实零值与不可用，平台公告：$name', async ({ canRead, items }) => {
  const dashboard: Omit<MerchantDashboard, 'todos'> = {
    today: { pay_cents: 0, orders: 0, visitors: null, conversion: null, compare: { pay_cents: null, orders: 0, visitors: null, conversion: null } },
    trend: [],
    updated_at: '2026-11-18T16:30:00.000Z',
  }
  const fetch = vi.fn(async (url: string) => {
    const path = url.replace('/api/merchant/v1', '')
    switch (path) {
      case '/dashboard/today': return Response.json(dashboard)
      case '/dashboard/todos': return Response.json({ todos: [] })
      case '/messages?type=platform': return Response.json({ items })
      default: throw new Error(`意外的请求：${path}`)
    }
  })
  vi.stubGlobal('fetch', fetch)
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  queryClient.setQueryData(meQuery.queryKey, {
    staff: { name: '测试商家' }, shop: { id: '101', name: '测试店铺' }, permissions: canRead ? ['messages.view'] : [],
  })
  const root = createRootRoute()
  const home = createRoute({ getParentRoute: () => root, path: '/', component: Route.options.component })
  const messages = createRoute({ getParentRoute: () => root, path: '/messages' })
  const router = createRouter({ routeTree: root.addChildren([home, messages]), history: createMemoryHistory({ initialEntries: ['/'] }) })
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router as never} />
    </QueryClientProvider>,
  )

  expect(await screen.findByText('¥0.00')).toBeTruthy()
  expect(screen.getByText('0')).toBeTruthy()
  expect(screen.getByText('无法与昨日同时段比较')).toBeTruthy()
  expect(screen.getByText('与昨日同时段持平')).toBeTruthy()
  expect(screen.getAllByText('不可用')).toHaveLength(2)
  expect(screen.getByText(/11\/19.*00:30（北京时间）/)).toBeTruthy()
  if (canRead) {
    await waitFor(() => expect(queryClient.getQueryState(['messages', 'dashboard-platform', '101'])?.status).toBe('success'))
  }
  if (items.length > 0) {
    expect(await screen.findByText(items[0].title)).toBeTruthy()
  } else {
    expect(screen.queryByRole('heading', { name: '平台公告' })).toBeNull()
  }
  expect(fetch.mock.calls.filter(([url]) => url.endsWith('/messages?type=platform'))).toHaveLength(canRead ? 1 : 0)
})
