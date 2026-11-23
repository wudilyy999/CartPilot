import { describe, expect, it } from 'vitest'
import { routePermission, visibleNav } from './permissions'

const SERVICE = ['dashboard.view', 'messages.view', 'orders.view', 'orders.ship', 'orders.reveal', 'aftersale.view', 'aftersale.handle', 'reviews.view', 'reviews.reply']
const FINANCE = ['dashboard.view', 'messages.view', 'finance.view', 'finance.withdraw']
const OPERATOR = ['dashboard.view', 'messages.view', 'products.view', 'products.edit', 'inventory.view', 'inventory.adjust', 'marketing.view', 'marketing.edit', 'data.view', 'assistant.use', 'reviews.view', 'reviews.reply', 'reviews.appeal']

const paths = (permissions: string[]) => visibleNav(permissions).flatMap((g) => g.items.map((i) => i.to))

describe('visibleNav', () => {
  it('客服只看到订单、售后、评价与通用入口', () => {
    expect(paths(SERVICE)).toEqual(['/', '/orders', '/aftersale', '/reviews', '/messages'])
  })

  it('财务只看到资金与通用入口，空分组不渲染', () => {
    expect(paths(FINANCE)).toEqual(['/', '/finance', '/messages'])
    expect(visibleNav(FINANCE).map((g) => g.group)).toEqual([undefined, '经营', '店铺'])
  })

  it('运营看不到订单、售后、资金与店铺设置', () => {
    const visible = paths(OPERATOR)
    expect(visible).toContain('/products')
    expect(visible).toContain('/assistant')
    for (const hidden of ['/orders', '/aftersale', '/finance', '/shop/settings']) expect(visible).not.toContain(hidden)
  })
})

describe('routePermission', () => {
  it('子页面继承菜单权限，商品编辑需要编辑权限', () => {
    expect(routePermission('/orders/R20261113001')).toBe('orders.view')
    expect(routePermission('/aftersale/AS001')).toBe('aftersale.view')
    expect(routePermission('/products/new')).toBe('products.edit')
    expect(routePermission('/products/p-1/edit')).toBe('products.edit')
    expect(routePermission('/shop/settings')).toBe('shop.manage')
    expect(routePermission('/')).toBe('dashboard.view')
  })

  it('财务直接访问订单页时没有对应权限', () => {
    expect(FINANCE).not.toContain(routePermission('/orders'))
    expect(SERVICE).not.toContain(routePermission('/finance'))
  })
})
