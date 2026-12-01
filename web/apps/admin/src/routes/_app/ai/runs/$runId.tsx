import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { formatTime } from '@cartpilot/api-client'
import type { AgentRunReplay, ProposalStatus } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { Form, Input, Select } from 'antd'
import { ArrowLeft, Bot, Cpu, FileDiff, User, Wrench } from 'lucide-react'
import { ActionButton } from '../../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../../components/Block'
import { api } from '../../../../lib/api'
import { count, ms, RUN_STATUS } from '../../../../lib/format'

export const Route = createFileRoute('/_app/ai/runs/$runId')({ component: RunReplayPage })

interface Candidate {
  run_id: string
  label: string
  note?: string
  suite_id: string
  created_at: string
  created_by: string
}

interface RunDetail extends AgentRunReplay {
  tokens_in?: number
  tokens_out?: number
  model_calls?: { kind: 'model'; model: string; status: string; time: string; tokens_in: number | null; tokens_out: number | null; latency_ms: number | null; cost_micros: number | null }[]
  metering_status: 'available' | 'unavailable'
  candidates: Candidate[]
  suites: { id: string; name: string }[]
  label_options: string[]
}

const PROPOSAL: Record<ProposalStatus, { label: string; tone: 'success' | 'danger' | 'neutral' | 'accent' | 'deal' }> = {
  pending: { label: '待确认', tone: 'deal' },
  executing: { label: '执行中', tone: 'accent' },
  executed: { label: '已执行', tone: 'success' },
  rejected: { label: '已拒绝', tone: 'neutral' },
  expired: { label: '已过期', tone: 'neutral' },
  stale: { label: '已失效', tone: 'neutral' },
  failed: { label: '执行失败', tone: 'danger' },
}

