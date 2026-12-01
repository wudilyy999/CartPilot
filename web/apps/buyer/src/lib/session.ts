import { ApiError } from '@cartpilot/api-client'
import type { BuyerProfile } from '@cartpilot/contracts'
import { useSyncExternalStore } from 'react'

export interface StoredSession {
  access_token: string
  refresh_token: string
  user: BuyerProfile
}

// 旧文档只认识旧键；不能把新版凭据写回旧键，也不继承旧登录。
const KEY = 'vc.buyer.session.v2'
localStorage.removeItem('vc.buyer.session')
const listeners = new Set<() => void>()
const lifetime = new AbortController()
const sessionChanged = new ApiError(409, { code: 'SESSION_CHANGED', message: '登录会话已切换', request_id: '', retryable: false })
let stored = localStorage.getItem(KEY)
let current = JSON.parse(stored ?? 'null') as StoredSession | null

export const sessionUnsupportedMessage = '当前浏览器无法安全管理登录会话。请使用较新版本的浏览器，通过 HTTPS 访问后重试。'

export function supportsSessionChanges() {
  return typeof navigator.locks?.request === 'function' && typeof crypto.randomUUID === 'function'
}

export function requireSessionSupport() {
  if (!supportsSessionChanges()) {
    throw new ApiError(400, { code: 'SESSION_UNSUPPORTED', message: sessionUnsupportedMessage, request_id: '', retryable: false })
  }
}

function notify() {
  for (const listener of listeners) listener()
}

function retire(target?: string) {
  // 先屏蔽整个旧文档（包括弹层），再取消请求与缓存，最后换文档。
  document.documentElement.style.display = 'none'
  lifetime.abort(sessionChanged)
  if (target !== undefined) history.replaceState(null, '', target)
  location.reload()
}

export function safeRedirect(target?: string | null) {
  const path = target?.replace(/[\t\r\n]/g, '').replace(/\\/g, '/')
  return path?.startsWith('/') && !path.startsWith('//') ? path : '/'
}

function reconcile() {
  if (lifetime.signal.aborted) return
  const latest = localStorage.getItem(KEY)
  if (latest === stored) return
  const next = JSON.parse(latest ?? 'null') as StoredSession | null
  if (next?.access_token !== current?.access_token || next?.refresh_token !== current?.refresh_token || next?.user.id !== current?.user.id) {
    // 若退出后已经被带到登录页，跨标签页登录时从新文档回到来源页。
    const target = next && !current && location.pathname === '/login'
      ? safeRedirect(new URLSearchParams(location.search).get('redirect'))
      : undefined
    retire(target)
    return
  }
  stored = latest
  current = next
  notify()
}

function assertActive() {
  // storage 通知可能排在网络回调后，不能把它当作唯一的判断依据。
  reconcile()
  if (lifetime.signal.aborted) throw sessionChanged
}

window.addEventListener('storage', (event) => {
  if (event.storageArea === localStorage && (event.key === KEY || event.key === null)) reconcile()
})

window.addEventListener('pagehide', (event) => {
  if (event.persisted) document.documentElement.style.display = 'none'
})

window.addEventListener('pageshow', (event) => {
  if (!event.persisted) return
  reconcile()
  if (!lifetime.signal.aborted) document.documentElement.style.removeProperty('display')
})

export const session = {
  signal: lifetime.signal,
  assertActive,
  get: () => lifetime.signal.aborted ? null : current,
  replace(next: StoredSession | null, target: string) {
    requireSessionSupport()
    // 跨标签页串行化检查与写入，旧 401 无法在新会话写入后删除它。
    return navigator.locks.request(KEY, () => {
      assertActive()
      if (next) localStorage.setItem(KEY, JSON.stringify(next))
      else localStorage.removeItem(KEY)
      retire(target)
    })
  },
  updateProfile(user: BuyerProfile) {
    requireSessionSupport()
    return navigator.locks.request(KEY, () => {
      assertActive()
      current = { ...current!, user }
      stored = JSON.stringify(current)
      localStorage.setItem(KEY, stored)
      notify()
    })
  },
  subscribe(listener: () => void) {
    listeners.add(listener)
    return () => listeners.delete(listener)
  },
}

export const useSession = () => useSyncExternalStore(session.subscribe, session.get)
