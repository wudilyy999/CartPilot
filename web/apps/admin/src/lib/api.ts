import { createClient } from '@cartpilot/api-client'

const TOKEN_KEY = 'vc.admin.token'

export const getToken = () => localStorage.getItem(TOKEN_KEY) ?? undefined
export const setToken = (token: string) => localStorage.setItem(TOKEN_KEY, token)
export const clearToken = () => localStorage.removeItem(TOKEN_KEY)

const client = createClient({
  base: '/api/admin/v1',
  token: getToken,
  onUnauthenticated: () => {
    clearToken()
    if (location.pathname !== '/login') location.assign(`/login?redirect=${encodeURIComponent(location.pathname + location.search)}`)
  },
})

export const api = client.request

export type Paged<T> = { items: T[]; total: number; page: number; page_size: number; degraded?: string[] }
