import type { AgentEvent, ApiErrorBody } from '@cartpilot/contracts'

export class ApiError extends Error {
  readonly status: number
  readonly body: ApiErrorBody

  constructor(status: number, body: ApiErrorBody) {
    super(body.message)
    this.status = status
    this.body = body
  }

  get code() {
    return this.body.code
  }

  get outcomeUnknown() {
    return this.status === 504 && this.body.code === 'OUTCOME_UNKNOWN'
  }
}

export interface ClientOptions {
  /** 网关前缀，例如 /api/buyer/v1 */
  base: string
  /** 读取当前访问令牌 */
  token: () => string | undefined
  /** HTTP 缓存策略；默认由浏览器决定。 */
  cache?: RequestCache
  /** 401 时回调（跳转登录） */
  onUnauthenticated?: () => void
}

export interface RequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE'
  query?: Record<string, string | number | boolean | undefined | null>
  body?: unknown
  /** 写操作的幂等键；未提供时为每次调用生成新键。重试同一操作时必须传入同一个键。 */
  idempotencyKey?: string
  signal?: AbortSignal
}

export function newIdempotencyKey() {
  return crypto.randomUUID()
}

function buildUrl(base: string, path: string, query?: RequestOptions['query']) {
  const url = new URL(base + path, window.location.origin)
  for (const [key, value] of Object.entries(query ?? {})) {
    if (value !== undefined && value !== null && value !== '') url.searchParams.set(key, String(value))
  }
  return url.pathname + url.search
}

export function createClient(options: ClientOptions) {
  async function request<T>(path: string, init: RequestOptions = {}): Promise<T> {
    const method = init.method ?? 'GET'
    const headers: Record<string, string> = { Accept: 'application/json' }
    const token = options.token()
    if (token) headers.Authorization = `Bearer ${token}`
    if (init.body !== undefined) headers['Content-Type'] = 'application/json'
    if (method !== 'GET') headers['Idempotency-Key'] = init.idempotencyKey ?? newIdempotencyKey()

    const response = await fetch(buildUrl(options.base, path, init.query), {
      method,
      headers,
      body: init.body === undefined ? undefined : JSON.stringify(init.body),
      signal: init.signal,
      cache: options.cache,
    })
    if (response.status === 204) return undefined as T
    const payload = await response.json()
    if (!response.ok) {
      if (response.status === 401) options.onUnauthenticated?.()
      throw new ApiError(response.status, payload as ApiErrorBody)
    }
    return payload as T
  }

  /**
   * 读取 SSE 事件流（fetch 实现，以便携带 Authorization 与 Last-Event-ID）。
   * 断线后由调用方用 lastEventId 重新调用以续传。
   */
  async function stream<E = AgentEvent>(
    path: string,
    onEvent: (event: E, id: string) => void,
    init: { lastEventId?: string; signal?: AbortSignal } = {},
  ) {
    const headers: Record<string, string> = { Accept: 'text/event-stream' }
    const token = options.token()
    if (token) headers.Authorization = `Bearer ${token}`
    if (init.lastEventId) headers['Last-Event-ID'] = init.lastEventId
    const response = await fetch(buildUrl(options.base, path), { headers, signal: init.signal, cache: options.cache })
    if (!response.ok) {
      const fallback: ApiErrorBody = {
        code: `HTTP_${response.status}`,
        message: `事件流暂时无法读取（HTTP ${response.status}）`,
        request_id: response.headers.get('X-Request-ID') ?? '',
        retryable: response.status >= 500,
      }
      let body = fallback
      if (response.headers.get('Content-Type')?.includes('application/json')) {
        try {
          body = (await response.json()) as ApiErrorBody
        } catch (error) {
          if (!(error instanceof SyntaxError)) throw error
        }
      }
      throw new ApiError(response.status, body)
    }
    if (!response.body || !response.headers.get('Content-Type')?.startsWith('text/event-stream')) {
      throw new Error('服务器没有返回事件流')
    }
    const reader = response.body.pipeThrough(new TextDecoderStream()).getReader()
    let buffer = ''
    for (;;) {
      const { value, done } = await reader.read()
      if (done) return
      buffer += value
      let boundary = buffer.indexOf('\n\n')
      while (boundary !== -1) {
        const frame = buffer.slice(0, boundary)
        buffer = buffer.slice(boundary + 2)
        boundary = buffer.indexOf('\n\n')
        let id = ''
        let data = ''
        for (const line of frame.split('\n')) {
          if (line.startsWith('id:')) id = line.slice(3).trim()
          else if (line.startsWith('data:')) data += line.slice(5).trim()
        }
        if (data) onEvent(JSON.parse(data) as E, id)
      }
    }
  }

  return { request, stream }
}

export type Client = ReturnType<typeof createClient>

/** 金额格式化：后端返回分，前端只负责展示。 */
export function formatCents(cents: number, options: { sign?: boolean; compact?: boolean } = {}) {
  const yuan = cents / 100
  const text = options.compact && Math.abs(yuan) >= 10000
    ? `${(yuan / 10000).toFixed(yuan >= 1e6 ? 0 : 1)}万`
    : yuan.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
  const sign = options.sign && cents > 0 ? '+' : cents < 0 ? '-' : ''
  return `${sign}¥${text.replace('-', '')}`
}

const dateTime = new Intl.DateTimeFormat('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })
const fullDate = new Intl.DateTimeFormat('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit' })

export function formatTime(iso: string) {
  return dateTime.format(new Date(iso))
}

export function formatDate(iso: string) {
  return fullDate.format(new Date(iso))
}

export function relativeTime(iso: string, now = Date.now()) {
  const seconds = Math.round((now - new Date(iso).getTime()) / 1000)
  if (seconds < 60) return '刚刚'
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟前`
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} 小时前`
  if (seconds < 86400 * 7) return `${Math.floor(seconds / 86400)} 天前`
  return formatDate(iso)
}

/** 剩余时间（mm:ss 或 hh:mm:ss），用于付款与秒杀倒计时。 */
export function countdown(targetIso: string, now = Date.now()) {
  const total = Math.max(0, Math.floor((new Date(targetIso).getTime() - now) / 1000))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return { total, text: h > 0 ? `${pad(h)}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}` }
}
