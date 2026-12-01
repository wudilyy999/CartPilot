import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { ApiError } from '@cartpilot/api-client'
import { App } from 'antd'
import { beforeAll, expect, it, vi } from 'vitest'
import { api } from '../lib/api'
import { Route } from '../routes/_app/marketing/campaigns'

vi.mock('../lib/api', () => ({ api: vi.fn() }))

const CampaignsPage = Route.options.component!
beforeAll(async () => { await CampaignsPage.preload?.() })

it('用原审计请求号只读核对，未查到时不把操作判为失败', async () => {
  const saved = '74e372b6-c1a7-4719-9c7a-f96b903ebe88'
  const missing = '74e372b6-c1a7-4719-9c7a-f96b903ebe89'
  const path = '/campaigns/operations/platform_coupon/'
  vi.mocked(api).mockClear().mockImplementation(async (url) => {
    switch (url) {
      case '/me': return { permissions: ['marketing:view'] }
      case '/campaigns': return { items: [] }
      case path + saved: return { id: '31', kind: 'platform_coupon', operation_id: saved, title: '已保存的券', status: 'draft' }
      case path + missing: throw new ApiError(404, { code: 'NOT_FOUND', message: '内容不存在', request_id: 'lookup', retryable: false })
      default: throw new Error(`意外调用 ${url}`)
    }
  })
  await act(async () => { render(<QueryClientProvider client={new QueryClient()}><App><CampaignsPage /></App></QueryClientProvider>) })
  fireEvent.click(await screen.findByRole('button', { name: '按请求号核对' }))
  const dialog = within(await screen.findByRole('dialog', { name: '核对创建结果' }))
  const input = dialog.getByLabelText('原审计请求号')
  fireEvent.change(input, { target: { value: saved } })
  fireEvent.click(dialog.getByRole('button', { name: /查\s*询/ }))
  expect(await dialog.findByText('已保存：已保存的券')).toBeTruthy()
  expect(dialog.getByText(`编号 31 · 待发行 · 请求号 ${saved}`)).toBeTruthy()
  fireEvent.change(input, { target: { value: missing } })
  fireEvent.click(dialog.getByRole('button', { name: /查\s*询/ }))
  expect(await dialog.findByText(/不能据此判断原操作失败/)).toBeTruthy()
  expect(api).toHaveBeenCalledWith(path + saved)
  expect(api).toHaveBeenCalledWith(path + missing)
  expect(vi.mocked(api).mock.calls.some(([, opts]) => opts?.method === 'POST')).toBe(false)
})

