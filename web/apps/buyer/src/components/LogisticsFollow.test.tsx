import { QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from '@tanstack/react-router'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { queryClient } from '../lib/api'
import { LogisticsFollow } from './LogisticsFollow'

vi.hoisted(() => localStorage.setItem('vc.buyer.session.v2', JSON.stringify({ access_token: 'test', refresh_token: 'test-refresh', user: { id: 'synthetic-buyer', nickname: '合成买家' } })))
const order = { order_no: 'owned-order', status: 'shipped' as const, shipment: { carrier: 'LOCAL', waybill_no: 'test-waybill', events: [] } }
const calls: { path: string; key: string; body: unknown }[] = []
let statuses: number[]
beforeEach(() => {
  statuses = [200]
  calls.length = 0
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    const status = statuses.shift() ?? 200
    calls.push({ path: new URL(url, 'http://localhost').pathname, key: (init.headers as Record<string, string>)['Idempotency-Key'], body: JSON.parse(String(init.body)) })
    return new Response(JSON.stringify(status === 200 ? { id: 'rule', status: 'active' } : { code: 'TEMPORARY', message: '暂时失败', request_id: 'synthetic-request', retryable: true }), { status, headers: { 'content-type': 'application/json' } })
  }))
})
afterEach(() => { cleanup(); queryClient.clear(); vi.unstubAllGlobals(); vi.restoreAllMocks() })
function show(value: Parameters<typeof LogisticsFollow>[0]['order']) {
  const root = createRootRoute({ component: () => <LogisticsFollow order={value} /> })
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ['/'] }) })
  render(<QueryClientProvider client={queryClient}><RouterProvider router={router as never} /></QueryClientProvider>)
}
it('点击后才提交明确授权并刷新订单与提醒列表', async () => {
  const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
  show(order)
  await screen.findByRole('button', { name: '开启物流异常提醒' })
  expect(calls).toHaveLength(0)
  fireEvent.click(screen.getByRole('button', { name: '开启物流异常提醒' }))
  await waitFor(() => expect(calls).toHaveLength(1))
  expect(calls[0].path).toBe('/api/buyer/v1/orders/owned-order/logistics-follow')
  expect(calls[0].body).toEqual({ enabled: true })
  expect(calls[0].key).toBeTruthy()
  await waitFor(() => expect(invalidate).toHaveBeenCalledWith({ queryKey: ['order', 'owned-order'] }))
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ['automations'] })
})
it('不确定回执重试沿用同一授权键', async () => {
  statuses = [500, 200]
  show(order)
  fireEvent.click(await screen.findByRole('button', { name: '开启物流异常提醒' }))
  await waitFor(() => expect(calls).toHaveLength(2), { timeout: 6000 })
  expect(calls[0].key).toBe(calls[1].key)
  expect(calls[0].body).toEqual(calls[1].body)
})
it('暂停状态保留管理入口且不会隐式恢复', async () => {
  show({ ...order, logistics_follow: { id: 'rule', status: 'paused', trigger_count: 0 } })
  await screen.findByRole('link', { name: /物流异常提醒已暂停/ })
  expect(screen.queryByRole('button')).toBeNull()
  expect(calls).toHaveLength(0)
})
it('签收后不显示开启入口', async () => {
  show({ ...order, shipment: { ...order.shipment, delivered_at: '2026-12-05T00:00:00Z' } })
  await new Promise((resolve) => setTimeout(resolve, 30))
  expect(screen.queryByRole('button')).toBeNull()
  expect(calls).toHaveLength(0)
})
