import { useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { SavedPreferences, AssistantThread } from '@cartpilot/agent-ui'
import { relativeTime, formatTime } from '@cartpilot/api-client'
import type { AgentStatus, Automation } from '@cartpilot/contracts'
import { App, Button, Drawer, Form, InputNumber, Modal, Radio, Switch, Timeline } from 'antd'
import { clsx } from 'clsx'
import { MessageSquarePlus, Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { Degraded, Empty, PanelSkeleton, QueryBlock, WriteNotice } from '../../components/state'
import { api, client } from '../../lib/api'
import { useWrite } from '../../lib/write'

type ConversationRow = { id: string; title: string; updated_at: string; preview?: string }
type Kind = 'stock_low' | 'bad_review' | 'aftersale_timeout'

const KINDS: { value: Kind; label: string; unit: string; min: number; max: number; initial: number; hint: (v: number) => string }[] = [
  { value: 'stock_low', label: '库存预警', unit: '件', min: 1, max: 9999, initial: 10, hint: (v) => `任一规格可售少于 ${v} 件时提醒` },
  { value: 'bad_review', label: '差评提醒', unit: '星', min: 1, max: 3, initial: 2, hint: (v) => `评分不高于 ${v} 星时提醒，并起草回复供你确认` },
  { value: 'aftersale_timeout', label: '售后即将超时', unit: '小时', min: 1, max: 47, initial: 12, hint: (v) => `距处理截止不足 ${v} 小时时提醒` },
]

export const Route = createFileRoute('/_app/assistant')({
  validateSearch: (s: Record<string, unknown>): { c?: string } => (typeof s.c === 'string' ? { c: s.c } : {}),
  component: AssistantPage,
})

function AssistantPage() {
  const { c } = Route.useSearch()
  const navigate = useNavigate({ from: Route.fullPath })
  const queryClient = useQueryClient()
  const { modal } = App.useApp()
  const status = useQuery({ queryKey: ['agent-status'], queryFn: () => api<AgentStatus>('/agent/status') })
  const conversations = useQuery({ queryKey: ['agent', 'conversations'], queryFn: () => api<{ items: ConversationRow[] }>('/agent/conversations') })
  const [fresh, setFresh] = useState(0)

  return (
    <div className="m-ag-page">
      <aside className="m-ag-side">
        <Button block icon={<MessageSquarePlus size={15} />} onClick={() => { setFresh((n) => n + 1); void navigate({ search: {} }) }}>
          新对话
        </Button>
        <p className="m-ag-side__label">最近对话</p>
        <QueryBlock query={conversations} skeleton={<PanelSkeleton height={200} />}>
          {(data) =>
            data.items.length === 0 ? (
              <p className="m-faint m-ag-side__empty">还没有对话</p>
            ) : (
              <ul className="m-ag-convs">
                {data.items.map((row) => (
                  <li key={row.id}>
                    <button type="button" className={clsx('m-ag-conv', row.id === c && 'is-active')} onClick={() => {
                        setFresh((n) => n + 1)
                        void navigate({ search: { c: row.id } })
                      }}>
                      <span className="m-ag-conv__title">{row.title}</span>
                      <span className="m-ag-conv__time">{relativeTime(row.updated_at)}</span>
                    </button>
                  </li>
                ))}
              </ul>
            )
          }
        </QueryBlock>
        <SavedPreferences client={client} />
      </aside>
      <section className="m-ag-main">
        {status.data && !status.data.available ? (
          <div className="m-ag-degraded">
            <Degraded>经营助手暂时不可用{status.data.reason ? `：${status.data.reason}` : ''}。订单、售后、商品等功能不受影响，可以照常在对应页面处理。</Degraded>
          </div>
        ) : (
          <AssistantThread
            key={fresh}
            variant="page"
            client={client}
            approvableProposalKinds={status.data?.approvable_proposal_kinds ?? []}
            conversationId={c}
            onCreated={(id) => {
              void queryClient.invalidateQueries({ queryKey: ['agent', 'conversations'] })
              void navigate({ search: { c: id }, replace: true })
            }}
            context={{ page: 'other' }}
            suggestions={['今天的经营有什么异常？', '上周退款率为什么升高？', '哪些商品缺少属性？', '有哪些售后快要超时？']}
            greeting={
              <div className="m-ag-hello">
                <h1>经营助手</h1>
                <p>解读经营数据、找出需要处理的订单与售后、批量整理商品。涉及修改的操作都会先请你确认，确认后才执行。</p>
                {status.data && <p className="m-faint">{status.data.model_label}</p>}
              </div>
            }
            onOpenLink={(link) => {
              if (link.startsWith('/')) void navigate({ to: link })
              else window.open(link, '_blank', 'noopener')
            }}
            onProposalChange={(proposal) => {
              if (proposal.status === 'executed') {
                void queryClient.invalidateQueries()
                modal.success({ title: '已执行', content: proposal.result?.message })
              }
            }}
          />
        )}
      </section>
      <Automations />
    </div>
  )
}

function Automations() {
  const queryClient = useQueryClient()
  const { modal, message } = App.useApp()
  const [creating, setCreating] = useState(false)
  const [history, setHistory] = useState<Automation>()
  const list = useQuery({ queryKey: ['agent', 'automations'], queryFn: () => api<{ items: Automation[] }>('/agent/automations') })
  const refresh = () => void queryClient.invalidateQueries({ queryKey: ['agent', 'automations'] })
  const toggle = useWrite((input: { id: string; status: 'active' | 'paused' }, key) => api<Automation>(`/agent/automations/${input.id}`, { method: 'PATCH', body: { status: input.status }, idempotencyKey: key }), refresh)
  const remove = useWrite(
    (id: string, key) => api<null>(`/agent/automations/${id}`, { method: 'DELETE', idempotencyKey: key }),
    () => {
      message.success('已删除')
      refresh()
    },
  )

  return (
    <aside className="m-ag-auto">
      <div className="m-ag-auto__head">
        <div>
          <h2>自动提醒</h2>
          <p>满足条件时在消息中提醒你</p>
        </div>
        <Button size="small" icon={<Plus size={14} />} onClick={() => setCreating(true)}>
          新建
        </Button>
      </div>
      <QueryBlock query={list} skeleton={<PanelSkeleton height={240} />}>
        {(data) =>
          data.items.length === 0 ? (
            <Empty title="还没有自动提醒" body="例如库存低于 10 件时提醒你补货。" />
          ) : (
            <ul className="m-ag-autos">
              {data.items.map((a) => (
                <li key={a.id} className={clsx('m-ag-autoitem', a.status !== 'active' && 'is-off')}>
                  <div className="m-ag-autoitem__head">
                    <span className="m-ag-autoitem__title">{a.title}</span>
                    <Switch
                      size="small"
                      checked={a.status === 'active'}
                      disabled={a.status === 'completed' || toggle.pending}
                      onChange={(on) => void toggle.run({ id: a.id, status: on ? 'active' : 'paused' })}
                      aria-label={a.status === 'active' ? '暂停' : '启用'}
                    />
                  </div>
                  <p className="m-ag-autoitem__rule">{a.rule_label}</p>
                  <div className="m-ag-autoitem__foot">
                    <button type="button" className="m-link-btn m-small" onClick={() => setHistory(a)}>
                      已触发 {a.trigger_count} 次{a.last_triggered_at ? ` · 最近 ${relativeTime(a.last_triggered_at)}` : ''}
                    </button>
                    <button
                      type="button"
                      className="m-icon-btn"
                      aria-label="删除"
                      onClick={() =>
                        modal.confirm({
                          title: `删除提醒「${a.title}」？`,
                          content: '删除后不再检查这个条件，也不会再收到相关提醒；触发记录一并删除，不能恢复。',
                          okText: '删除',
                          okButtonProps: { danger: true },
                          onOk: () => remove.run(a.id),
                        })
                      }
                    >
                      <Trash2 size={14} aria-hidden />
                    </button>
                  </div>
                </li>
              ))}
            </ul>
          )
        }
      </QueryBlock>
      <WriteNotice state={toggle.state} onRetry={toggle.retry} />
      <WriteNotice state={remove.state} onRetry={remove.retry} />
      {creating && <CreateAutomation onClose={() => setCreating(false)} onSaved={refresh} />}
      <Drawer open={Boolean(history)} onClose={() => setHistory(undefined)} title={history?.title} destroyOnHidden>
        {history &&
          (history.history.length === 0 ? (
            <Empty title="还没有触发过" body={history.rule_label} />
          ) : (
            <Timeline items={history.history.map((h) => ({ content: (<><p>{h.result}</p><span className="m-faint vc-num">{formatTime(h.time)}</span></>) }))} />
          ))}
      </Drawer>
    </aside>
  )
}

function CreateAutomation({ onClose, onSaved }: { onClose: () => void; onSaved: () => void }) {
  const [kind, setKind] = useState<Kind>('stock_low')
  const spec = KINDS.find((k) => k.value === kind)!
  const [threshold, setThreshold] = useState<number | null>(spec.initial)
  const create = useWrite(
    (input: { kind: Kind; threshold: number }, key) => api<Automation>('/agent/automations', { method: 'POST', body: input, idempotencyKey: key }),
    () => {
      onSaved()
      onClose()
    },
  )
  return (
    <Modal open title="新建提醒" okText="创建" onCancel={onClose} confirmLoading={create.pending} okButtonProps={{ disabled: threshold === null }} destroyOnHidden onOk={() => void create.run({ kind, threshold: threshold! })}>
      <Form layout="vertical" requiredMark={false} disabled={create.pending}>
        <Form.Item label="类型">
          <Radio.Group
            optionType="button"
            value={kind}
            onChange={(event) => {
              const next = KINDS.find((k) => k.value === event.target.value)!
              setKind(next.value)
              setThreshold(next.initial)
            }}
            options={KINDS.map(({ value, label }) => ({ value, label }))}
          />
        </Form.Item>
        <Form.Item label="条件" extra={threshold !== null && spec.hint(threshold)} style={{ marginBottom: 0 }}>
          <InputNumber min={spec.min} max={spec.max} precision={0} value={threshold} onChange={setThreshold} suffix={spec.unit} style={{ width: 200 }} />
        </Form.Item>
      </Form>
      <WriteNotice state={create.state} onRetry={create.retry} />
    </Modal>
  )
}