it('显示真实活动和报名降级，逐项报告预热结果并经独立 POST 核对', async () => {
  const period = { from: '2026-11-18T02:00:00Z', to: '2026-11-18T03:00:00Z' }
  vi.mocked(api).mockClear().mockImplementation(async (path, options) => {
    switch (path) {
      case '/me': return { permissions: ['marketing:view', 'flash:manage'] }
      case '/campaigns': return { items: [{ id: '20', kind: 'flash_session', title: '测试场次', period, status: 'scheduled', metrics: [] }] }
      case '/flash-sales/sessions/20': return {
        id: '20', title: '测试场次', starts_at: period.from, ends_at: period.to, register_deadline: '2026-11-18T01:00:00Z',
        warmup: 'mismatch', degraded: ['flash_registration_queue'],
        next_after_id: options?.query?.after_id ? '' : '112',
        items: options?.query?.after_id ? [
          { activity_sku_id: '9007199254740993', sku_id: '24', shop_id: '33', status: 'approved', total: 100, budget: 99, remaining: 82, flash_price_cents: 900 },
        ] : [
          { activity_sku_id: '111', sku_id: '22', shop_id: '33', status: 'approved', total: 100, budget: 99, remaining: 90, flash_price_cents: 850 },
          { activity_sku_id: '112', sku_id: '23', shop_id: '33', status: 'frozen', total: 100, budget: 99, remaining: 64, flash_price_cents: 900 },
        ],
      }
      case '/flash-sales/sessions/20/warmup': return {
        results: options?.query?.after_id ? [{ activity_sku_id: '9007199254740993', ok: true }] :
          [{ activity_sku_id: '111', ok: true }, { activity_sku_id: '112', ok: false, code: 'CONFLICT', message: '活动已冻结' }],
      }
      case '/flash-sales/activities/112/reconcile': return { activity_sku_id: '112', status: 'frozen', remaining: 0, pending: 0 }
      default: throw new Error(`意外调用 ${path}`)
    }
  })
  await act(async () => { render(<QueryClientProvider client={new QueryClient()}><App><CampaignsPage /></App></QueryClientProvider>) })
  fireEvent.click(await screen.findByText('测试场次'))
  expect(await screen.findByText('SKU 22 · 店铺 33')).toBeTruthy()
  expect(screen.getByText('90 / 99')).toBeTruthy()
  expect(screen.getByText(/报名列表暂不可用/)).toBeTruthy()
  expect(screen.queryByText('还没有商家报名')).toBeNull()
  expect(vi.mocked(api).mock.calls.some(([path]) => path.endsWith('/reconcile'))).toBe(false)

  fireEvent.click(await screen.findByRole('button', { name: '预热本页' }))
  fireEvent.click(await screen.findByRole('button', { name: '开始预热' }))
  expect(await screen.findByText('预热结果：1 项成功，1 项失败')).toBeTruthy()
  expect(screen.getByText('活动 112：失败 · 活动已冻结（CONFLICT）')).toBeTruthy()
  expect(screen.queryByText('预热完成')).toBeNull()
  expect(screen.queryByText('已完成')).toBeNull()

  fireEvent.click(await screen.findByRole('button', { name: '核对库存' }))
  fireEvent.click(await screen.findByRole('button', { name: '开始核对' }))
  expect(await screen.findByText('活动 112 核对结果：已冻结')).toBeTruthy()
  expect(api).toHaveBeenCalledWith('/flash-sales/activities/112/reconcile', { method: 'POST', idempotencyKey: expect.any(String) })
  fireEvent.click(await screen.findByRole('button', { name: '下一页活动' }))
  expect(await screen.findByText('SKU 24 · 店铺 33')).toBeTruthy()
  expect(screen.queryByText(/活动 112 核对结果/)).toBeNull()
  fireEvent.click(await screen.findByRole('button', { name: '预热本页' }))
  fireEvent.click(await screen.findByRole('button', { name: '开始预热' }))
  expect(await screen.findByText('活动 9007199254740993：成功')).toBeTruthy()
  expect(api).toHaveBeenCalledWith('/flash-sales/sessions/20/warmup', { method: 'POST', idempotencyKey: expect.any(String), query: { after_id: '112' } })
})

it('显示券的真实折扣规则，确认发行草稿后刷新状态', async () => {
  let issued = false
  const period = { from: '2026-11-18T02:00:00Z', to: '2026-11-18T03:00:00Z' }
  vi.mocked(api).mockClear().mockImplementation(async (path) => {
    switch (path) {
      case '/me': return { permissions: ['marketing:view', 'marketing:edit'] }
      case '/campaigns': return { items: [{
        id: '31', kind: 'platform_coupon', title: '平台折扣券', period, status: issued ? 'live' : 'stopped', metrics: [],
        template_status: issued ? 'active' : 'draft', coupon_rule: { kind: 'discount', threshold_cents: 20000, value: 850, max_discount_cents: 3000 },
      }] }
      case '/campaigns/coupons/31/activate':
        issued = true
        return { id: '31', status: 'active' }
      default: throw new Error(`意外调用 ${path}`)
    }
  })
  await act(async () => { render(<QueryClientProvider client={new QueryClient()}><App><CampaignsPage /></App></QueryClientProvider>) })
  fireEvent.click(await screen.findByText('平台券'))
  expect(await screen.findByText('满 ¥200.00 享 8.5 折（实付 85%），最高减 ¥30.00')).toBeTruthy()
  expect(screen.getByText('待发行')).toBeTruthy()
  fireEvent.click(await screen.findByRole('button', { name: '发行草稿' }))
  const dialog = await screen.findByRole('dialog', { name: /发行/ })
  expect(within(dialog).getByText(/发行后，在有效期内买家可领取此券/)).toBeTruthy()
  expect(issued).toBe(false)
  fireEvent.click(within(dialog).getByRole('button', { name: '确认发行' }))
  expect(await screen.findByText('进行中')).toBeTruthy()
  expect(screen.queryByRole('button', { name: '发行草稿' })).toBeNull()
  expect(api).toHaveBeenCalledWith('/campaigns/coupons/31/activate', { method: 'POST', idempotencyKey: expect.any(String) })
})