function RunReplayPage() {
  const { runId } = Route.useParams()
  const query = useQuery({ queryKey: ['ai-run', runId], queryFn: () => api<RunDetail>(`/ai/runs/${runId}`) })

  return (
    <>
      <Link to="/ai/runs" className="adm-back"><ArrowLeft aria-hidden /> 运行回放</Link>
      <Block query={query} rows={6} height={72}>
        {(run) => {
          const calls = run.model_calls ?? []
          const total = (key: 'cost_micros' | 'tokens_in' | 'tokens_out') =>
            calls.length && calls.every((c) => c[key] != null) ? count(calls.reduce((sum, c) => sum + c[key]!, 0)) : key !== 'cost_micros' && run[key] != null ? count(run[key]!) : '—'
          const steps = [...run.steps, ...calls].sort((a,b) => Date.parse(a.time)-Date.parse(b.time))
          return (
          <>
            <PageHead
              title={`运行 ${run.id}`}
              description={`${run.actor} · ${formatTime(run.created_at)} · 模型 ${[...new Set(calls.map(c => c.model))].join('、') || run.model || (run.metering_status === 'unavailable' ? '账本暂不可用' : '无调用记录')}`}
              actions={
                <ActionButton<{ labels: string[]; note?: string; suite_id?: string }, unknown>
                  perm="ai:run:label"
                  label="标注问题"
                  buttonProps={{ type: 'primary' }}
                  title="标注问题"
                  consequence="标签用于检索与统计；选择评测集后本次运行会作为候选样本，经评测负责人确认后进入评测集。"
                  initialValues={{ labels: run.labels }}
                  successText="已标注"
                  submit={(v, key) => api(`/ai/runs/${run.id}/label`, { method: 'POST', body: v, idempotencyKey: key })}
                >
                  <Form.Item name="labels" label="问题标签" rules={[{ required: true, message: '请至少选择一个问题标签' }]}>
                    <Select mode="multiple" options={run.label_options.map((l) => ({ value: l, label: l }))} placeholder="选择一个或多个" />
                  </Form.Item>
                  <Form.Item name="suite_id" label="加入评测集（可选）">
                    <Select allowClear options={run.suites.map((s) => ({ value: s.id, label: s.name }))} placeholder="不加入" />
                  </Form.Item>
                  <Form.Item name="note" label="说明">
                    <Input.TextArea rows={3} maxLength={300} showCount placeholder="期望的正确行为，例如“应先试算价格再推荐”" />
                  </Form.Item>
                </ActionButton>
              }
            />
            <div className="adm-grid adm-grid--main adm-grid--top">
              <Panel title="对话与工具调用" hint="按时间顺序回放；工具参数与结果为脱敏后的原文。">
                <ol className="adm-replay">
                  {steps.map((step, i) => {
                    if (step.kind === 'message')
                      return (
                        <li key={i} className={`adm-replay__step adm-replay__step--${step.role}`}>
                          <span className="adm-replay__icon">{step.role === 'user' ? <User aria-hidden /> : <Bot aria-hidden />}</span>
                          <div className="adm-replay__body">
                            <div className="adm-replay__meta">{step.role === 'user' ? '用户' : '助手'} · {formatTime(step.time)}</div>
                            <p className="adm-replay__bubble">{step.content}</p>
                          </div>
                        </li>
                      )
                    if (step.kind === 'model')
                      return (
                        <li key={i} className="adm-replay__step adm-replay__step--model">
                          <span className="adm-replay__icon"><Cpu aria-hidden /></span>
                          <div className="adm-replay__body adm-replay__meta">
                            模型调用 · 输入 {step.tokens_in == null ? '—' : count(step.tokens_in)} / 输出 {step.tokens_out == null ? '—' : count(step.tokens_out)} Token · {step.latency_ms == null ? '—' : ms(step.latency_ms)}
                          </div>
                        </li>
                      )
                    if (step.kind === 'tool')
                      return (
                        <li key={i} className="adm-replay__step">
                          <span className="adm-replay__icon"><Wrench aria-hidden /></span>
                          <div className="adm-replay__body">
                            <div className="adm-replay__head">
                              <span className="vc-mono">{step.tool}</span>
                              <span className="adm-faint">{step.latency_ms == null ? '—' : ms(step.latency_ms)}</span>
                              <Tag tone={step.status === 'succeeded' ? 'success' : 'danger'}>{step.status === 'succeeded' ? '成功' : '失败'}</Tag>
                            </div>
                            <pre className="adm-code">{step.args}</pre>
                            <p className={step.status === 'failed' ? 'adm-replay__result adm-bad' : 'adm-replay__result'}>{step.result}</p>
                          </div>
                        </li>
                      )
                    return (
                      <li key={i} className="adm-replay__step">
                        <span className="adm-replay__icon"><FileDiff aria-hidden /></span>
                        <div className="adm-replay__body">
                          <div className="adm-replay__card">
                            <div>
                              <div className="adm-faint">待确认操作</div>
                              <div className="vc-cell-title">{step.title}</div>
                            </div>
                            <Tag tone={PROPOSAL[step.status].tone}>{PROPOSAL[step.status].label}</Tag>
                          </div>
                        </div>
                      </li>
                    )
                  })}
                </ol>
              </Panel>
              <div className="adm-stack">
                <Panel title="概要">
                  <dl className="adm-stat-list">
                    <div className="adm-stat"><dt>状态</dt><dd><Tag tone={RUN_STATUS[run.status].tone}>{RUN_STATUS[run.status].label}</Tag></dd></div>
                    <div className="adm-stat"><dt>模型成本（微单位）</dt><dd>{total('cost_micros')}</dd></div>
                    <div className="adm-stat"><dt>输入 / 输出 Token</dt><dd>{total('tokens_in')} / {total('tokens_out')}</dd></div>
                    <div className="adm-stat"><dt>总耗时</dt><dd>{run.duration_ms == null ? '—' : ms(run.duration_ms)}</dd></div>
                    <div className="adm-stat"><dt>工具调用</dt><dd>{run.tools} 次</dd></div>
                    <div className="adm-stat"><dt>问题标签</dt><dd>{run.labels.length ? <span className="adm-tags" style={{ justifyContent: 'flex-end' }}>{run.labels.map((l) => <Tag key={l} tone="danger">{l}</Tag>)}</span> : <span className="adm-faint">未标注</span>}</dd></div>
                  </dl>
                </Panel>
                <Panel title="评测候选" hint="由本次运行生成的评测样本。">
                  {run.candidates.length === 0 ? (
                    <p className="adm-faint">尚未加入任何评测集。</p>
                  ) : (
                    <div className="adm-list">
                      {run.candidates.map((c) => (
                        <div key={c.created_at} className="adm-list__item">
                          <div className="adm-list__main">
                            <div className="adm-list__title">{run.suites.find((s) => s.id === c.suite_id)!.name} · {c.label}</div>
                            {c.note && <p className="adm-muted" style={{ fontSize: 13 }}>{c.note}</p>}
                            <div className="adm-list__meta">{c.created_by} · {formatTime(c.created_at)}</div>
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </Panel>
              </div>
            </div>
          </>
        )}}
      </Block>
    </>
  )
}
