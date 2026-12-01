import type { StaffRole } from '@cartpilot/contracts'
import type { LucideIcon } from 'lucide-react'
import { BadgePercent, BarChart3, Boxes, House, Inbox, MessageSquareText, Package, Receipt, RotateCcw, Settings, Sparkles, Wallet, Zap } from 'lucide-react'

export interface NavItem {
  to: string
  label: string
  icon: LucideIcon
  permission: string
  /** 侧栏角标来自工作台待办的计数键 */
  badge?: string
}

/** 左侧菜单；按服务端返回的权限点渲染（店主全部、运营商品营销数据、客服订单与售后、财务结算提现）。 */
export const NAV: { group?: string; items: NavItem[] }[] = [
  { items: [{ to: '/', label: '工作台', icon: House, permission: 'dashboard.view' }] },
  {
    group: '商品',
    items: [
      { to: '/products', label: '商品管理', icon: Package, permission: 'products.view' },
      { to: '/inventory', label: '库存', icon: Boxes, permission: 'inventory.view', badge: 'stock_low' },
    ],
  },
  {
    group: '交易',
    items: [
      { to: '/orders', label: '订单', icon: Receipt, permission: 'orders.view', badge: 'to_ship' },
      { to: '/aftersale', label: '售后', icon: RotateCcw, permission: 'aftersale.view', badge: 'aftersale' },
      { to: '/reviews', label: '评价', icon: MessageSquareText, permission: 'reviews.view' },
    ],
  },
  {
    group: '营销',
    items: [
      { to: '/marketing/coupons', label: '店铺券', icon: BadgePercent, permission: 'marketing.view' },
      { to: '/marketing/flash', label: '秒杀报名', icon: Zap, permission: 'marketing.view' },
    ],
  },
  {
    group: '经营',
    items: [
      { to: '/finance', label: '资金', icon: Wallet, permission: 'finance.view' },
      { to: '/data', label: '经营数据', icon: BarChart3, permission: 'data.view' },
      { to: '/assistant', label: '经营助手', icon: Sparkles, permission: 'assistant.use' },
    ],
  },
  {
    group: '店铺',
    items: [
      { to: '/messages', label: '消息', icon: Inbox, permission: 'messages.view' },
      { to: '/shop/settings', label: '店铺设置', icon: Settings, permission: 'shop.manage' },
    ],
  },
]

export function visibleNav(permissions: string[]) {
  return NAV.map((group) => ({ ...group, items: group.items.filter((item) => permissions.includes(item.permission)) })).filter((group) => group.items.length > 0)
}

/** 页面访问需要的权限点；直接访问无权限的地址时显示无权限页。 */
export function routePermission(pathname: string) {
  if (/^\/products\/(new|[^/]+\/edit)\/?$/.test(pathname)) return 'products.edit'
  if (pathname === '/') return 'dashboard.view'
  const item = NAV.flatMap((g) => g.items).filter((i) => i.to !== '/' && (pathname === i.to || pathname.startsWith(`${i.to}/`))).sort((a, b) => b.to.length - a.to.length)[0]
  return item?.permission
}

export const ROLE_LABEL: Record<StaffRole, string> = { owner: '店主', operator: '运营', service: '客服', finance: '财务' }
