import { QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from '@tanstack/react-router'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { queryClient } from './lib/api'
import { Route as Checkout } from './routes/checkout'

vi.hoisted(() => {
  localStorage.setItem('vc.buyer.session.v2', JSON.stringify({ access_token: 'test', refresh_token: 'test', user: { id: '42' } }))
})

const trade = { trade_no: 'T1', orders: [], pay_amount_cents: 700, pay_deadline: '2026-11-20T12:00:00Z' }
const busy = () => Response.json({ code: 'CHECKOUT_BUSY', message: '下单繁忙', request_id: 'req-1', retryable: true }, { status: 503 })
const timeout = () => Response.json({ code: 'OUTCOME_UNKNOWN', message: '结果未知', request_id: 'req-2', retryable: true }, { status: 504 })

async function renderCheckout(
  submit: () => Response | Promise<Response>,
  lookup: () => Response,
  options: { sessionExpired?: () => boolean; buyer?: () => string } = {},
) {
  const writes: { key: string | null; body: string }[] = []
  const lookups: string[] = []
  const requests: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    requests.push(new URL(url, location.origin).pathname.replace('/api/buyer/v1', ''))
    if (url.endsWith('/me/overview')) return Response.json({ profile: { id: options.buyer?.() ?? '42' } })
    if (url.endsWith('/checkout/sessions/CK1') && options.sessionExpired?.()) {
      return Response.json({ code: 'CHECKOUT_EXPIRED', message: '结算已过期', retryable: false }, { status: 422 })
    }
    if (url.endsWith('/checkout/sessions/CK1')) return Response.json({
      id: 'CK1', version: 'v1', expires_at: new Date(Date.now() + 900_000).toISOString(),
      shops: [], platform_coupons: [], warnings: [], address: { id: 'A1' },
      price: { items_cents: 700, shipping_cents: 0, shop_discount_cents: 0, platform_discount_cents: 0, payable_cents: 700 },
    })
    if (url.endsWith('/me/addresses')) return Response.json({ items: [], limit: 20 })
    if (url.endsWith('/orders') && init.method === 'POST') {
      writes.push({ key: new Headers(init.headers).get('Idempotency-Key'), body: String(init.body) })
      return submit()
    }
    if (url.includes('/orders/by-request/')) {
      lookups.push(url.split('/').at(-1)!)
      return lookup()
    }
    throw new Error(`意外请求 ${url}`)
  }))
  async function mount() {
    await Checkout.options.component?.preload?.()
    const root = createRootRoute({ component: Outlet })
    const router = createRouter({
      routeTree: root.addChildren([
        Checkout.update({ getParentRoute: () => root, path: '/checkout' } as never),
        createRoute({ getParentRoute: () => root, path: '/pay/$tradeNo', component: () => <p>进入收银台</p> }),
        createRoute({ getParentRoute: () => root, path: '/orders', component: () => <p>待付款列表</p> }),
      ]),
      history: createMemoryHistory({ initialEntries: ['/checkout?session=CK1'] }),
    })
    await router.load()
    render(<QueryClientProvider client={queryClient}><RouterProvider router={router as never} /></QueryClientProvider>)
    return router
  }
  const router = await mount()
  return { writes, lookups, requests, router, refresh }

  function refresh() {
    cleanup()
    queryClient.clear()
    return mount()
  }
}

