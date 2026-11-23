import { createFileRoute } from '@tanstack/react-router'
import { useState } from 'react'
import { Confirm } from '../components/Modal'
import { ActionError, PageHeader } from '../components/Page'
import { SavedList } from '../components/SavedList'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { requireLogin } from '../lib/guard'

export const Route = createFileRoute('/me/history')({ beforeLoad: requireLogin, component: History })

function History() {
  const [confirm, setConfirm] = useState(false)
  const clear = useAction((_: null, key) => client.request('/me/history', { method: 'DELETE', body: {}, idempotencyKey: key }), {
    onSuccess: () => {
      setConfirm(false)
      void queryClient.invalidateQueries({ queryKey: ['history'] })
      void queryClient.invalidateQueries({ queryKey: ['overview'] })
    },
  })
  return (
    <div className="b-wrap">
      <PageHeader
        title="浏览足迹"
        back={{ to: '/me', label: '我的' }}
        actions={
          <button type="button" className="b-chip" onClick={() => setConfirm(true)}>
            清空足迹
          </button>
        }
      />
      <SavedList kind="history" empty={{ title: '还没有浏览记录', body: '看过的商品会出现在这里，方便回头找。' }} />
      <Confirm open={confirm} onOpenChange={setConfirm} title="清空全部足迹？" consequence="清空后无法恢复，“为你推荐”也会暂时回到热销排序。" confirmLabel="清空" danger loading={clear.isPending} onConfirm={() => clear.mutate(null)}>
        <ActionError error={clear.error} />
      </Confirm>
    </div>
  )
}
