import { ApiError, type Client } from '@cartpilot/api-client'
import { describe, expect, it, vi } from 'vitest'
import { placeOrder, type PlacedTrade } from './placeOrder'

const trade: PlacedTrade = { trade_no: 'T1', orders: [{ order_no: 'O1', shop_name: '远行社', pay_cents: 9900 }], pay_amount_cents: 9900, pay_deadline: '2026-11-13T12:00:00.000Z' }
const input = { checkout_session_id: 'CK1', version: 'v1' }
const busy = () => new ApiError(503, { code: 'CHECKOUT_BUSY', message: '下单繁忙', request_id: 'req_busy', retryable: true })
const timeout = () => new ApiError(504, { code: 'OUTCOME_UNKNOWN', message: '结果未知', request_id: 'req_1', retryable: true })

/** 模拟客户端：按顺序返回预设结果，并记录每次调用的路径与幂等键。 */
function fakeClient(steps: (() => unknown)[]) {
  const calls: { path: string; key?: string }[] = []
  const request = vi.fn(async (path: string, init: { idempotencyKey?: string } = {}) => {
    calls.push({ path, key: init.idempotencyKey })
    return steps[calls.length - 1]()
  })
  return { client: { request } as unknown as Client, calls }
}

function clock() {
  let t = 0
  return { now: () => t, wait: async (ms: number) => void (t += ms) }
}

describe('placeOrder 结果未知时不换幂等键', () => {
  it('首次收到明确繁忙即交还给买家，不查询也不自动重投', async () => {
    const { client, calls } = fakeClient([() => Promise.reject(busy())])
    const onUncertain = vi.fn()
    expect(await placeOrder(client, input, 'key-A', { ...clock(), onUncertain })).toEqual({ status: 'busy' })
    expect(onUncertain).not.toHaveBeenCalled()
    expect(calls).toEqual([{ path: '/orders', key: 'key-A' }])
  })

  it.each([
    [503, 'DEGRADED', true],
    [504, 'CHECKOUT_BUSY', true],
    [503, 'CHECKOUT_BUSY', false],
  ] as const)('其他错误仍然查原键 %s/%s/%s', async (status, code, retryable) => {
    const err = new ApiError(status, { code, retryable, request_id: 'req', message: '稍后核对' })
    const { client, calls } = fakeClient([() => Promise.reject(err), () => ({ status: 'created', trade })])
    expect(await placeOrder(client, input, 'key-A', clock())).toEqual({ status: 'created', trade })
    expect(calls[1].path).toBe('/orders/by-request/key-A')
  })

  it('结果未知后同键重投遇到繁忙，继续查原键直到拿到原单', async () => {
    const { client, calls } = fakeClient([
      () => Promise.reject(timeout()), () => ({ status: 'not_found' }), () => Promise.reject(busy()),
      () => ({ status: 'not_found' }), () => ({ status: 'created', trade }),
    ])
    expect(await placeOrder(client, input, 'key-A', clock())).toEqual({ status: 'created', trade })
    expect(calls.map(c => c.path)).toEqual(['/orders', '/orders/by-request/key-A', '/orders', '/orders/by-request/key-A', '/orders/by-request/key-A'])
    expect(calls.filter(c => c.path === '/orders').map(c => c.key)).toEqual(['key-A', 'key-A'])
  })

  it('超时后用同一个键查询，查到已创建就返回该交易单，不再提交', async () => {
    const { client, calls } = fakeClient([
      () => Promise.reject(timeout()),
      () => ({ status: 'processing' }),
      () => ({ status: 'created', trade }),
    ])
    const onUncertain = vi.fn()
    const outcome = await placeOrder(client, input, 'key-A', { ...clock(), onUncertain })
    expect(outcome).toEqual({ status: 'created', trade })
    expect(onUncertain).toHaveBeenCalledOnce()
    expect(calls.map((c) => c.path)).toEqual(['/orders', '/orders/by-request/key-A', '/orders/by-request/key-A'])
    expect(calls[0].key).toBe('key-A')
  })

  it('查到未创建时用同一个键重新提交', async () => {
    const { client, calls } = fakeClient([() => Promise.reject(new TypeError('Failed to fetch')), () => ({ status: 'not_found' }), () => trade])
    const outcome = await placeOrder(client, input, 'key-B', clock())
    expect(outcome).toEqual({ status: 'created', trade })
    const submits = calls.filter((c) => c.path === '/orders')
    expect(submits).toHaveLength(2)
    expect(submits.every((c) => c.key === 'key-B')).toBe(true)
  })

  it('确认预算用完仍不确定时返回 unknown，期间只查询不重复提交', async () => {
    const { client, calls } = fakeClient([() => Promise.reject(timeout()), ...Array.from({ length: 20 }, () => () => Promise.reject(timeout()))])
    const outcome = await placeOrder(client, input, 'key-C', { ...clock(), budgetMs: 3000 })
    expect(outcome).toEqual({ status: 'unknown' })
    expect(calls.filter((c) => c.path === '/orders')).toHaveLength(1)
    expect(calls.filter((c) => c.path === '/orders/by-request/key-C')).toHaveLength(3)
  })

  it('人工继续核对时遇到查询错误，保留未知结果及查询错误', async () => {
    const error = new ApiError(403, { code: 'PERMISSION_DENIED', message: '查询未获授权', request_id: 'req', retryable: false })
    const { client, calls } = fakeClient([() => Promise.reject(error)])
    const outcome = await placeOrder(client, input, 'key-C', { ...clock(), checkFirst: true })
    expect(outcome).toEqual({ status: 'unknown', lookupError: error })
    expect(calls.map(call => call.path)).toEqual(['/orders/by-request/key-C'])
  })

  it('确定的业务错误直接抛出，不进入确认流程', async () => {
    const conflict = new ApiError(409, { code: 'PRICE_CHANGED', message: '价格有变化', request_id: 'req_2', retryable: false })
    const { client, calls } = fakeClient([() => Promise.reject(conflict)])
    await expect(placeOrder(client, input, 'key-D', clock())).rejects.toBe(conflict)
    expect(calls).toHaveLength(1)
  })
})
