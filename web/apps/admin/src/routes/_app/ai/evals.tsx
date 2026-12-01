import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { formatTime } from '@cartpilot/api-client'
import type { EvalRunReport, EvalRunSummary, EvalSuite } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { Button, Form, Input, Radio, Select, Table } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api } from '../../../lib/api'
import { ms, percent } from '../../../lib/format'

export const Route = createFileRoute('/_app/ai/evals')({ component: EvalsPage })

interface Candidate {
  id: string
  run_id: string
  label: string
  note?: string
  suite_id: string
  created_at: string
  created_by: string
}

const ROLE: Record<EvalSuite['role'], string> = { buyer: '买家', merchant: '商家', platform: '平台' }

function EvalsPage() {
  const suites = useQuery({ queryKey: ['eval-suites'], queryFn: () => api<{ items: EvalSuite[]; models: string[]; routes_unavailable?: boolean; candidates: Candidate[] }>('/ai/eval-suites') })
  const runs = useQuery({
    queryKey: ['eval-runs'],
    queryFn: () => api<{ items: EvalRunSummary[] }>('/ai/eval-runs'),
    refetchInterval: (q) => (q.state.data?.items.some((r) => r.status === 'running') ? 2000 : false),
  })
  const [suiteId, setSuiteId] = useState<string>()
  const [reportId, setReportId] = useState<string>()
  const report = useQuery({ queryKey: ['eval-report', reportId], queryFn: () => api<EvalRunReport>(`/ai/eval-runs/${reportId}`), enabled: !!reportId, refetchInterval: (q) => q.state.data?.status === 'running' ? 3000 : false })
  const [compare, setCompare] = useState<string[]>([])
  const suiteName = (id: string) => suites.data?.items.find((s) => s.id === id)?.name ?? id

  return (
    <>
      <PageHead
        title="评测"
        description="使用已确认的合成用例调用所选模型路由，按回答与预期是否一致计算成功率。"
        actions={
          suites.data && (
            <>
              <ActionButton<{ name: string; role: EvalSuite['role'] }, unknown>
                perm="ai:eval:run"
                label="新建评测集"
                title="新建评测集"
                successText="评测集已创建"
                initialValues={{ role: 'buyer' }}
                submit={(v, key) => api('/ai/eval-suites', { method: 'POST', body: v, idempotencyKey: key })}
              >
                <Form.Item name="name" label="名称" rules={[{ required: true, whitespace: true, message: '请填写评测集名称' }]}><Input maxLength={40} placeholder="例如：大促价格试算" /></Form.Item>
                <Form.Item name="role" label="适用角色"><Radio.Group options={Object.entries(ROLE).map(([value, label]) => ({ value, label }))} /></Form.Item>
              </ActionButton>
              <ActionButton<{ suite_id: string; model: string }, EvalRunSummary>
                perm="ai:eval:run"
                label={suites.data.routes_unavailable ? '模型路由暂不可用' : '发起评测'}
                buttonProps={{ type: 'primary', disabled: !suites.data.models.length }}
                title="发起评测"
                consequence="评测仅发送已确认的合成输入，按评测集规模消耗模型配额；同一评测集同时只能有一个评测在运行。"
                successText="评测已开始，完成后自动刷新"
                submit={(v, key) => api('/ai/eval-runs', { method: 'POST', body: v, idempotencyKey: key })}
              >
                <Form.Item name="suite_id" label="评测集" rules={[{ required: true, message: '请选择评测集' }]}>
                  <Select options={suites.data.items.map((s) => ({ value: s.id, label: `${s.name}（${s.case_count} 例）` }))} />
                </Form.Item>
                <Form.Item name="model" label="模型路由" rules={[{ required: true, message: '请选择模型' }]}>
                  <Select showSearch options={suites.data.models.map((m) => ({ value: m, label: m }))} />
                </Form.Item>
              </ActionButton>
            </>
          )
        }
      />
      <div className="adm-stack">
        {reportId && <Panel title={`评测报告 ${reportId}`}><Block query={report} rows={2}>{d => <Table pagination={false} rowKey="id" dataSource={d.cases} columns={[
          { title: '用例', dataIndex: 'title' },
          { title: '实际模型', render: (_, c) => d.model_calls?.find(m => m.case_id === c.id)?.model ?? '—' },
          { title: '成本（微单位）', render: (_, c) => d.model_calls?.find(m => m.case_id === c.id)?.cost_micros ?? '—' },
          { title: '结果', render: (_, c) => c.passed === true ? '通过' : c.passed === false ? '未通过' : c.failure || '等待结果' },
          { title: '耗时', dataIndex: 'duration_ms', render: v => v == null ? '—' : ms(v) },
        ]} />}</Block></Panel>}
        <Block query={suites} rows={1} height={120}>
          {(d) => (
            <div className="adm-suites">
              {d.items.map((s) => (
                <button key={s.id} type="button" className="adm-suite" data-active={suiteId === s.id || undefined} onClick={() => setSuiteId(suiteId === s.id ? undefined : s.id)}>
                  <span className="adm-suite__head">
                    <span className="vc-cell-title">{s.name}</span>
                    <Tag>{ROLE[s.role]}</Tag>
                  </span>
                  <span className="adm-faint">{s.case_count} 个用例{d.candidates.some((c) => c.suite_id === s.id) && ` · ${d.candidates.filter((c) => c.suite_id === s.id).length} 个候选待确认`}</span>
                  {s.last_run ? (
                    <span className="adm-suite__metric">
                      <span className="adm-big">{s.last_run.status === 'running' ? '运行中' : s.last_run.success_rate == null ? '—' : percent(s.last_run.success_rate)}</span>
                      <span className="adm-faint">{s.last_run.model}</span>
                    </span>
                  ) : (
                    <span className="adm-suite__metric adm-faint">尚未评测</span>
                  )}
                </button>
              ))}
            </div>
          )}
        </Block>
        <Panel
          flush
          title={suiteId ? `评测记录 · ${suiteName(suiteId)}` : '评测记录'}
          hint="勾选两次运行进行对比，建议对比同一评测集。"
          extra={compare.length > 0 && <Button onClick={() => setCompare([])}>清除选择</Button>}
        >
          <Block query={runs} rows={5} empty={{ when: (d) => d.items.length === 0, title: '还没有评测记录' }}>
            {(d) => (
              <Table
                rowKey="id"
                dataSource={d.items.filter((r) => !suiteId || r.suite_id === suiteId)}
                pagination={false}
                rowSelection={{
                  selectedRowKeys: compare,
                  hideSelectAll: true,
                  onChange: (keys) => setCompare((keys as string[]).slice(-2)),
                  getCheckboxProps: (r) => ({ disabled: r.status === 'running' }),
                }}
                columns={[
                  { title: '评测', dataIndex: 'id', render: (v: string, r) => <><Button type="link" onClick={() => setReportId(r.id)}>{v}</Button><div className="vc-cell-sub">{suiteName(r.suite_id)}</div></> },
                  { title: '模型路由', dataIndex: 'model', render: (v: string) => <span className="vc-mono">{v}</span> },
                  { title: '成功率', dataIndex: 'success_rate', align: 'right', render: (v: number, r) => (r.status === 'running' || v == null ? '—' : <span className="adm-num">{percent(v)}</span>) },
                  { title: 'P95 延迟', dataIndex: 'p95_ms', align: 'right', render: (v: number, r) => (r.status === 'running' || v == null ? '—' : <span className="adm-num">{ms(v)}</span>) },
                  { title: '开始时间', dataIndex: 'started_at', render: (v: string) => <span className="adm-num adm-muted">{formatTime(v)}</span> },
                  { title: '状态', dataIndex: 'status', align: 'right', render: (v: EvalRunSummary['status']) => (v === 'running' ? <Tag tone="accent">运行中</Tag> : <Tag tone="success">已完成</Tag>) },
                ]}
              />
            )}
          </Block>
        </Panel>
        {compare.length === 2 && <Compare ids={compare} suiteName={suiteName} />}
        <Block query={suites} rows={2}>
          {(d) =>
            d.candidates.length > 0 && (
              <Panel title="评测候选" hint="来自运行回放的标注，确认后进入对应评测集。">
                <div className="adm-list">
                  {d.candidates.map((c) => (
                    <div key={c.id} className="adm-list__item">
                      <div className="adm-list__main">
                        <div className="adm-list__title">
                          <Link to="/ai/runs/$runId" params={{ runId: c.run_id }} className="vc-mono">{c.run_id}</Link> · {c.label}
                        </div>
                        {c.note && <p className="adm-muted" style={{ fontSize: 13 }}>{c.note}</p>}
                        <div className="adm-list__meta">{suiteName(c.suite_id)} · {c.created_by} · {formatTime(c.created_at)}</div>
                        <ActionButton<{ prompt: string; expected: string }, unknown> perm="ai:eval:run" label="确认用例" title="确认合成评测用例" successText="已加入评测集"
                          submit={(v, key) => api(`/ai/eval-cases/${c.id}/approve`, { method: 'POST', body: v, idempotencyKey: key })}>
                          <Form.Item name="prompt" label="合成输入（勿填写用户原文或个人资料）" rules={[{ required: true, whitespace: true }]}><Input.TextArea maxLength={1000} /></Form.Item>
                          <Form.Item name="expected" label="预期回答（全文匹配）" rules={[{ required: true, whitespace: true }]}><Input.TextArea maxLength={300} /></Form.Item>
                        </ActionButton>
                      </div>
                    </div>
                  ))}
                </div>
              </Panel>
            )
          }
        </Block>
      </div>
    </>
  )
}

