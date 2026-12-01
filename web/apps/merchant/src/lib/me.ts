import type { MerchantMe } from '@cartpilot/contracts'
import { useQuery } from '@tanstack/react-query'
import { api } from './api'

export type Me = MerchantMe & { permissions: string[] }

export const meQuery = { queryKey: ['me'], queryFn: () => api<Me>('/me'), staleTime: 60_000 }

export function useMe() {
  return useQuery(meQuery)
}

/** 当前角色是否有某个权限点；无权限的按钮不渲染。 */
export function useCan() {
  const { data } = useMe()
  return (permission: string) => Boolean(data?.permissions.includes(permission))
}
