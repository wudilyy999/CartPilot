import { ApiError, createClient, newIdempotencyKey } from '@voyacart/api-client'

const TOKEN = 'vc.merchant.token'
export const BASE = '/api/merchant/v1'

export const session = {
  token: () => localStorage.getItem(TOKEN) ?? undefined,
  set: (token: string) => localStorage.setItem(TOKEN, token),
  clear: () => localStorage.removeItem(TOKEN),
}

export const client = createClient({
  base: BASE,
  token: session.token,
  onUnauthenticated() {
    session.clear()
    if (location.pathname !== '/login') location.assign(`/login?redirect=${encodeURIComponent(location.pathname + location.search)}`)
  },
})

export const api = client.request

export async function uploadLicense(file: File) {
  if (!['image/jpeg', 'image/png', 'image/webp'].includes(file.type)) throw new Error('只支持 JPG、PNG、WebP 图片')
  if (file.size > 5 * 1024 * 1024) throw new Error('图片不能超过 5 MB')
  const response = await fetch(`${BASE}/onboarding/licenses`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${session.token()}`, 'Idempotency-Key': newIdempotencyKey(), 'Content-Type': file.type },
    body: file,
  })
  if (!response.ok) throw new ApiError(response.status, await response.json())
  const result: { key: string } = await response.json()
  return result.key
}

function isMerchantApi(url: string) {
  const target = new URL(url, location.origin)
  return target.origin === location.origin && target.pathname.startsWith(`${BASE}/`)
}

/** 带令牌下载文件（导出、结算单明细）。url 为服务端返回的完整路径。 */
export async function download(url: string) {
  const token = session.token()
  const response = await fetch(url, isMerchantApi(url) && token ? { headers: { Authorization: `Bearer ${token}` } } : { credentials: 'omit' })
  if (!response.ok) throw new ApiError(response.status, await response.json())
  const name = /filename="([^"]+)"/.exec(response.headers.get('Content-Disposition') ?? '')?.[1] ?? 'download'
  const href = URL.createObjectURL(await response.blob())
  const link = document.createElement('a')
  link.href = href
  link.download = name
  link.click()
  URL.revokeObjectURL(href)
}

/** 图片直传：先取预签名地址，再把文件 PUT 到对象存储；返回保存商品时使用的图片地址。 */
export async function uploadImage(file: File) {
  if (!['image/jpeg', 'image/png', 'image/webp'].includes(file.type)) throw new Error('只支持 JPG、PNG、WebP 图片')
  if (file.size > 5 * 1024 * 1024) throw new Error('图片不能超过 5 MB')
  const token = session.token()
  const presign = await api<{ upload_url: string; url: string; headers: Record<string, string> }>('/uploads/presign', { method: 'POST', body: { content_type: file.type, size: file.size } })
  if (session.token() !== token) throw new Error('登录状态已变化，请重新上传')
  const headers = new Headers(presign.headers)
  const throughMerchantApi = isMerchantApi(presign.upload_url)
  if (throughMerchantApi && token) {
    headers.set('Authorization', `Bearer ${token}`)
    headers.set('Idempotency-Key', newIdempotencyKey())
  }
  const response = await fetch(presign.upload_url, { method: 'PUT', headers, credentials: throughMerchantApi ? 'same-origin' : 'omit', body: file })
  if (!response.ok) throw new ApiError(response.status, await response.json())
  return presign.url
}
