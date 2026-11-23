import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router'
import { App } from 'antd'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import { meQuery } from '../../lib/me'
import { Route } from './finance'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

beforeAll(async () => { await Route.options.component?.preload?.() })

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal('matchMedia', (media: string) => ({ media, matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {} }))
  vi.stubGlobal('scrollTo', () => {})
})

async function renderFinance(path: string, permissions = ['finance.view']) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(meQuery.queryKey, { permissions })
  const root = createRootRoute()
  const app = createRoute({ getParentRoute: () => root, id: '_app' })
  const finance = Route.update({ getParentRoute: () => app, path: '/finance', id: '/finance' } as never)
  const router = createRouter({
    routeTree: root.addChildren([app.addChildren([finance])]),
    history: createMemoryHistory({ initialEntries: [path] }),
  })
  await router.load()
  render(<QueryClientProvider client={client}><App><RouterProvider router={router as never} /></App></QueryClientProvider>)
}

it('按原单刷新模拟打款进度与冻结余额', async () => {
  let finished = false
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    const path = new URL(url, 'http://localhost').pathname
    if (path.endsWith('/finance/account')) return Response.json({
      shop_id: '5', staff_id: '1', available_cents: finished ? 700 : 0,
      frozen_cents: finished ? 0 : 1400, pending_cents: 0, min_withdraw_cents: 100,
    })
    if (path.endsWith('/finance/withdrawals')) return Response.json({
      items: ['1', '2'].map((id) => ({
        id, amount_cents: 700, created_at: '2026-11-20T00:00:00Z',
        status: finished ? (id === '1' ? 'paid' : 'failed') : 'paying',
      })),
      page: 1, page_size: 10, total: 2,
    })
    throw new Error(`意外请求 ${path}`)
  }))
  await renderFinance('/finance?tab=withdrawals')
  expect(await screen.findAllByText('打款中')).toHaveLength(2)
  expect(screen.getByText('¥14.00')).toBeTruthy()
  finished = true
  fireEvent.click(screen.getByRole('button', { name: '刷新余额与进度' }))
  expect(await screen.findByText('已打款')).toBeTruthy()
  expect(await screen.findByText('打款失败，已退回')).toBeTruthy()
  expect(screen.queryByText('¥14.00')).toBeNull()
})

it('流水可续页，结算单展示当期金额并按订单游标翻页', async () => {
  const statement = {
    id: '333', period: '2026-11-20 03:00 截止', status: 'settled', settled_at: '2026-11-20T01:00:00Z',
    order_count: 2, gross_cents: 2000, commission_cents: 160, refund_cents: 450, subsidy_cents: 150, net_cents: 1540,
  }
  vi.stubGlobal('fetch', vi.fn(async (input: string) => {
    const url = new URL(input, 'http://localhost')
    const path = url.pathname
    const cursor = url.searchParams.get('cursor')
    if (path.endsWith('/finance/account')) return Response.json({
      shop_id: '5', staff_id: '1', available_cents: 1540, frozen_cents: 0, pending_cents: 0, min_withdraw_cents: 1,
    })
    if (path.endsWith('/finance/ledger')) return Response.json({
      items: [{ id: cursor ? '9.0' : '9.1', time: statement.settled_at, type: 'settlement', description: cursor ? '待结算转出' : '余额转入', biz_no: '2026-A',
        amount_cents: cursor ? -1540 : 1540, account: cursor ? 'pending' : 'available', balance_after_cents: cursor ? 0 : 1540 }],
      has_more: !cursor, next_cursor: cursor ? undefined : '123.9.1',
    })
    if (path.endsWith('/finance/statements')) return Response.json({ items: [statement], total: 1, page: 1, page_size: 10 })
    if (path.endsWith('/finance/statements/333')) return Response.json({
      ...statement, lines: [{ order_no: cursor ? 'O002' : 'O001', pay_cents: 1000, commission_cents: 80, refund_cents: cursor ? 0 : 450, settle_cents: cursor ? 1020 : 520 }],
      lines_note: '本页 1 笔', next_cursor: cursor ? undefined : 'O001', download_url: '/api/merchant/v1/finance/statements/333/file',
    })
    throw new Error(`意外请求 ${url.pathname}`)
  }))
  await renderFinance('/finance')
  expect(await screen.findByText('余额转入')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '加载更多' }))
  expect(await screen.findByText('待结算转出')).toBeTruthy()
  fireEvent.click(screen.getByRole('tab', { name: '结算单' }))
  fireEvent.click(await screen.findByText(statement.period))
  expect(await screen.findByText('O001')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '下一页明细' }))
  expect(await screen.findByText('O002')).toBeTruthy()
  expect(screen.getByRole('button', { name: '下载明细' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '上一页明细' }))
  expect(await screen.findByText('O001')).toBeTruthy()
})

