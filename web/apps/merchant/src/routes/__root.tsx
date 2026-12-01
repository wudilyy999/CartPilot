import type { QueryClient } from '@tanstack/react-query'
import { createRootRouteWithContext, Link, Outlet } from '@tanstack/react-router'
import { EmptyState } from '@cartpilot/ui'

export const Route = createRootRouteWithContext<{ queryClient: QueryClient }>()({
  component: Outlet,
  notFoundComponent: () => (
    <div className="vc-forbidden">
      <EmptyState
        title="这个页面不存在"
        body="链接可能已失效。"
        action={
          <Link to="/" className="vc-btn vc-btn--primary">
            回到工作台
          </Link>
        }
      />
    </div>
  ),
})
