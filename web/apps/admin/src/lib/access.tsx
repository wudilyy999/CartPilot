import { useQuery } from '@tanstack/react-query'
import type { AdminMe } from '@cartpilot/contracts'
import {
  ArrowLeftRight, Bot, CirclePlay, FileCheck, FlaskConical, FolderTree, Inbox, KeyRound, Landmark, LayoutDashboard, Megaphone, Package, Receipt, Scale, ScrollText,
  ShieldCheck, ShieldX, Store, ToggleLeft, Users, Wallet, type LucideIcon,
} from 'lucide-react'
import type { ReactNode } from 'react'
import { api } from './api'

export interface NavItem {
  to: string
  label: string
  perm: string
  icon: LucideIcon
}

export const NAV: { group: string; items: NavItem[] }[] = [
  { group: '概览', items: [{ to: '/', label: '运营看板', perm: 'dashboard:view', icon: LayoutDashboard }] },
  {
    group: '商家与商品',
    items: [
      { to: '/merchants/applications', label: '入驻审核', perm: 'merchant:application:view', icon: FileCheck },
      { to: '/merchants', label: '商家管理', perm: 'merchant:view', icon: Store },
      { to: '/products/audit', label: '商品审核', perm: 'product:audit', icon: ShieldCheck },
      { to: '/products', label: '商品管理', perm: 'product:view', icon: Package },
      { to: '/categories', label: '类目与属性', perm: 'category:view', icon: FolderTree },
    ],
  },
  {
    group: '交易',
    items: [
      { to: '/marketing/campaigns', label: '平台活动', perm: 'marketing:view', icon: Megaphone },
      { to: '/orders', label: '订单检索', perm: 'order:view', icon: Receipt },
      { to: '/aftersale/arbitration', label: '售后仲裁', perm: 'aftersale:view', icon: Scale },
    ],
  },
  {
    group: '资金与风控',
    items: [
      { to: '/finance/settlements', label: '结算', perm: 'finance:settlement:view', icon: Landmark },
      { to: '/finance/withdrawals', label: '提现审核', perm: 'finance:withdraw:view', icon: Wallet },
      { to: '/finance/reconciliation', label: '资金对账', perm: 'finance:reconcile:view', icon: ArrowLeftRight },
      { to: '/risk', label: '风控', perm: 'risk:view', icon: ShieldX },
    ],
  },
  {
    group: '智能体',
    items: [
      { to: '/ai/overview', label: '智能体运营', perm: 'ai:view', icon: Bot },
      { to: '/ai/runs', label: '运行回放', perm: 'ai:run:view', icon: CirclePlay },
      { to: '/ai/evals', label: '评测', perm: 'ai:eval:view', icon: FlaskConical },
    ],
  },
  {
    group: '运维',
    items: [
      { to: '/ops/messages', label: '消息与任务', perm: 'ops:mq:view', icon: Inbox },
      { to: '/ops/switches', label: '开关与降级', perm: 'ops:switch:view', icon: ToggleLeft },
    ],
  },
  {
    group: '系统',
    items: [
      { to: '/system/staff', label: '运营账号', perm: 'system:staff:view', icon: Users },
      { to: '/system/roles', label: '角色权限', perm: 'system:staff:view', icon: KeyRound },
      { to: '/system/audit', label: '操作审计', perm: 'system:audit:view', icon: ScrollText },
    ],
  },
]

/** 菜单按权限点过滤：没有任何可见项的分组整体隐藏。 */
export function visibleNav(permissions: string[]) {
  return NAV.map((g) => ({ ...g, items: g.items.filter((i) => permissions.includes(i.perm)) })).filter((g) => g.items.length > 0)
}

/** 当前路径对应的菜单项（最长前缀匹配；/ 只精确匹配）。 */
export function navItemFor(pathname: string) {
  return NAV.flatMap((g) => g.items)
    .filter((i) => pathname === i.to || (i.to !== '/' && pathname.startsWith(i.to + '/')))
    .sort((a, b) => b.to.length - a.to.length)[0]
}

export function useMe() {
  return useQuery({ queryKey: ['me'], queryFn: () => api<AdminMe>('/me'), staleTime: 60_000 })
}

export function usePermissions() {
  return useMe().data?.permissions ?? []
}

/** 按钮级权限：没有权限点时不渲染。 */
export function Can({ perm, children }: { perm: string; children: ReactNode }) {
  return usePermissions().includes(perm) ? children : null
}
