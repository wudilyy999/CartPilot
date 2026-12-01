import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import type { AdminMe } from '@cartpilot/contracts'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { ActionButton } from '../components/ActionModal'
import { Can, navItemFor, visibleNav } from './access'

const VIEWER = ['dashboard:view', 'merchant:view', 'product:view', 'order:view', 'ai:run:view']

function withPermissions(permissions: string[], children: ReactNode) {
  const client = new QueryClient()
  client.setQueryData<AdminMe>(['me'], { staff: { id: 'st-1', name: '测试', title: '' }, permissions })
  return (
    <QueryClientProvider client={client}>
      <App>{children}</App>
    </QueryClientProvider>
  )
}

describe('visibleNav', () => {
  it('只读观察员只看到被授权的菜单，空分组整体隐藏', () => {
    const nav = visibleNav(VIEWER)
    expect(nav.flatMap((g) => g.items.map((i) => i.to))).toEqual(['/', '/merchants', '/products', '/orders', '/ai/runs'])
    expect(nav.map((g) => g.group)).toEqual(['概览', '商家与商品', '交易', '智能体'])
  })

  it('没有任何权限点时没有菜单', () => {
    expect(visibleNav([])).toEqual([])
  })
})

describe('navItemFor', () => {
  it('按最长前缀匹配，详情页归属到列表菜单', () => {
    expect(navItemFor('/ai/runs/RN1176')?.perm).toBe('ai:run:view')
    expect(navItemFor('/merchants/applications')?.perm).toBe('merchant:application:view')
    expect(navItemFor('/merchants')?.perm).toBe('merchant:view')
    expect(navItemFor('/')?.perm).toBe('dashboard:view')
    expect(navItemFor('/unknown')).toBeUndefined()
  })
})

describe('按钮级权限', () => {
  it('Can 在没有权限点时不渲染', () => {
    render(withPermissions(VIEWER, <><Can perm="merchant:freeze"><button type="button">冻结</button></Can><Can perm="merchant:view"><span>商家列表</span></Can></>))
    expect(screen.queryByRole('button', { name: '冻结' })).toBeNull()
    expect(screen.getByText('商家列表')).toBeTruthy()
  })

  it('没有权限的写操作按钮不渲染，有权限才出现', () => {
    const button = <ActionButton perm="ops:deadletter:handle" label="丢弃" title="丢弃死信" submit={async () => null} />
    const { unmount } = render(withPermissions(VIEWER, button))
    expect(screen.queryByRole('button', { name: /丢\s*弃/ })).toBeNull()
    unmount()
    render(withPermissions(['ops:deadletter:handle'], button))
    expect(screen.getByRole('button', { name: /丢\s*弃/ })).toBeTruthy()
  })
})
