import { createFileRoute, redirect } from '@tanstack/react-router'
import { ApiError } from '@cartpilot/api-client'
import { ErrorState } from '@cartpilot/ui'
import { Shell } from '../components/Shell'
import { session } from '../lib/api'
import { meQuery } from '../lib/me'

/** 登录且已选择店铺后的后台布局。未选店铺回到登录页的店铺选择步骤。 */
export const Route = createFileRoute('/_app')({
  beforeLoad: async ({ context, location }) => {
    if (!session.token()) throw redirect({ to: '/login', search: { redirect: location.href } })
    try {
      await context.queryClient.ensureQueryData(meQuery)
    } catch (error) {
      if (error instanceof ApiError && error.code === 'SHOP_NOT_SELECTED') throw redirect({ to: '/login', search: { redirect: location.href } })
      throw error
    }
  },
  component: Shell,
  errorComponent: ({ error, reset }) => (
    <div className="vc-forbidden">
      <ErrorState error={error} onRetry={reset} title="商家中心没能打开" />
    </div>
  ),
})
