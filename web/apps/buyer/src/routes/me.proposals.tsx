import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link, useRouter } from '@tanstack/react-router'
import { newIdempotencyKey } from '@cartpilot/api-client'
import { ProposalCard } from '@cartpilot/agent-ui'
import type { Proposal } from '@cartpilot/contracts'
import { Button, EmptyState, Skeleton } from '@cartpilot/ui'
import { ClipboardCheck } from 'lucide-react'
import { useState } from 'react'
import { Loadable } from '../components/Loadable'
import { Confirm } from '../components/Modal'
import { PageHeader, Tabs } from '../components/Page'
import { client, queryClient } from '../lib/api'
import { useAgentStatus } from '../lib/assistant'
import { requireLogin } from '../lib/guard'
import { useUi } from '../lib/ui'

export const Route = createFileRoute('/me/proposals')({ beforeLoad: requireLogin, component: Proposals })

/** 待确认中心（P-B26）：助手提出的全部改动预览；可逐个批准/拒绝，也可批量拒绝。 */
function Proposals() {
  const router = useRouter()
  const toast = useUi((s) => s.toast)
  const status = useAgentStatus()
  const [tab, setTab] = useState<'pending' | 'all'>('pending')
  const [confirm, setConfirm] = useState(false)
  const [rejecting, setRejecting] = useState(false)
  const [failures, setFailures] = useState<string[]>([])
  const query = useQuery({ queryKey: ['proposals', tab], queryFn: () => client.request<{ items: Proposal[] }>('/agent/proposals', { query: { status: tab === 'pending' ? 'pending' : undefined } }) })
  const pending = tab === 'pending' ? (query.data?.items ?? []) : (query.data?.items.filter((p) => p.status === 'pending') ?? [])

  function changed() {
    void queryClient.invalidateQueries()
  }

  /** 批量拒绝：逐个提交（每个预览各自的幂等键与版本），失败项保留并列出原因。 */
  async function rejectAll() {
    setRejecting(true)
    const failed: string[] = []
    for (const p of pending) {
      try {
        await client.request(`/agent/proposals/${p.id}/decision`, { method: 'POST', body: { decision: 'reject', proposal_version: p.version }, idempotencyKey: newIdempotencyKey() })
      } catch (error) {
        failed.push(`「${p.title}」：${(error as Error).message}`)
      }
    }
    setRejecting(false)
    setConfirm(false)
    setFailures(failed)
    if (!failed.length) toast(`已拒绝 ${pending.length} 项操作`, 'success')
    changed()
  }

  return (
    <div className="b-wrap b-wrap--narrow">
      <PageHeader
        title="待我确认"
        back={{ to: '/me', label: '我的' }}
        subtitle="你可以在这里确认助手提出的提醒，也可以拒绝待处理提案。"
        actions={
          pending.length > 1 && (
            <Button variant="secondary" onClick={() => setConfirm(true)}>
              全部拒绝
            </Button>
          )
        }
      />
      <Tabs
        label="筛选"
        value={tab}
        items={[
          { value: 'pending', label: '待确认' },
          { value: 'all', label: '全部记录' },
        ]}
        onChange={setTab}
      />
      {failures.length > 0 && (
        <div className="b-action-error" role="alert">
          以下操作没能拒绝：
          <ul>
            {failures.map((f) => (
              <li key={f}>{f}</li>
            ))}
          </ul>
        </div>
      )}
      <Loadable
        query={query}
        errorTitle="待确认操作没能加载出来"
        skeleton={
          <div className="b-proposals">
            <Skeleton height={220} radius={24} />
            <Skeleton height={220} radius={24} />
          </div>
        }
        empty={(d) => d.items.length === 0 && <EmptyState icon={<ClipboardCheck className="vc-state__icon" aria-hidden />} title={tab === 'pending' ? '没有需要你确认的操作' : '还没有处理记录'} action={<Link to="/assistant" className="vc-btn vc-btn--secondary">去和助手聊聊</Link>} />}
      >
        {(d) => (
          <div className="b-proposals">
            {d.items.map((p) => (
              <ProposalCard
                key={`${p.id}-${p.version}-${p.status}`}
                client={client}
                proposal={p}
                approveAvailable={status.data?.approvable_proposal_kinds?.includes(p.kind) ?? false}
                onChange={(next) => {
                  queryClient.setQueryData<{ items: Proposal[] }>(['proposals', tab], (prev) => prev && { items: prev.items.map((x) => (x.id === next.id ? next : x)) })
                  changed()
                }}
                onOpen={(link) => router.history.push(link)}
              />
            ))}
          </div>
        )}
      </Loadable>
      <Confirm open={confirm} onOpenChange={setConfirm} title={`拒绝全部 ${pending.length} 项操作？`} consequence="拒绝后助手不会执行这些操作；需要时可以再让助手提出。" confirmLabel="全部拒绝" danger loading={rejecting} onConfirm={() => void rejectAll()} />
    </div>
  )
}
