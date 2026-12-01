import { ApiError, type Client } from '@cartpilot/api-client'
import { uncertain } from './api'

export interface PlacedTrade {
  trade_no: string
  orders: { order_no: string; shop_name: string; pay_cents: number }[]
  pay_amount_cents: number
  pay_deadline: string
}

export type OrderLookup = { status: 'created'; trade: PlacedTrade } | { status: 'not_found' | 'processing' }
export type PlaceOutcome =
  | { status: 'created'; trade: PlacedTrade }
  | { status: 'busy' }
  | { status: 'unknown'; lookupError?: unknown }

function checkoutBusy(error: unknown) {
  return error instanceof ApiError && error.status === 503 && error.code === 'CHECKOUT_BUSY' && error.body.retryable === true
}

/**
 * 提交订单（B-CHK-04）并处理“结果未知”（docs/platform/02 §4.1）：
 * 超时或断网后，用同一幂等键查询下单结果（B-CHK-05）；确认未创建时再用同一键重试提交。
 * 首次准入被明确拒绝时由买家决定何时重试。已有未知结果时，按原键核对，预算耗尽后可继续。
 * 确定的业务错误（价格变化、库存不足等）直接抛出。
 */
export async function placeOrder(
  client: Client,
  input: { checkout_session_id: string; version: string },
  idempotencyKey: string,
  options: { signal?: AbortSignal; checkFirst?: boolean; onUncertain?: () => void; wait?: (ms: number) => Promise<void>; now?: () => number; budgetMs?: number } = {},
): Promise<PlaceOutcome> {
  const wait = options.wait ?? ((ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms)))
  const now = options.now ?? Date.now
  const submit = () => client.request<PlacedTrade>('/orders', { method: 'POST', body: input, idempotencyKey, signal: options.signal })
  if (!options.checkFirst) {
    try {
      return { status: 'created', trade: await submit() }
    } catch (error) {
      options.signal?.throwIfAborted()
      if (checkoutBusy(error)) return { status: 'busy' }
      if (!uncertain(error)) throw error
    }
  }
  options.onUncertain?.()
  const deadline = now() + (options.budgetMs ?? 10_000)
  let retryOnMiss = true
  while (now() < deadline) {
    await wait(1000)
    options.signal?.throwIfAborted()
    let found: OrderLookup
    try {
      found = await client.request<OrderLookup>(`/orders/by-request/${idempotencyKey}`, { signal: options.signal })
    } catch (error) {
      if (!uncertain(error)) return { status: 'unknown', lookupError: error }
      continue
    }
    options.signal?.throwIfAborted()
    if (found.status === 'created') return { status: 'created', trade: found.trade }
    if (found.status === 'not_found' && retryOnMiss) {
      try {
        return { status: 'created', trade: await submit() }
      } catch (error) {
        // 只确认本次补交被拒绝，之前的提交仍须查原单。
        if (checkoutBusy(error)) retryOnMiss = false
        else if (!uncertain(error)) throw error
      }
    }
  }
  return { status: 'unknown' }
}
