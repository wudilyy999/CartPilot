import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ApiError, newIdempotencyKey } from '@cartpilot/api-client'
import { useState } from 'react'

/**
 * 一次用户操作对应一个幂等键：内容不变的重试复用同一个键；成功或内容被修改后才换新键（02 §2.2）。
 */
export class IdempotencyKeys {
  private current?: { key: string; payload: string }

  keyFor(payload: unknown) {
    const text = JSON.stringify(payload)
    if (this.current?.payload !== text) this.current = { key: newIdempotencyKey(), payload: text }
    return this.current.key
  }

  settle() {
    this.current = undefined
  }
}

/** 网络失败或结果未知时自动重试最多 2 次（同一幂等键）；业务错误不重试。 */
export const retryWrite = (count: number, error: Error) => count < 2 && (!(error instanceof ApiError) || error.outcomeUnknown)

export function useAction<P, R>(submit: (payload: P, key: string) => Promise<R>, onSuccess?: (result: R, payload: P) => void, autoRetry = true) {
  const [keys] = useState(() => new IdempotencyKeys())
  const [uncertain, setUncertain] = useState<{ requestId?: string }>()
  const queryClient = useQueryClient()
  const mutation = useMutation({
    mutationFn: async ({ payload, key, send }: { payload: P; key: string; send: typeof submit }) => {
      try {
        return await send(payload, key)
      } catch (error) {
        if (!(error instanceof ApiError)) {
          setUncertain((previous) => previous ?? {})
        } else if (error.outcomeUnknown || error.code === 'IDEMPOTENCY_IN_PROGRESS' || error.code === 'OPERATIONS_RPC_UNAVAILABLE' || error.code === 'ACCOUNTING_BUSY') {
          setUncertain((previous) => ({ requestId: previous?.requestId || error.body.request_id || undefined }))
        } else if (error.status >= 500) {
          setUncertain((previous) => previous ?? {})
        } else {
          // 只有同一个审计请求的确定失败才会解除已经锁定的表单。
          setUncertain((previous) => previous?.requestId && previous.requestId === error.body.request_id ? undefined : previous)
        }
        throw error
      }
    },
    retry: autoRetry && retryWrite,
    retryDelay: 1200,
    onSuccess: (result, { payload }) => {
      keys.settle()
      setUncertain(undefined)
      void queryClient.invalidateQueries()
      onSuccess?.(result, payload)
    },
  })
  return {
    ...mutation,
    uncertain,
    start(payload: P) {
      if (!uncertain && !mutation.isPending) mutation.mutate({ payload, key: keys.keyFor(payload), send: submit })
    },
    retryOriginal() {
      if (uncertain && !mutation.isPending && mutation.variables) mutation.mutate(mutation.variables)
    },
  }
}