function Compare({ ids, suiteName }: { ids: string[]; suiteName: (id: string) => string }) {
  const reports = useQuery({ queryKey: ['eval-compare', ...ids], queryFn: () => Promise.all(ids.map((id) => api<EvalRunReport>(`/ai/eval-runs/${id}`))) })
  return (
    <Panel title="报告对比" hint={`${ids[0]} 与 ${ids[1]}`}>
      <Block query={reports} rows={4}>
        {([a, b]) => {
          const common = a.cases.filter(c => c.passed != null && b.cases.some(x => x.id === c.id && x.passed != null))
          const diff = common.filter(c => b.cases.find(x => x.id === c.id)!.passed !== c.passed)
          const metrics: [string, (r: EvalRunReport) => number | null, (n: number) => string, boolean][] = [
            ['成功率', r => r.success_rate, percent, true],
            ['P95 延迟', r => r.p95_ms, ms, false],
            ['平均成本（微单位）', r => {
              const costs = r.cases.map(c => r.model_calls?.find(m => m.case_id === c.id)?.cost_micros)
              return costs.length && costs.every(n => n != null) ? costs.reduce<number>((sum,n) => sum + n!, 0) / costs.length : null
            }, n => n.toLocaleString('zh-CN', { maximumFractionDigits: 2 }), false],
          ]
          return (
            <div className="adm-stack">
              {a.suite_id !== b.suite_id && <p className="adm-warn" style={{ fontSize: 13 }}>两次评测来自不同评测集（{suiteName(a.suite_id)} / {suiteName(b.suite_id)}），指标不可直接比较。</p>}
              <div className="adm-compare">
                <div className="adm-compare__row adm-compare__row--head">
                  <span />
                  {[a, b].map((r) => (
                    <span key={r.id}><span className="vc-mono">{r.id}</span><span className="adm-faint"> · {r.model}</span></span>
                  ))}
                </div>
                {metrics.map(([label, value, show, higherBetter]) => {
                  const left = value(a), right = value(b)
                  const better = left == null || right == null || left === right ? undefined : (left > right) === higherBetter ? 0 : 1
                  return (
                    <div key={label} className="adm-compare__row">
                      <span className="adm-muted">{label}</span>
                      {[a, b].map((r, i) => <span key={r.id} className={better === i ? 'adm-big adm-ok' : 'adm-big'}>{value(r) == null ? '—' : show(value(r)!)}</span>)}
                    </div>
                  )
                })}
              </div>
              <div>
                <h3 className="adm-section__title">结论不同的用例（{diff.length}）</h3>
                {diff.length === 0 ? (
                  <p className="adm-faint">{common.length ? `两次评测在 ${common.length} 个有明确结果的共同用例上结论一致。` : '没有均已取得明确结果的共同用例。'}</p>
                ) : (
                  <Table
                    rowKey="id"
                    size="small"
                    pagination={diff.length > 10 ? { pageSize: 10, showSizeChanger: false } : false}
                    dataSource={diff}
                    columns={[
                      { title: '用例', dataIndex: 'title', render: (v: string, c) => <><div>{v}</div><div className="vc-cell-sub vc-mono">{c.id}</div></> },
                      ...[a, b].map((r) => ({
                        title: r.id,
                        key: r.id,
                        render: (_: unknown, c: EvalRunReport['cases'][number]) => {
                          const hit = r.cases.find((x) => x.id === c.id)!
                          return hit.passed ? <Tag tone="success">通过</Tag> : <><Tag tone="danger">未通过</Tag>{hit.failure && <div className="vc-cell-sub">{hit.failure}</div>}</>
                        },
                      })),
                    ]}
                  />
                )}
              </div>
            </div>
          )
        }}
      </Block>
    </Panel>
  )
}
