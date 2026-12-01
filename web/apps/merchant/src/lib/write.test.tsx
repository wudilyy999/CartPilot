import { act, renderHook } from '@testing-library/react'
import { ApiError } from '@cartpilot/api-client'
import { describe, expect, it } from 'vitest'
import { createWriteKeys, sendWrite, useWrite } from './write'

const failure = (status: number, code: string) => new ApiError(status, { code, message: code, request_id: 'req-1', retryable: status >= 500 })
const noWait = () => Promise.resolve()

describe('sendWrite', () => {
  it('5xx 与网络失败时用同一个幂等键重试', async () => {
    const keys = createWriteKeys()
    const seen: string[] = []
    const errors: unknown[] = [failure(503, 'UNAVAILABLE'), new TypeError('Failed to fetch')]
    const result = await sendWrite(keys, 'ship:R1', async (key) => {
      seen.push(key)
      const error = errors.shift()
      if (error) throw error
      return 'shipped'
    }, noWait)
    expect(result).toBe('shipped')
    expect(seen).toHaveLength(3)
    expect(new Set(seen).size).toBe(1)
  })

  it('自动重试用尽后保留键，再次确认时仍用同一个键', async () => {
    const keys = createWriteKeys()
    const seen: string[] = []
    await expect(sendWrite(keys, 'ship:R1', async (key) => {
      seen.push(key)
      throw failure(504, 'OUTCOME_UNKNOWN')
    }, noWait)).rejects.toThrow()
    await sendWrite(keys, 'ship:R1', async (key) => seen.push(key), noWait)
    expect(new Set(seen).size).toBe(1)
  })

  it('被服务端明确拒绝后换新键', async () => {
    const keys = createWriteKeys()
    const seen: string[] = []
    await expect(sendWrite(keys, 'ship:R1', async (key) => {
      seen.push(key)
      throw failure(422, 'ORDER_STATE_CHANGED')
    }, noWait)).rejects.toThrow('ORDER_STATE_CHANGED')
    await sendWrite(keys, 'ship:R1', async (key) => seen.push(key), noWait)
    expect(seen).toHaveLength(2)
    expect(seen[0]).not.toBe(seen[1])
  })

  it('成功后同样内容的下一次提交使用新键', async () => {
    const keys = createWriteKeys()
    const first = await sendWrite(keys, 'note:R1', async (key) => key, noWait)
    const second = await sendWrite(keys, 'note:R1', async (key) => key, noWait)
    expect(first).not.toBe(second)
  })
})

describe('useWrite', () => {
  it('售后处理结果未知时，点“再次确认”复用同一个键，修改内容后换新键', async () => {
    const seen: { input: string; key: string }[] = []
    let fail = true
    const { result } = renderHook(() =>
      useWrite(async (input: string, key) => {
        seen.push({ input, key })
        if (fail) throw new TypeError('Failed to fetch')
        return input
      }),
    )
    await act(() => result.current.run('approve:AS1'))
    expect(result.current.state.status).toBe('unknown')
    const firstKey = seen[0].key
    expect(seen.every((s) => s.key === firstKey)).toBe(true)

    fail = false
    await act(() => result.current.retry())
    expect(result.current.state.status).toBe('idle')
    expect(seen.at(-1)).toEqual({ input: 'approve:AS1', key: firstKey })

    fail = true
    await act(() => result.current.run('reject:AS1'))
    expect(seen.at(-1)!.key).not.toBe(firstKey)
  }, 10_000)
})
