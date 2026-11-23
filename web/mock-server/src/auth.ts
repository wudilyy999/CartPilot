import type { MiddlewareHandler } from 'hono'
import { Fail } from './http'

/**
 * 模拟鉴权：令牌形如 `demo-{端}-{主体}`，例如 demo-buyer-u-1001。
 * 只校验格式与端是否匹配；真实签名与吊销见 docs/platform/03 §3。
 */
export function requireAuth(side: 'buyer' | 'merchant' | 'admin'): MiddlewareHandler {
  return async (c, next) => {
    const header = c.req.header('Authorization') ?? ''
    const token = header.replace(/^Bearer\s+/, '')
    if (!token.startsWith(`demo-${side}-`)) throw new Fail(401, 'UNAUTHENTICATED', '请先登录')
    c.set('subject' as never, token.slice(`demo-${side}-`.length) as never)
    await next()
  }
}

export function issueToken(side: 'buyer' | 'merchant' | 'admin', subject: string) {
  return { access_token: `demo-${side}-${subject}`, refresh_token: `refresh-${side}-${subject}`, expires_in: 900 }
}
