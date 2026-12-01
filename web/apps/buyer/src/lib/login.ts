import type { BuyerProfile, Session } from '@cartpilot/contracts'
import { client } from './api'
import { safeRedirect, session } from './session'

/** 登录 / 注册（B-AUTH-02）：保存会话后在新文档回到来源页。 */
export async function signIn(body: Record<string, unknown>, key: string, target?: string) {
  const result = await client.request<Session & { user: BuyerProfile }>('/auth/sessions', { method: 'POST', body: { ...body, device_name: navigator.userAgent.includes('Mobile') ? '手机浏览器' : '电脑浏览器' }, idempotencyKey: key })
  await session.replace({ access_token: result.access_token, refresh_token: result.refresh_token, user: result.user }, safeRedirect(target))
}
