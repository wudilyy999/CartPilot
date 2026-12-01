import { useMutation, type UseMutationOptions } from '@tanstack/react-query'
import { newIdempotencyKey } from '@cartpilot/api-client'
import { useRef } from 'react'
import { uncertain } from './api'
import { session } from './session'

/**
 * 写操作（docs/platform/02 §2.2）：同一意图复用同一个幂等键。
 * - 结果不确定（断网、5xx、504）时保留键，自动重试最多 2 次，用户再点也沿用同一个键；
 * - 成功、得到确定的业务结果、或请求内容变化时才换新键。
 */
export function useAction<V, R>(run: (vars: V, idempotencyKey: string) => Promise<R>, options: Omit<UseMutationOptions<R, Error, V>, 'mutationFn' | 'retry'> = {}) {
  const intent = useRef<{ fingerprint: string; key: string } | undefined>(undefined)
  return useMutation<R, Error, V>({
    ...options,
    retry: (count, error) => count < 2 && uncertain(error),
    mutationFn: async (vars) => {
      session.assertActive()
      const fingerprint = JSON.stringify(vars) ?? ''
      if (intent.current?.fingerprint !== fingerprint) intent.current = { fingerprint, key: newIdempotencyKey() }
      try {
        const result = await run(vars, intent.current.key)
        intent.current = undefined
        return result
      } catch (error) {
        if (!uncertain(error)) intent.current = undefined
        throw error
      }
    },
  })
}
