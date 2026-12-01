import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import { ApiError } from '@cartpilot/api-client'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { useAction } from './action'

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={new QueryClient()}>{children}</QueryClientProvider>
}

const unknownOutcome = () => new ApiError(504, { code: 'OUTCOME_UNKNOWN', message: '结果未知', request_id: 'req_1', retryable: true })
const definite = () => new ApiError(409, { code: 'STOCK_NOT_ENOUGH', message: '库存不足', request_id: 'req_2', retryable: false })

/** 记录每次调用的幂等键；按预设顺序失败或成功。 */
function recorder(results: (() => unknown)[]) {
  const keys: string[] = []
  const run = async (_vars: { sku: string }, key: string) => {
    keys.push(key)
    return results[keys.length - 1]()
  }
  return { keys, run }
}

describe('useAction 幂等键', () => {
  it('结果不确定时自动重试与用户再次提交都沿用同一个键', async () => {
    const { keys, run } = recorder([() => Promise.reject(unknownOutcome()), () => Promise.reject(unknownOutcome()), () => Promise.reject(unknownOutcome()), () => 'ok'])
    const { result } = renderHook(() => useAction(run, { retryDelay: 0 }), { wrapper })
    await act(() => result.current.mutateAsync({ sku: 'A' }).catch(() => undefined))
    expect(keys).toHaveLength(3)
    await act(() => result.current.mutateAsync({ sku: 'A' }))
    expect(new Set(keys).size).toBe(1)
  })

  it('成功后下一次提交换新键', async () => {
    const { keys, run } = recorder([() => 'ok', () => 'ok'])
    const { result } = renderHook(() => useAction(run), { wrapper })
    await act(() => result.current.mutateAsync({ sku: 'A' }))
    await act(() => result.current.mutateAsync({ sku: 'A' }))
    expect(keys[0]).not.toBe(keys[1])
  })

  it('确定的业务错误不重试，下一次提交换新键', async () => {
    const { keys, run } = recorder([() => Promise.reject(definite()), () => 'ok'])
    const { result } = renderHook(() => useAction(run, { retryDelay: 0 }), { wrapper })
    await act(() => result.current.mutateAsync({ sku: 'A' }).catch(() => undefined))
    await waitFor(() => expect(result.current.isError).toBe(true))
    expect(keys).toHaveLength(1)
    await act(() => result.current.mutateAsync({ sku: 'A' }))
    expect(keys[0]).not.toBe(keys[1])
  })

  it('请求内容变化时即使上次结果未知也换新键', async () => {
    const { keys, run } = recorder([() => Promise.reject(unknownOutcome()), () => Promise.reject(unknownOutcome()), () => Promise.reject(unknownOutcome()), () => 'ok'])
    const { result } = renderHook(() => useAction(run, { retryDelay: 0 }), { wrapper })
    await act(() => result.current.mutateAsync({ sku: 'A' }).catch(() => undefined))
    await act(() => result.current.mutateAsync({ sku: 'B' }))
    expect(keys[3]).not.toBe(keys[0])
  })
})
