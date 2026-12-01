import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatTime, relativeTime } from '@cartpilot/api-client'
import type { Automation } from '@cartpilot/contracts'
import { Button, EmptyState, ProductImage, Skeleton } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { Bot, Sparkles } from 'lucide-react'
import { useState } from 'react'
import { Loadable } from '../components/Loadable'
import { Confirm } from '../components/Modal'
import { ActionError, PageHeader } from '../components/Page'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { useAgentStatus, useAsk } from '../lib/assistant'
import { requireLogin } from '../lib/guard'
import { useUi } from '../lib/ui'

export const Route = createFileRoute('/me/automations')({ beforeLoad: requireLogin, component: Automations })

const STATUS = { active: '运行中', paused: '已暂停', completed: '已完成' }

/** 托管任务（P-B23）：助手替你盯着的事。暂停、恢复、删除，查看触发记录。 */
function Automations() {
  const ask = useAsk()
  const agent = useAgentStatus()
  const query = useQuery({ queryKey: ['automations'], queryFn: () => client.request<{ items: Automation[] }>('/agent/automations') })
  return (
    <div className="b-wrap b-wrap--narrow">
      <PageHeader
        title="我的提醒"
        back={{ to: '/me', label: '我的' }}
        subtitle="助手替你盯着降价、到货和物流，有结果会发站内信。"
        actions={
          agent.data?.available !== false && (
            <button type="button" className="b-chip b-chip--ask" onClick={() => ask('帮我设一个降价提醒')}>
              <Sparkles aria-hidden /> 让助手新建
            </button>
          )
        }
      />
      <Loadable
        query={query}
        errorTitle="提醒没能加载出来"
        skeleton={<Skeleton height={240} radius={24} />}
        empty={(d) => d.items.length === 0 && <EmptyState icon={<Bot className="vc-state__icon" aria-hidden />} title="还没有设置提醒" body="对助手说“降到 500 以下提醒我”或“到货了告诉我”，确认后就会出现在这里。" action={agent.data?.available !== false && <Button onClick={() => ask('帮我设一个降价提醒')}>问问助手</Button>} />}
      >
        {(d) => (
          <ul className="b-automations">
            {d.items.map((a) => (
              <AutomationRow key={a.id} automation={a} />
            ))}
          </ul>
        )}
      </Loadable>
    </div>
  )
}

function AutomationRow({ automation: a }: { automation: Automation }) {
  const toast = useUi((s) => s.toast)
  const [confirm, setConfirm] = useState(false)
  const [open, setOpen] = useState(false)
  const refresh = () => void queryClient.invalidateQueries({ queryKey: ['automations'] })
  const toggle = useAction((status: 'active' | 'paused', key) => client.request<Automation>(`/agent/automations/${a.id}`, { method: 'PATCH', body: { status }, idempotencyKey: key }), {
    onSuccess: refresh,
    onError: (error) => toast(error.message, 'danger'),
  })
  const remove = useAction((_: null, key) => client.request(`/agent/automations/${a.id}`, { method: 'DELETE', idempotencyKey: key }), {
    onSuccess: () => {
      setConfirm(false)
      refresh()
    },
  })
  return (
    <li className="b-card b-automation">
      <div className="b-automation__main">
        {a.target?.image ? <ProductImage image={a.target.image} alt={a.target.label} className="b-automation__media" /> : <span className="b-automation__media b-automation__icon"><Bot aria-hidden /></span>}
        <div className="b-automation__body">
          {a.target && <p className="b-eyebrow">{a.target.label}</p>}
          <strong>{a.title}</strong>
          <span className="b-muted b-small">{a.rule_label}</span>
          <span className="b-muted b-small vc-num">
            已触发 {a.trigger_count} 次{a.last_triggered_at && ` · 最近 ${relativeTime(a.last_triggered_at)}`}
          </span>
        </div>
        <span className={clsx('b-status', a.status === 'active' && 'is-success', a.status !== 'active' && 'is-muted')}>
          <span className="b-dot" />
          {STATUS[a.status]}
        </span>
      </div>
      <div className="b-automation__foot">
        {a.history.length > 0 && (
          <button type="button" className="vc-link b-small" aria-expanded={open} onClick={() => setOpen(!open)}>
            {open ? '收起触发记录' : `触发记录（${a.history.length}）`}
          </button>
        )}
        <div className="b-actions">
          {a.status !== 'completed' && (
            <Button variant="secondary" size="sm" loading={toggle.isPending} onClick={() => toggle.mutate(a.status === 'active' ? 'paused' : 'active')}>
              {a.status === 'active' ? '暂停' : '恢复'}
            </Button>
          )}
          <Button variant="ghost" size="sm" onClick={() => setConfirm(true)}>
            删除
          </Button>
        </div>
      </div>
      {open && (
        <ol className="b-track b-automation__history">
          {a.history.map((h, i) => (
            <li key={`${h.time}-${i}`}>
              <span>{h.result}</span>
              <span className="b-muted b-small vc-num">{formatTime(h.time)}</span>
            </li>
          ))}
        </ol>
      )}
      <Confirm open={confirm} onOpenChange={setConfirm} title={`删除「${a.title}」？`} consequence="删除后助手不再替你盯着这件事，触发记录也会一起删除。" confirmLabel="删除" danger loading={remove.isPending} onConfirm={() => remove.mutate(null)}>
        <ActionError error={remove.error} />
      </Confirm>
    </li>
  )
}
