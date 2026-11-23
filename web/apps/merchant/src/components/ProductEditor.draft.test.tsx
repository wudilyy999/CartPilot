import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { App } from 'antd'
import { afterEach, expect, it, vi } from 'vitest'
import { EMPTY_PRODUCT, ProductEditor } from './ProductEditor'
import { meQuery } from '../lib/me'

afterEach(() => { cleanup(); vi.unstubAllGlobals() })

it.each(['subtitle', 'price_cents'])('补全结果只在显式采纳后填表，字段 %s', async (field) => {
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal('matchMedia', (media: string) => ({ media, matches: false, addEventListener: () => {}, removeEventListener: () => {}, addListener: () => {}, removeListener: () => {} }))
  const writes: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    const path = new URL(String(url), 'http://merchant.test').pathname
    if (init?.method === 'POST') {
      writes.push(path)
      return Response.json({ task_id: 'T', status: 'running' }, { status: 202 })
    }
    if (path.endsWith('/product-drafts/T')) return Response.json({ task_id: 'T', status: 'succeeded', suggestions: [{ field, label: '副标题', suggested: '新建议', current: '原卖点', evidence: '商品原文' }] })
    return Response.json({ items: [] })
  }))
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  qc.setQueryData(meQuery.queryKey, { permissions: ['products.edit', 'assistant.use'] })
  qc.setQueryData(['categories'], { items: [{ id: '2', name: '衣物', attributes: [] }] })
  const root = createRootRoute()
  const page = createRoute({ getParentRoute: () => root, path: '/', component: () => <ProductEditor initial={{ ...EMPTY_PRODUCT, id: '7', title: '测试商品', subtitle: '原卖点', category_id: '2' }} onReload={() => {}} /> })
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory() })
  render(<App><QueryClientProvider client={qc}><RouterProvider router={router as never} /></QueryClientProvider></App>)
  fireEvent.click(await screen.findByRole('button', { name: '生成建议' }, { timeout: 5000 }))
  const input = screen.getByPlaceholderText('一句话说清楚为什么值得买') as HTMLInputElement
  if (field === 'subtitle') {
    const adopt = await screen.findByRole('button', { name: /^采\s*纳$/ }, { timeout: 5000 })
    expect(input.value).toBe('原卖点')
    fireEvent.change(input, { target: { value: '我刚改的新卖点' } })
    expect((adopt as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(adopt)
    expect(input.value).toBe('我刚改的新卖点')
    fireEvent.change(input, { target: { value: '原卖点' } })
    fireEvent.click(adopt)
    expect(input.value).toBe('新建议')
  } else {
    expect(await screen.findByText('补全服务返回了无效字段', {}, { timeout: 5000 })).toBeTruthy()
    expect(input.value).toBe('原卖点')
  }
  expect(writes).toEqual(['/api/merchant/v1/agent/product-drafts'])
})
