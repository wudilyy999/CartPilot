import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router'
import { cleanup, render } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { client } from './lib/api'
import { Route } from './routes/shop.$shopId'

afterEach(() => { cleanup(); vi.restoreAllMocks() })

it.each([undefined, '/api/merchant/v1/uploads/objects/3-0123456789abcdef0123456789abcdef'])('店铺页展示店标或文字标识：%s', async (logo) => {
  const shop = { id: '3', name: '声学工坊', wordmark: 'SONIC', logo, rating: 5, followers: 10, coupons: [], opened_at: '2025-01-01' }
  vi.spyOn(client, 'request').mockImplementation(async (path) => {
    if (path === '/shops/3') return shop
    if (path === '/shops/3/products') return { items: [], has_more: false }
    throw new Error(path)
  })
  const root = createRootRoute()
  const page = createRoute({ getParentRoute: () => root, path: '/shop/$shopId', component: Route.options.component })
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/shop/3'] }) })
  const view = render(<QueryClientProvider client={new QueryClient()}><RouterProvider router={router as never} /></QueryClientProvider>)
  const heading = await view.findByRole('heading', { name: shop.name })
  expect(heading.closest('header')?.querySelector('img')?.getAttribute('src')).toBe(logo)
  expect(Boolean(view.queryByText(shop.wordmark))).toBe(!logo)
})
