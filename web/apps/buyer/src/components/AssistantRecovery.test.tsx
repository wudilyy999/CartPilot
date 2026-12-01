import { act, cleanup, fireEvent, render, renderHook, screen } from '@testing-library/react'
import { ProposalCard, useConversation } from '@cartpilot/agent-ui'
import { createClient } from '@cartpilot/api-client'
import type { AgentEvent, Proposal } from '@cartpilot/contracts'
import { afterEach, expect, it, vi } from 'vitest'

const client = createClient({ base: '/api/buyer/v1', token: () => 'test-token' })
const message = { id: '2', role: 'assistant', content: '', run_status: 'running', created_at: '2026-11-18T00:00:00Z' }
const detail = { id: '1', title: '测试会话', messages: [message], active_run_id: '3' }
const delta: AgentEvent = { type: 'message.delta', message_id: '2', delta: '已收到' }
const finished: AgentEvent = { type: 'run.finished', message_id: '2', status: 'succeeded', usage: { tokens: 2, duration_ms: 10 } }

function stream(id: string, event: AgentEvent) {
  return new Response(`id: ${id}\ndata: ${JSON.stringify(event)}\n\n`, { headers: { 'Content-Type': 'text/event-stream' } })
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

it('断线和 HTML 503 后使用同一游标续传，直到收到终帧', async () => {
  vi.useFakeTimers()
  const cursors: Array<string | null> = []
  vi.stubGlobal('fetch', vi.fn(async (path: string, init: RequestInit) => {
    if (!path.endsWith('/events')) return Response.json(detail)
    cursors.push(new Headers(init.headers).get('Last-Event-ID'))
    if (cursors.length === 1) return stream('4-0', delta)
    if (cursors.length === 2) return new Response('<h1>Service Unavailable</h1>', { status: 503, headers: { 'Content-Type': 'text/html' } })
    return stream('5-0', finished)
  }))
  const { result } = renderHook(() => useConversation(client, '1'))
  await act(async () => {})
  await act(async () => { await vi.advanceTimersByTimeAsync(2100) })
  expect(cursors).toEqual([null, '4-0', '4-0'])
  expect(result.current.messages[0]).toMatchObject({ content: '已收到', run_status: 'succeeded' })
  expect(result.current.streamState).toBe('idle')
})

it('持续 503 后结束自动续连', async () => {
  vi.useFakeTimers()
  const fetch = vi.fn(async (path: string) => (
    path.endsWith('/events') ? new Response('Unavailable', { status: 503 }) : Response.json(detail)
  ))
  vi.stubGlobal('fetch', fetch)
  const { result } = renderHook(() => useConversation(client, '1'))
  await act(async () => {})
  await act(async () => { await vi.advanceTimersByTimeAsync(60_000) })
  expect(fetch.mock.calls.filter(([path]) => path.endsWith('/events'))).toHaveLength(4)
  expect(result.current.streamState).toBe('lost')
})

it('收到 410 时读取会话终态', async () => {
  let detailReads = 0
  const fetch = vi.fn(async (path: string) => {
    if (path.endsWith('/events')) {
      return Response.json({ code: 'EVENTS_EXPIRED', message: '事件流已过期', request_id: '', retryable: false }, { status: 410 })
    }
    if (++detailReads === 1) return Response.json(detail)
    return Response.json({ ...detail, active_run_id: undefined, messages: [{ ...message, content: '已保存的回复', run_status: 'succeeded' }] })
  })
  vi.stubGlobal('fetch', fetch)
  const { result } = renderHook(() => useConversation(client, '1'))
  await act(async () => {})
  expect(fetch.mock.calls.filter(([path]) => path.endsWith('/events'))).toHaveLength(1)
  expect(result.current.messages[0].content).toBe('已保存的回复')
  expect(result.current.streamState).toBe('idle')
})

it('不支持批准的提案仍可拒绝', () => {
  const proposal: Proposal = {
    id: '4', kind: 'checkout', title: '确认下单', lines: [], effect: '提交订单', rationale: '根据清单',
    status: 'pending', version: 1, expires_at: new Date(Date.now() + 60_000).toISOString(), conversation_id: '1',
  }
  render(<ProposalCard client={client} proposal={proposal} approveAvailable={false} onChange={vi.fn()} />)
  expect(screen.queryByRole('button', { name: /^确认$/ })).toBeNull()
  expect(screen.getByRole('button', { name: '不用了' })).toBeTruthy()
  expect(screen.getByText(/暂不支持在助手中确认/)).toBeTruthy()
})


it('执行中的提案只读轮询至最终回执', async () => {
  vi.useFakeTimers()
  const proposal: Proposal = {
    id: '4', kind: 'inventory_adjustments', title: '调整库存', lines: [], effect: '调整可售', rationale: '补货',
    status: 'executing', version: 2, expires_at: new Date(Date.now() + 60_000).toISOString(), conversation_id: '1',
  }
  const done = { ...proposal, status: 'executed', result: { message: '已调整可售库存' } }
  const onChange = vi.fn()
  const fetch = vi.fn()
    .mockResolvedValueOnce(Response.json(proposal))
    .mockResolvedValueOnce(Response.json(done))
  vi.stubGlobal('fetch', fetch)
  render(<ProposalCard client={client} proposal={proposal} onChange={onChange} />)
  await act(async () => {})
  await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
  expect(fetch.mock.calls.map(([path, init]) => [path, init.method])).toEqual([
    ['/api/buyer/v1/agent/proposals/4', 'GET'], ['/api/buyer/v1/agent/proposals/4', 'GET'],
  ])
  expect(onChange).toHaveBeenCalledTimes(1)
  expect(onChange).toHaveBeenCalledWith(done)
})

it('确认尚在执行时保留原请求号', async () => {
  const proposal: Proposal = {
    id: '5', kind: 'price_changes', title: '调整价格', lines: [], effect: '改价', rationale: '促销',
    status: 'pending', version: 1, expires_at: new Date(Date.now() + 60_000).toISOString(), conversation_id: '1',
  }
  const keys: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (_path: string, init: RequestInit) => {
    keys.push(new Headers(init.headers).get('Idempotency-Key')!)
    if (keys.length === 1) return Response.json({ code: 'IDEMPOTENCY_IN_PROGRESS', message: '处理中', request_id: '', retryable: true }, { status: 409 })
    return Response.json({ ...proposal, status: 'executing', version: 2 })
  }))
  const changed = vi.fn()
  render(<ProposalCard client={client} proposal={proposal} onChange={changed} />)
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: '确认' })) })
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: '核对结果' })) })
  expect(keys).toHaveLength(2)
  expect(keys[1]).toBe(keys[0])
  expect(changed).toHaveBeenCalledWith(expect.objectContaining({ status: 'executing' }))
})
