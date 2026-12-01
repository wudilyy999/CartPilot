import { QueryClient } from '@tanstack/react-query'
import { ApiError, createClient, newIdempotencyKey, type Client, type RequestOptions } from '@cartpilot/api-client'
import type { AgentEvent } from '@cartpilot/contracts'
import { requireSessionSupport, session } from './session'

const base = '/api/buyer/v1'
const transport = createClient({
  base,
  token: () => session.get()?.access_token,
  cache: 'no-store',
})

function requestScope(signal?: AbortSignal): { signal: AbortSignal; release?: () => void } {
  session.assertActive()
  if (!signal) return { signal: session.signal }
  if (signal.aborted) return { signal }

  const controller = new AbortController()
  const abort = (event: Event) => controller.abort((event.currentTarget as AbortSignal).reason)
  signal.addEventListener('abort', abort, { once: true })
  session.signal.addEventListener('abort', abort, { once: true })
  return {
    signal: controller.signal,
    release: () => {
      signal.removeEventListener('abort', abort)
      session.signal.removeEventListener('abort', abort)
    },
  }
}

export const client: Client = {
  async request<T>(path: string, init: RequestOptions = {}) {
    if (path.startsWith('/auth/')) requireSessionSupport()
    const { signal, release } = requestScope(init.signal)
    try {
      return await transport.request<T>(path, { ...init, signal })
    } catch (error) {
      if (error instanceof ApiError && error.status === 401 && path !== '/auth/sessions' && session.get()) {
        const params = new URLSearchParams({ redirect: location.pathname + location.search, expired: 'true' })
        await session.replace(null, '/login?' + params)
      }
      throw error
    } finally {
      release?.()
      session.assertActive()
    }
  },
  async stream<E = AgentEvent>(path: string, onEvent: (event: E, id: string) => void, init: { lastEventId?: string; signal?: AbortSignal } = {}) {
    const { signal, release } = requestScope(init.signal)
    try {
      await transport.stream<E>(path, (event, id) => {
        session.assertActive()
        onEvent(event, id)
      }, { ...init, signal })
    } catch (error) {
      if (!signal.aborted && error instanceof ApiError && error.status === 401 && session.get()) {
        const params = new URLSearchParams({ redirect: location.pathname + location.search, expired: 'true' })
        await session.replace(null, '/login?' + params)
      }
      throw error
    } finally {
      release?.()
      session.assertActive()
    }
  },
}

export async function signOut() {
  requireSessionSupport()
  session.assertActive()
  const token = session.get()!.access_token
  // 撤销只发给退出时的会话，在换页后仍可送达，也不处理迟到的 401。
  void fetch(base + '/auth/sessions/current', {
    method: 'DELETE',
    keepalive: true,
    headers: { Authorization: `Bearer ${token}`, 'Idempotency-Key': newIdempotencyKey() },
  }).then((response) => {
    if (!response.ok) throw new Error(`退出登录请求失败：HTTP ${response.status}`)
  }).catch((error: unknown) => console.warn('退出登录请求失败', error))
  await session.replace(null, '/')
}

/** 结果是否不确定：网络中断、5xx、504 结果未知或服务端标记可重试。此时只能用同一幂等键核对或重试。 */
export function uncertain(error: unknown) {
  return !session.signal.aborted && (!(error instanceof ApiError) || error.outcomeUnknown || error.status >= 500 || error.body.retryable)
}

export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      refetchOnWindowFocus: false,
      retry: (count, error) => count < 1 && uncertain(error),
    },
  },
})

session.signal.addEventListener('abort', () => queryClient.clear())
