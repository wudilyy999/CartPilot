import { Outlet, createRootRoute } from '@tanstack/react-router'
import { EmptyState } from '@cartpilot/ui'

export const Route = createRootRoute({
  component: Outlet,
  notFoundComponent: () => (
    <div className="vc-forbidden">
      <EmptyState title="页面不存在" body="地址可能已变更，请从左侧菜单进入。" />
    </div>
  ),
})
