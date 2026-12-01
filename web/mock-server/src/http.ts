import { createHash } from 'node:crypto'
import type { Context, MiddlewareHandler, Next } from 'hono'
import type { ApiErrorBody } from '@cartpilot/contracts'

/** 业务错误：路由抛出后由统一处理器转换为接口约定的错误体。 */
export class Fail extends Error {
  constructor(
    readonly status: 400 | 401 | 403 | 404 | 409 | 412 | 422 | 429 | 503 | 504,
    readonly code: string,
    message: string,
    readonly details?: Record<string, unknown>,
    readonly retryable = false,
  ) {
    super(message)
  }
}

export function requestId() {
  return 'req_' + crypto.randomUUID().replaceAll('-', '').slice(0, 20)
}

export function errorBody(error: Fail, id: string): ApiErrorBody {
  return { code: error.code, message: error.message, request_id: id, details: error.details, retryable: error.retryable }
}

export const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

/** 模拟网络延迟：默认 120–320ms，环境变量 MOCK_LATENCY=0 关闭。 */
export const latency: MiddlewareHandler = async (_c, next) => {
  if (process.env.MOCK_LATENCY !== '0') await sleep(120 + Math.random() * 200)
  await next()
}

/**
 * 网关幂等第一层（docs/platform/03 §5）：同主体同键同指纹返回缓存结果，不同指纹返回 409。
 * 5xx 与未处理异常不缓存，允许用同一键重试。
 */
const idempotency = new Map<string, { fingerprint: string; status: number; body: unknown } | { fingerprint: string; processing: true }>()

export const idempotent: MiddlewareHandler = async (c, next) => {
  if (c.req.method === 'GET') return next()
  // 上传先校验当前店铺权限，再按员工与店铺重放。
  if (/^\/api\/merchant\/v1\/uploads\/(?:presign|content\/[^/]+)$/.test(c.req.path)) return next()
  const subject = c.req.header('Authorization') ?? 'anonymous'
  const body = await c.req.raw.clone().text()
  return replay(c, next, subject, `${c.req.method} ${c.req.path} ${body}`)
}

export async function imageIdempotency(c: Context, next: Next, subject: string) {
  const key = c.req.header('Idempotency-Key') ?? ''
  if (!/^[a-zA-Z0-9_-]{1,64}$/.test(key)) throw new Fail(400, 'INVALID_ARGUMENT', '缺少有效的 Idempotency-Key 请求头')
  const request = c.req.raw.clone()
  let content: string
  if (c.req.method === 'PUT') {
    content = (c.req.header('Content-Type') ?? '') + ' ' + createHash('sha256').update(Buffer.from(await request.arrayBuffer())).digest('hex')
  } else {
    let input
    try { input = await request.json() } catch (error) {
      if (error instanceof SyntaxError) throw new Fail(400, 'INVALID_ARGUMENT', '请求体不是合法的 JSON')
      throw error
    }
    content = JSON.stringify(input, (_key, value) =>
      value && typeof value === 'object' && !Array.isArray(value) ? Object.fromEntries(Object.entries(value).sort(([a], [b]) => a.localeCompare(b))) : value)
  }
  return replay(c, next, subject, `${c.req.method} ${c.req.path} ${content}`, true)
}

async function replay(c: Context, next: Next, subject: string, fingerprint: string, image = false) {
  const key = c.req.header('Idempotency-Key')
  if (!key) throw new Fail(400, 'INVALID_ARGUMENT', '缺少 Idempotency-Key 请求头')
  const slot = `${subject}:${key}`
  const existing = idempotency.get(slot)
  if (existing) {
    if (existing.fingerprint !== fingerprint && (image || !('processing' in existing))) throw new Fail(409, 'IDEMPOTENCY_KEY_REUSED', '同一请求号对应了不同的内容')
    if ('processing' in existing) throw new Fail(409, 'IDEMPOTENCY_IN_PROGRESS', '同一请求仍在处理中', undefined, true)
    return existing.status === 204 ? c.body(null, 204) : c.json(existing.body as object, existing.status as 200)
  }
  idempotency.set(slot, { fingerprint, processing: true })
  try {
    await next()
  } catch (error) {
    idempotency.delete(slot)
    throw error
  }
  if (c.res.status >= 500 || c.res.headers.get('Content-Type')?.includes('event-stream')) {
    idempotency.delete(slot)
    return
  }
  if (image) setTimeout(() => idempotency.delete(slot), 86_400_000).unref()
  const cloned = c.res.clone()
  idempotency.set(slot, { fingerprint, status: cloned.status, body: cloned.status === 204 ? null : await cloned.json() })
}

/** 读取 JSON 请求体；格式错误属于系统边界错误。 */
export async function body<T>(c: Context): Promise<T> {
  const text = await c.req.text()
  if (!text) return {} as T
  try {
    return JSON.parse(text) as T
  } catch {
    throw new Fail(400, 'INVALID_ARGUMENT', '请求体不是合法的 JSON')
  }
}

export function pageParams(c: Context) {
  const page = Math.max(1, Number(c.req.query('page') ?? 1))
  const pageSize = Math.min(100, Math.max(1, Number(c.req.query('page_size') ?? 20)))
  return { page, pageSize }
}

export function paginate<T>(items: T[], page: number, pageSize: number) {
  return { items: items.slice((page - 1) * pageSize, page * pageSize), total: items.length, page, page_size: pageSize }
}

/** 游标分页：游标为下一页起始下标的 base64。 */
export function cursorPage<T>(items: T[], cursor: string | undefined, limit = 20) {
  const start = cursor ? Number(Buffer.from(cursor, 'base64url').toString()) : 0
  const slice = items.slice(start, start + limit)
  const next = start + limit
  return { items: slice, has_more: next < items.length, next_cursor: next < items.length ? Buffer.from(String(next)).toString('base64url') : undefined }
}
