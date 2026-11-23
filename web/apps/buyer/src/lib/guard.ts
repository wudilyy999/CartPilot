import { redirect } from '@tanstack/react-router'
import { session } from './session'

/** 需登录页面：未登录时跳转 /login?redirect=当前地址（docs/platform/02 §4）。 */
export function requireLogin({ location }: { location: { href: string } }) {
  if (!session.get()) throw redirect({ to: '/login', search: { redirect: location.href } })
}
