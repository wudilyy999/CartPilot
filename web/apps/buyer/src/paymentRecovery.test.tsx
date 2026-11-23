import { QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from '@tanstack/react-router'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { mockPaymentPath } from './components/ResumePayment'
import { queryClient } from './lib/api'
import { Route as Cashier } from './routes/pay.$tradeNo'
import { Route as Result } from './routes/pay.result'

vi.hoisted(() => {
  localStorage.setItem('vc.buyer.session.v2', JSON.stringify({ access_token: 'test', refresh_token: 'test', user: { id: '42' } }))
})

const active = { trade_no: 'T1', status: 'paying' as const, payment_no: 'P1', pay_cents: 100, first_order_no: 'O1', resume_available: true }
const recovered = { ...active, redirect_url: '/paymock/pay/P1?confirm=fixture' }

function renderPay(path: string) {
  const root = createRootRoute({ component: Outlet })
  const routes = root.addChildren([
    createRoute({ getParentRoute: () => root, path: '/pay/$tradeNo', component: Cashier.options.component }),
    createRoute({ getParentRoute: () => root, path: '/pay/result', component: Result.options.component, validateSearch: Result.options.validateSearch }),
  ])
  const router = createRouter({ routeTree: routes, history: createMemoryHistory({ initialEntries: [path] }) })
  render(<QueryClientProvider client={queryClient}><RouterProvider router={router as never} /></QueryClientProvider>)
}

afterEach(() => {
  cleanup()
  queryClient.clear()
  vi.unstubAllGlobals()
})

it('发起支付响应丢失后仍在收银台，可恢复回查到的原支付单', async () => {
  const writes: unknown[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    if (url.endsWith('/cashier')) return Response.json({
      trade_no: 'T1', pay_cents: 100, status: 'pending_payment', pay_deadline: new Date(Date.now() + 600_000).toISOString(),
      orders: [{ order_no: 'O1' }], channels: [{ id: 'mockpay_wallet', label: '模拟钱包', description: '模拟支付' }],
    })
    if (url.endsWith('/payment-status')) return Response.json(writes.length ? active : { ...active, status: 'created' })
    if (!url.endsWith('/payments')) throw new Error(`意外请求：${url}`)
    const body = JSON.parse(String(init.body))
    writes.push(body)
    if (body.channel) return Response.json({ code: 'OUTCOME_UNKNOWN', message: '结果未知', request_id: 'test', retryable: true }, { status: 504 })
    return Response.json(recovered)
  }))
  renderPay('/pay/T1')
  const start = await screen.findByRole<HTMLButtonElement>('button', { name: '去支付' })
  await waitFor(() => expect(start.disabled).toBe(false))
  fireEvent.click(start)
  const resume = await screen.findByRole('button', { name: '继续模拟付款' }, { timeout: 4000 })
  expect(screen.getByText('原模拟支付单待确认')).toBeTruthy()
  expect(screen.queryByRole('button', { name: '去支付' })).toBeNull()
  fireEvent.click(resume)
  await waitFor(() => expect(writes).toEqual([{ channel: 'mockpay_wallet' }, { resume_payment_no: 'P1' }]))
})

it('直接打开结果页也可以恢复原支付单', async () => {
  const writes: unknown[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    if (url.endsWith('/payment-status')) return Response.json(active)
    if (!url.endsWith('/payments')) throw new Error(`意外请求：${url}`)
    writes.push(JSON.parse(String(init.body)))
    return Response.json(recovered)
  }))
  renderPay('/pay/result?trade=T1')
  fireEvent.click(await screen.findByRole('button', { name: '继续模拟付款' }))
  await waitFor(() => expect(writes).toEqual([{ resume_payment_no: 'P1' }]))
})

it('恢复只接受绑定本交易和原支付单的同源签名路径', () => {
  expect(mockPaymentPath(recovered, 'T1', 'P1')).toBe(new URL(recovered.redirect_url, location.origin).href)
  expect(() => mockPaymentPath(recovered, 'T1', 'P2')).toThrow(/有效凭证/)
  expect(() => mockPaymentPath({ ...recovered, redirect_url: '//example.com/paymock/pay/P1?confirm=x' }, 'T1', 'P1')).toThrow(/不在本站/)
  expect(() => mockPaymentPath({ ...recovered, redirect_url: '/paymock/pay/P1' }, 'T1', 'P1')).toThrow(/不匹配/)
})
