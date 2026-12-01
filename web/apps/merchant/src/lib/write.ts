import { ApiError, newIdempotencyKey } from '@cartpilot/api-client'
import { useRef, useState } from 'react'

/**
 * 写操作幂等键（docs/platform/02 §2.2）：同一份请求内容在得到明确结果前一直复用同一个键；
 * 成功、被服务端明确拒绝、或用户修改了内容之后才换新键。
 */
export function createWriteKeys() {
  let current: { fingerprint: string; key: string } | undefined
  return {
    key(fingerprint: string) {
      if (current?.fingerprint !== fingerprint) current = { fingerprint, key: newIdempotencyKey() }
      return current.key
    },
    clear() {
      current = undefined
    },
  }
}

/** 结果未知：网络失败、5xx、超时（OUTCOME_UNKNOWN）或同键请求仍在处理。 */
export function outcomeUnknown(error: unknown) {
  return !(error instanceof ApiError) || error.status >= 500 || error.code === 'IDEMPOTENCY_IN_PROGRESS'
}

export const RETRY_DELAYS = [600, 1500]

/** 发送一次写操作：结果未知时用同一个键自动重试最多 2 次。 */
export async function sendWrite<T>(keys: ReturnType<typeof createWriteKeys>, fingerprint: string, send: (key: string) => Promise<T>, wait = (ms: number) => new Promise((r) => setTimeout(r, ms))) {
  const key = keys.key(fingerprint)
  for (let attempt = 0; ; attempt++) {
    try {
      const result = await send(key)
      keys.clear()
      return result
    } catch (error) {
      if (!outcomeUnknown(error)) {
        keys.clear()
        throw error
      }
      if (attempt >= RETRY_DELAYS.length) throw error
      await wait(RETRY_DELAYS[attempt])
    }
  }
}

export type WriteStatus = { status: 'idle' | 'pending' } | { status: 'error' | 'unknown'; error: unknown }

/**
 * 页面使用的写操作：pending 时按钮禁用；结果未知时保留键，界面显示“正在确认结果”，
 * 用户点“再次确认”会用同一个键核对，不会产生第二笔。
 */
export function useWrite<I, O>(send: (input: I, key: string) => Promise<O>, onSuccess?: (result: O, input: I) => void) {
  const keys = useRef(createWriteKeys())
  const last = useRef<I | undefined>(undefined)
  const [state, setState] = useState<WriteStatus>({ status: 'idle' })

  async function run(input: I) {
    last.current = input
    setState({ status: 'pending' })
    try {
      const result = await sendWrite(keys.current, JSON.stringify(input), (key) => send(input, key))
      setState({ status: 'idle' })
      onSuccess?.(result, input)
    } catch (error) {
      setState({ status: outcomeUnknown(error) ? 'unknown' : 'error', error })
    }
  }

  return {
    run,
    retry: () => run(last.current as I),
    reset: () => setState({ status: 'idle' }),
    state,
    pending: state.status === 'pending',
  }
}
