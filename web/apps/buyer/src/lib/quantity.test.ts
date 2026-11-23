import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useQuantityDraft } from './quantity'

beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

describe('购物车数量以服务端为准', () => {
  it('停手 300ms 后只提交最后一次输入；提交结束后显示服务端返回的数量', () => {
    const commits: { quantity: number; settle: () => void }[] = []
    const { result, rerender } = renderHook(({ server }) => useQuantityDraft(server, (quantity, settle) => commits.push({ quantity, settle })), { initialProps: { server: 1 } })

    act(() => result.current[1](2))
    act(() => result.current[1](9))
    expect(result.current[0]).toBe(9)
    act(() => vi.advanceTimersByTime(299))
    expect(commits).toHaveLength(0)
    act(() => vi.advanceTimersByTime(1))
    expect(commits.map((c) => c.quantity)).toEqual([9])

    rerender({ server: 5 })
    expect(result.current[0]).toBe(9)
    act(() => commits[0].settle())
    expect(result.current[0]).toBe(5)
  })

  it('提交失败也丢弃草稿，回到服务端数量', () => {
    const commits: (() => void)[] = []
    const { result } = renderHook(() => useQuantityDraft(3, (_quantity, settle) => commits.push(settle)))
    act(() => result.current[1](4))
    act(() => vi.advanceTimersByTime(300))
    act(() => commits[0]())
    expect(result.current[0]).toBe(3)
  })

  it('提交期间又改了数量，保留新草稿等待下一次提交', () => {
    const commits: { quantity: number; settle: () => void }[] = []
    const { result } = renderHook(() => useQuantityDraft(1, (quantity, settle) => commits.push({ quantity, settle })))
    act(() => result.current[1](2))
    act(() => vi.advanceTimersByTime(300))
    act(() => result.current[1](3))
    act(() => commits[0].settle())
    expect(result.current[0]).toBe(3)
    act(() => vi.advanceTimersByTime(300))
    expect(commits.map((c) => c.quantity)).toEqual([2, 3])
  })
})
