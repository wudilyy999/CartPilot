import { createRootRoute, Link, Outlet } from '@tanstack/react-router'
import { EmptyState } from '@cartpilot/ui'
import { Shell } from '../components/Shell'

export const Route = createRootRoute({
  component: () => (
    <Shell>
      <Outlet />
    </Shell>
  ),
  notFoundComponent: () => (
    <div className="b-wrap">
      <EmptyState
        title="这个页面不存在"
        body="链接可能已失效，或者商品已经下架。"
        action={
          <Link to="/" className="vc-btn vc-btn--primary">
            回到首页
          </Link>
        }
      />
    </div>
  ),
})
