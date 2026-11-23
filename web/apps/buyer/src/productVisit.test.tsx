import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router'
import { cleanup, render, waitFor } from '@testing-library/react'
import { StrictMode } from 'react'
import { afterEach, expect, it, vi } from 'vitest'
import { client } from './lib/api'
import { Route } from './routes/p.$spuId'

afterEach(() => { cleanup(); vi.restoreAllMocks() })

it('预取详情不计访问，打开已缓存商品时只上报一次真实入口', async () => {
  const product = {
    id: '11', title: '测试商品', brand: 'A', subtitle: '', description: '', images: ['placeholder/headphones'], category: { id: '1', name: '类目' },
    highlights: [], attributes: [], spec_dims: [], skus: [{ id: '1', spec: {}, price_cents: 100, stock_state: 'in_stock', purchase_limit: 2 }],
    rating: 5, review_count: 0, sales_label: '', shop: { id: '101', name: '测试店', wordmark: '', rating: 5, followers: 0 },
    coupons: [], favorited: false, data_notice: '', restock_alerts: [],
  }
  const visits: unknown[] = []
  const request = vi.spyOn(client, 'request').mockImplementation(async (path, init) => {
    if (path === '/products/11') return product
    if (path === '/products/11/views') { visits.push(init); return }
    return new Promise<never>(() => {})
  })
  const queries = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  await queries.prefetchQuery({ queryKey: ['product', '11'], queryFn: () => client.request('/products/11') })
  expect(visits).toHaveLength(0)
  const root = createRootRoute()
  const detail = createRoute({ getParentRoute: () => root, path: '/p/$spuId', validateSearch: Route.options.validateSearch, component: Route.options.component })
  const router = createRouter({ routeTree: root.addChildren([detail]), history: createMemoryHistory({ initialEntries: ['/p/11?source=search'] }) })
  render(<StrictMode><QueryClientProvider client={queries}><RouterProvider router={router as never} /></QueryClientProvider></StrictMode>)
  await waitFor(() => expect(visits).toEqual([{ method: 'POST', body: { source: 'search' } }]), { timeout: 5000 })
  expect(request.mock.calls.filter(([path]) => path === '/products/11')).toHaveLength(1)
})