it('翻看后续场次，并从原请求号核对结果发行列表外的草稿', async () => {
  const operation = '74e372b6-c1a7-4719-9c7a-f96b903ebe88'
  let issued = false
  vi.mocked(api).mockClear().mockImplementation(async (path, options) => {
    switch (path) {
      case '/me': return { permissions: ['marketing:view', 'marketing:edit'] }
      case '/campaigns': {
        const page = options?.query?.page
        return { flash_total: 21, coupon_total: 3, items: [{
          id: String(page), kind: 'flash_session', title: page === 2 ? '后续场次' : '首页场次',
          period: { from: '2026-11-18T02:00:00Z', to: '2026-11-18T03:00:00Z' }, status: 'scheduled', metrics: [],
        }] }
      }
      case '/campaigns/operations/platform_coupon/' + operation:
        return { id: '79', kind: 'platform_coupon', operation_id: operation, title: '列表外的草稿',
          status: issued ? 'active' : 'draft', can_activate: !issued,
          coupon_rule: { kind: 'discount', threshold_cents: 0, value: 999, max_discount_cents: 0 } }
      case '/campaigns/coupons/79/activate':
        issued = true
        return { id: '79', status: 'active' }
      default: throw new Error(`意外调用 ${path}`)
    }
  })
  await act(async () => { render(<QueryClientProvider client={new QueryClient()}><App><CampaignsPage /></App></QueryClientProvider>) })
  expect(await screen.findByText('首页场次')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Page 2' }))
  expect(await screen.findByText('后续场次')).toBeTruthy()
  expect(api).toHaveBeenCalledWith('/campaigns', { query: { page: 2, page_size: 20 } })

  fireEvent.click(screen.getByRole('button', { name: '按请求号核对' }))
  const lookup = within(await screen.findByRole('dialog', { name: '核对创建结果' }))
  fireEvent.change(lookup.getByLabelText('原审计请求号'), { target: { value: operation } })
  fireEvent.click(lookup.getByRole('button', { name: /查\s*询/ }))
  fireEvent.click(await lookup.findByRole('button', { name: '发行草稿' }))
  const confirmation = within((await screen.findByText('发行「列表外的草稿」')).closest('[role="dialog"]')!)
  expect(confirmation.getByText(/9\.99 折（实付 99\.9%）/)).toBeTruthy()
  expect(issued).toBe(false)
  fireEvent.click(confirmation.getByRole('button', { name: '确认发行' }))
  expect(await lookup.findByText(/编号 79 · 已发行/)).toBeTruthy()
  expect(lookup.queryByRole('button', { name: '发行草稿' })).toBeNull()
  expect(api).toHaveBeenCalledWith('/campaigns/coupons/79/activate', { method: 'POST', idempotencyKey: expect.any(String) })
})

it('保存折扣草稿时把 85% 发为千分比 850', async () => {
  vi.mocked(api).mockClear().mockImplementation(async (path) => {
    switch (path) {
      case '/me': return { permissions: ['marketing:view', 'marketing:edit'] }
      case '/campaigns': return { items: [] }
      case '/campaigns/coupons': return { id: '31', status: 'draft' }
      default: throw new Error(`意外调用 ${path}`)
    }
  })
  await act(async () => { render(<QueryClientProvider client={new QueryClient()}><App><CampaignsPage /></App></QueryClientProvider>) })
  fireEvent.click(await screen.findByRole('button', { name: '新建平台券' }))
  const dialog = within(await screen.findByRole('dialog', { name: '新建平台券' }))
  fireEvent.click(dialog.getByRole('radio', { name: '折扣券' }))
  fireEvent.change(dialog.getByLabelText('券名称'), { target: { value: '八五折券' } })
  fireEvent.change(dialog.getByLabelText(/使用门槛/), { target: { value: '200' } })
  fireEvent.change(dialog.getByLabelText(/实付比例/), { target: { value: '85' } })
  fireEvent.change(dialog.getByLabelText('发行量'), { target: { value: '20' } })
  for (const [placeholder, value] of [['Start date', '2026-11-18 10:00:00'], ['End date', '2026-11-19 10:00:00']]) {
    const input = dialog.getByPlaceholderText(placeholder)
    fireEvent.focus(input)
    fireEvent.change(input, { target: { value } })
    fireEvent.keyDown(input, { key: 'Enter' })
  }
  fireEvent.click(dialog.getByRole('button', { name: '保存草稿' }))
  expect(await screen.findByText('平台券草稿已保存')).toBeTruthy()
  expect(api).toHaveBeenCalledWith('/campaigns/coupons', {
    method: 'POST',
    idempotencyKey: expect.any(String),
    body: expect.objectContaining({ kind: 'discount', threshold_cents: 20000, value: 850 }),
  })
  expect(vi.mocked(api).mock.calls.some(([path]) => path.endsWith('/activate'))).toBe(false)
})
