import { createFileRoute } from '@tanstack/react-router'
import { PageHeader } from '../components/Page'
import { SavedList } from '../components/SavedList'
import { requireLogin } from '../lib/guard'

export const Route = createFileRoute('/me/favorites')({ beforeLoad: requireLogin, component: Favorites })

function Favorites() {
  return (
    <div className="b-wrap">
      <PageHeader title="收藏" back={{ to: '/me', label: '我的' }} subtitle="降价时会在这里标出来。" />
      <SavedList kind="favorites" empty={{ title: '还没有收藏', body: '在商品页点“收藏”，降价时一眼就能看到。' }} />
    </div>
  )
}
