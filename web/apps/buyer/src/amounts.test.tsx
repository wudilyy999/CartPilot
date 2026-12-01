import { QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, createRootRoute, createRouter, Outlet, RouterProvider } from '@tanstack/react-router'
import { cleanup, render, screen, within } from '@testing-library/react'
import type { Cart, CheckoutSession } from '@cartpilot/contracts'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { queryClient } from './lib/api'
import { Route as CartRoute } from './routes/cart'
import { Route as CheckoutRoute } from './routes/checkout'

vi.hoisted(() => {
  localStorage.setItem('vc.buyer.session.v2', JSON.stringify({ access_token: 't', refresh_token: 'r', user: { id: 'u-1001', nickname: '林知夏' } }))
})

/**
 * 金额只来自服务端：行价 × 数量之和与服务端的应付金额刻意不一致，
 * 页面上的合计、应付必须原样展示服务端字段，不出现前端自行求和的结果。
 */
const shop = { id: 's-1', name: '远行社', wordmark: 'VOYAGE', rating: 4.7, followers: 100 }
const line = (sku: string, price: number, quantity: number) => ({ sku_id: sku, product_id: `p-${sku}`, title: `商品 ${sku}`, image: 'headphones', spec_label: '标准', price_cents: price, quantity, max_quantity: 10, selected: true, stock_state: 'in_stock' as const })

const cart: Cart = {
  groups: [{ shop, lines: [line('A', 10000, 2), line('B', 5000, 1)] }],
  invalid: [],
  summary: { items_cents: 24777, shop_discount_cents: 3000, platform_discount_cents: 1000, shipping_cents: 0, payable_cents: 20123, selected_count: 3 },
}

const checkout: CheckoutSession = {
  id: 'CK1',
  version: 'v1',
  expires_at: new Date(Date.now() + 15 * 60_000).toISOString(),
  address: { id: 'a1', receiver: '林知夏', phone_masked: '138****5678', region: '上海市 徐汇区', detail: '漕溪北路 88 号', is_default: true } as CheckoutSession['address'],
  shops: [{ shop, lines: [{ sku_id: 'A', title: '商品 A', image: 'headphones', spec_label: '标准', price_cents: 10000, quantity: 2, discount_cents: 0 }], shipping_cents: 0, coupons: [], subtotal_cents: 19900, remark: '' }],
  platform_coupons: [],
  price: { items_cents: 20345, shop_discount_cents: 100, platform_discount_cents: 0, shipping_cents: 0, payable_cents: 18765 },
  warnings: [],
  source: 'cart',
}

const responses: Record<string, unknown> = {
  '/api/buyer/v1/cart': cart,
  '/api/buyer/v1/me/overview': { profile: { id: 'u-1001' } },
  '/api/buyer/v1/checkout/sessions/CK1': checkout,
  '/api/buyer/v1/me/addresses': { items: [checkout.address], limit: 20 },
  '/api/buyer/v1/agent/status': { available: false, reason: '测试' },
}

beforeEach(() => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      const path = new URL(url, 'http://localhost').pathname
      if (!(path in responses)) throw new Error(`测试未准备的接口：${path}`)
      return new Response(JSON.stringify(responses[path]), { status: 200, headers: { 'content-type': 'application/json' } })
    }),
  )
})

afterEach(() => {
  cleanup()
  queryClient.clear()
  vi.unstubAllGlobals()
})

async function renderAt(path: string) {
  await Promise.all([CartRoute.options.component?.preload?.(), CheckoutRoute.options.component?.preload?.()])
  const root = createRootRoute({ component: Outlet })
  const routeTree = root.addChildren([
    CartRoute.update({ getParentRoute: () => root, path: '/cart' } as never),
    CheckoutRoute.update({ getParentRoute: () => root, path: '/checkout' } as never),
  ])
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: [path] }) })
  await router.load()
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router as never} />
    </QueryClientProvider>,
  )
}

describe('金额只来自服务端', () => {
  it('购物车合计展示 summary.payable_cents，而不是行价求和', async () => {
    await renderAt('/cart')
    const total = await screen.findByText('预计应付')
    const row = total.closest('div')!
    expect(within(row).getByText((_, el) => el?.classList.contains('vc-price') === true).textContent).toBe('¥201.23')
    expect(screen.getByText('¥247.77')).toBeTruthy()
    expect(document.body.textContent).not.toContain('¥250.00')
    expect(document.body.textContent).not.toContain('¥210.00')
  })

  it('结算页应付展示 price.payable_cents，小计展示 subtotal_cents', async () => {
    await renderAt('/checkout?session=CK1')
    const label = await screen.findByText('应付')
    const submit = label.closest('.b-co-submit')!
    expect(submit.querySelector('.vc-price')!.textContent).toBe('¥187.65')
    expect(screen.getByText('¥199.00')).toBeTruthy()
    expect(screen.getByText('¥203.45')).toBeTruthy()
    expect(document.body.textContent).not.toContain('¥200.00')
  })
})
