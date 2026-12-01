import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { ApiError } from '@cartpilot/api-client'
import { App } from 'antd'
import { beforeAll, expect, it, vi } from 'vitest'
import { api } from '../lib/api'
import { Route } from '../routes/_app/finance/withdrawals'

vi.mock('../lib/api', () => ({ api: vi.fn() }))

const WithdrawalsPage = Route.options.component!
beforeAll(async () => { await WithdrawalsPage.preload?.() })

const id = '9007199254740993'
const shopID = '9007199254740997'
const requestID = '74e372b6-c1a7-4719-9c7a-f96b903ebe88'
const row = { id, shop_id: shopID, amount_cents: 5000, created_at: '2026-11-18T02:00:00Z' }

it('提交原店铺的审核，通过后在待打款列表可见', async () => {
  let approved = false
  vi.mocked(api).mockClear().mockImplementation(async (url, opts) => {
    if (url === '/me') return { permissions: ['finance:withdraw:view', 'finance:withdraw:approve'] }
    if (url === '/finance/withdrawals') {
      const status = approved ? 'approved' : 'pending_review'
      const items = opts?.query?.status === status ? [{
        ...row, status, ...(approved && { review_request_id: requestID, reviewer_id: '25', reviewed_at: row.created_at }),
      }] : []
      return { items, page: 1, page_size: 20, total: items.length }
    }
    if (url === `/finance/withdrawals/${id}/decision`) {
      approved = true
      return { ...row, status: 'approved' }
    }
    throw new Error(`意外调用 ${url}`)
  })
  await act(async () => { render(<QueryClientProvider client={new QueryClient()}><App><WithdrawalsPage /></App></QueryClientProvider>) })
  fireEvent.click(await screen.findByRole('button', { name: /通\s*过/ }))
  const dialog = within(await screen.findByRole('dialog', { name: `通过店铺 ${shopID} 的提现` }))
  expect(dialog.getByText(/将保持冻结，交由模拟通道打款/)).toBeTruthy()
  fireEvent.click(dialog.getByRole('button', { name: '确认通过' }))
  expect(await screen.findByText('没有符合条件的提现单')).toBeTruthy()
  expect(api).toHaveBeenCalledWith(`/finance/withdrawals/${id}/decision`, {
    method: 'POST', body: { shop_id: shopID, decision: 'approve' }, idempotencyKey: expect.any(String),
  })
  fireEvent.click(screen.getByRole('radio', { name: '已通过，待打款' }))
  expect(await screen.findByText(requestID)).toBeTruthy()
  expect(screen.getByText(`店铺 ${shopID}`)).toBeTruthy()
  expect(screen.getByRole('radio', { name: '打款中' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^通\s*过$/ })).toBeNull()
})

it('用原请求号只读核对，查不到时保留不确定结果', async () => {
  const missing = '74e372b6-c1a7-4719-9c7a-f96b903ebe89'
  vi.mocked(api).mockClear().mockImplementation(async (url) => {
    if (url === '/finance/withdrawals') return { items: [], page: 1, page_size: 20, total: 0 }
    if (url === '/finance/withdrawals/operations/' + missing) {
      throw new ApiError(404, { code: 'NOT_FOUND', message: '内容不存在', request_id: 'lookup', retryable: false })
    }
    if (url === '/finance/withdrawals/operations/' + requestID) {
      return { ...row, status: 'rejected', review_request_id: requestID, reason: '需核对收款资料' }
    }
    throw new Error(`意外调用 ${url}`)
  })
  await act(async () => { render(<QueryClientProvider client={new QueryClient()}><App><WithdrawalsPage /></App></QueryClientProvider>) })
  fireEvent.click(screen.getByRole('button', { name: '按请求号核对审核' }))
  const dialog = within(await screen.findByRole('dialog', { name: '核对提现审核结果' }))
  const input = dialog.getByLabelText('原审计请求号')
  fireEvent.change(input, { target: { value: missing } })
  fireEvent.click(dialog.getByRole('button', { name: /查\s*询/ }))
  expect(await dialog.findByText(/不能据此判断审核失败/)).toBeTruthy()
  fireEvent.change(input, { target: { value: requestID } })
  fireEvent.click(dialog.getByRole('button', { name: /查\s*询/ }))
  expect(await dialog.findByText('已驳回')).toBeTruthy()
  expect(dialog.getByText(/驳回原因：需核对收款资料/)).toBeTruthy()
  expect(api).toHaveBeenCalledWith('/finance/withdrawals/operations/' + requestID)
  expect(vi.mocked(api).mock.calls.some(([, opts]) => opts?.method === 'POST')).toBe(false)
})

it.each([
  ['paying', '打款中'],
  ['paid', '已打款'],
  ['failed', '打款失败，已退回'],
])('按 %s 筛选打款单据并显示状态', async (status, label) => {
  vi.mocked(api).mockClear().mockImplementation(async (url, opts) => {
    if (url === '/me') return { permissions: ['finance:withdraw:view'] }
    if (url === '/finance/withdrawals') {
      const items = opts?.query?.status === status ? [{ ...row, status }] : []
      return { items, page: 1, page_size: 20, total: items.length }
    }
    throw new Error(`意外调用 ${url}`)
  })
  render(<QueryClientProvider client={new QueryClient()}><App><WithdrawalsPage /></App></QueryClientProvider>)
  fireEvent.click(await screen.findByRole('radio', { name: label }))
  const table = within(await screen.findByRole('table'))
  expect(await table.findByText(label)).toBeTruthy()
  expect(table.queryByRole('button', { name: /^通\s*过$/ })).toBeNull()
})