it.each([true, false])('响应丢失并登录失效后按原键核对（已落单 %s）', async (committed) => {
  const account = { shop_id: '5', staff_id: '1', available_cents: 700, frozen_cents: 0, pending_cents: 0, min_withdraw_cents: 1 }
  const storage = 'vc.merchant.withdrawal.1.5'
  const keys: string[] = []
  const lookups: string[] = []
  const original = { id: '900', amount_cents: 700, status: 'pending_review', created_at: '2026-11-20T00:00:00Z' }
  const grants = ['finance.view', 'finance.withdraw']
  vi.stubGlobal('fetch', vi.fn(async (input: string, init: RequestInit) => {
    const url = new URL(input, 'http://localhost')
    if (url.pathname.endsWith('/account')) return Response.json(account)
    if (url.pathname.endsWith('/withdrawals') && init.method === 'GET') return Response.json({ items: [], total: 0, page: 1, page_size: 10 })
    if (url.pathname.endsWith('/withdrawals') && init.method === 'POST') {
      const headers = new Headers(init.headers)
      expect(headers.get('Authorization')).toBe(keys.length < 2 ? 'Bearer before-login' : 'Bearer after-login')
      keys.push(headers.get('Idempotency-Key')!)
      expect(JSON.parse(init.body as string)).toEqual({ amount_cents: 700, shop_id: '5', staff_id: '1' })
      if (keys.length === 1) throw new TypeError('模拟响应丢失')
      if (keys.length === 2) return Response.json({ code: 'UNAUTHENTICATED', message: '请重新登录' }, { status: 401 })
      return Response.json(original)
    }
    if (url.pathname.includes('/withdrawals/by-request/')) {
      expect(new Headers(init.headers).get('Authorization')).toBe('Bearer after-login')
      lookups.push(url.pathname.split('/').at(-1)!)
      expect(Object.fromEntries(url.searchParams)).toEqual({ shop_id: '5', staff_id: '1', amount_cents: '700' })
      return committed ? Response.json(original) : Response.json({ code: 'NOT_FOUND', message: '尚无原单' }, { status: 404 })
    }
    throw new Error('意外请求 ' + url.pathname)
  }))

  localStorage.setItem('vc.merchant.token', 'before-login')
  try {
    await renderFinance('/finance?tab=withdrawals', grants)
    const apply = await screen.findByRole<HTMLButtonElement>('button', { name: '申请提现' })
    await waitFor(() => expect(apply.disabled).toBe(false))
    fireEvent.click(apply)
    fireEvent.click(await screen.findByRole('button', { name: '全部提现' }))
    fireEvent.click(screen.getByRole('button', { name: '下一步' }))
    fireEvent.click(await screen.findByRole('button', { name: '确认提现' }))
    await waitFor(() => expect(localStorage.getItem('vc.merchant.token')).toBeNull(), { timeout: 3000 })
    expect(keys).toHaveLength(2)
    expect(keys[1]).toBe(keys[0])
    expect(JSON.parse(sessionStorage.getItem(storage) ?? 'null')).toEqual({ key: keys[0], amount: 700 })
    cleanup()

    localStorage.setItem('vc.merchant.token', 'after-login')
    await renderFinance('/finance?tab=withdrawals', grants)
    fireEvent.click(await screen.findByRole('button', { name: '核对提现' }))
    fireEvent.click(await screen.findByRole('button', { name: /核对原申请/ }))
    if (!committed) fireEvent.click(await screen.findByRole('button', { name: '按原申请重试' }))
    expect(await screen.findByText(/提现单 900，申请金额/)).toBeTruthy()
    expect(lookups).toEqual([keys[0]])
    expect(keys).toEqual(Array(committed ? 2 : 3).fill(keys[0]))
    expect(sessionStorage.getItem(storage)).toBeNull()
  } finally {
    localStorage.removeItem('vc.merchant.token')
    sessionStorage.removeItem(storage)
  }
})