afterEach(() => {
  cleanup()
  queryClient.clear()
  sessionStorage.clear()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

it('首次繁忙停在结算页，人工重试沿用原键和请求体', async () => {
  const submit = vi.fn(() => Response.json(trade)).mockImplementationOnce(busy)
  const { writes, lookups } = await renderCheckout(submit, () => Response.json({ status: 'not_found' }))
  fireEvent.click(await screen.findByRole('button', { name: '提交订单' }))
  const retry = await screen.findByRole('button', { name: '重试提交' })
  expect(screen.getByText(/本次提交未受理/)).toBeTruthy()
  expect(lookups).toEqual([])
  expect(writes).toHaveLength(1)
  expect(writes[0].key).toBeTruthy()
  expect(JSON.parse(writes[0].body)).toEqual({ checkout_session_id: 'CK1', version: 'v1' })
  fireEvent.click(retry)
  await screen.findByText('进入收银台')
  expect(writes).toEqual([writes[0], writes[0]])
  expect(lookups).toEqual([])
})

it('前次结果未知，补交被拒且持续查无单时留在结算页，人工继续时先查原单', async () => {
  let visible = false
  const submit = vi.fn(busy).mockImplementationOnce(timeout)
  const { writes, lookups, router } = await renderCheckout(submit, () => Response.json(visible ? { status: 'created', trade } : { status: 'not_found' }))
  const start = await screen.findByRole('button', { name: '提交订单' })
  vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
  await act(async () => { fireEvent.click(start) })
  await act(async () => { await vi.advanceTimersByTimeAsync(11_000) })
  const resume = screen.getByRole('button', { name: '继续核对' })
  expect(router.state.location.pathname).toBe('/checkout')
  expect(writes).toHaveLength(2)
  expect(writes[1]).toEqual(writes[0])
  expect(lookups.length).toBeGreaterThan(1)
  visible = true
  await act(async () => { fireEvent.click(resume) })
  await act(async () => { await vi.advanceTimersByTimeAsync(1_000) })
  vi.useRealTimers()
  await waitFor(() => expect(router.state.location.pathname).toBe('/pay/T1'))
  expect(writes).toHaveLength(2)
  expect(new Set(lookups)).toEqual(new Set([writes[0].key]))
})

it('明确繁忙后刷新先查原键，人工重试保留相同的键和版本', async () => {
  const submit = vi.fn(() => Response.json(trade)).mockImplementationOnce(busy)
  const page = await renderCheckout(submit, () => Response.json({ status: 'not_found' }))
  fireEvent.click(await screen.findByRole('button', { name: '提交订单' }))
  await screen.findByRole('button', { name: '重试提交' })
  const first = page.writes[0]
  const before = page.requests.length
  await page.refresh()
  const retry = await screen.findByRole('button', { name: '重试提交' })
  expect(page.requests.slice(before, before + 3)).toEqual(['/me/overview', `/orders/by-request/${first.key}`, '/checkout/sessions/CK1'])
  expect(page.writes).toHaveLength(1)
  fireEvent.click(retry)
  await screen.findByText('进入收银台')
  expect(page.writes).toEqual([first, first])
  expect(sessionStorage.length).toBe(0)
})

it('首次 POST 回执丢失且会话已删除，刷新直接找回原单，全程只有一次 POST', async () => {
  let expired = false
  let atSend: string | null = null
  const page = await renderCheckout(() => {
    atSend = sessionStorage.getItem('vc.buyer.checkout.v1.42:CK1')
    expired = true
    return timeout()
  }, () => Response.json({ status: 'created', trade }), { sessionExpired: () => expired })
  fireEvent.click(await screen.findByRole('button', { name: '提交订单' }))
  await screen.findByText('正在确认下单结果')
  const first = page.writes[0]
  expect(JSON.parse(atSend!)).toEqual({ key: first.key, version: 'v1', state: 'pending' })
  const before = page.requests.length
  const refreshed = await page.refresh()
  await screen.findByText('进入收银台')
  expect(refreshed.state.location.pathname).toBe('/pay/T1')
  expect(page.requests.slice(before)).not.toContain('/checkout/sessions/CK1')
  expect(page.lookups).toEqual([first.key])
  expect(page.writes).toEqual([first])
  expect(sessionStorage.length).toBe(0)
})

it('同一结算链接换买家后看不到旧请求，原买家重新登录仍能核对', async () => {
  let buyer = '42'
  const page = await renderCheckout(busy, () => Response.json({ status: 'not_found' }), { buyer: () => buyer })
  fireEvent.click(await screen.findByRole('button', { name: '提交订单' }))
  await screen.findByRole('button', { name: '重试提交' })
  buyer = '43'
  await page.refresh()
  await screen.findByRole('button', { name: '提交订单' })
  expect(page.lookups).toEqual([])
  buyer = '42'
  await page.refresh()
  await screen.findByRole('button', { name: '重试提交' })
  expect(page.lookups).toEqual([page.writes[0].key])
})

it('确定的业务拒绝清理记录，刷新可以重新确认结算', async () => {
  const page = await renderCheckout(() => Response.json({ code: 'OUT_OF_STOCK', message: '库存不足', retryable: false }, { status: 422 }), () => Response.json({ status: 'not_found' }))
  fireEvent.click(await screen.findByRole('button', { name: '提交订单' }))
  await screen.findByText(/库存不足/)
  expect(sessionStorage.length).toBe(0)
  await page.refresh()
  await screen.findByRole('button', { name: '提交订单' })
  expect(page.lookups).toEqual([])
})

it('未决请求刷新时暂时查无单，保留原键等待核对，即使试算已过期', async () => {
  let expired = false
  const page = await renderCheckout(() => {
    expired = true
    return timeout()
  }, () => Response.json({ status: 'not_found' }), { sessionExpired: () => expired })
  fireEvent.click(await screen.findByRole('button', { name: '提交订单' }))
  await screen.findByText('正在确认下单结果')
  const before = page.requests.length
  await page.refresh()
  await screen.findByRole('button', { name: '继续核对' })
  expect(page.requests.slice(before)).toEqual(['/me/overview', `/orders/by-request/${page.writes[0].key}`])
  expect(page.writes).toHaveLength(1)
  expect(screen.queryByText('回到购物车')).toBeNull()
})

it('首次明确繁忙后，刷新查无原单且试算过期，可以重新结算', async () => {
  let expired = false
  const page = await renderCheckout(busy, () => Response.json({ status: 'not_found' }), { sessionExpired: () => expired })
  fireEvent.click(await screen.findByRole('button', { name: '提交订单' }))
  await screen.findByRole('button', { name: '重试提交' })
  expired = true
  await page.refresh()
  await screen.findByText('回到购物车')
  expect(page.lookups).toEqual([page.writes[0].key])
  expect(page.writes).toHaveLength(1)
  expect(sessionStorage.length).toBe(0)
})
