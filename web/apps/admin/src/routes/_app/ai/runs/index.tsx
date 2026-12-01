import { useQuery } from '@tanstack/react-query'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { formatTime } from '@cartpilot/api-client'
import type { AgentRunRow, RunStatus } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { Button, DatePicker, Form, Input, Select, Table } from 'antd'
import type { Dayjs } from 'dayjs'
import { useState } from 'react'
import { Block, PageHead, Panel } from '../../../../components/Block'
import { api, type Paged } from '../../../../lib/api'
import { count, ms, RUN_STATUS } from '../../../../lib/format'

export const Route = createFileRoute('/_app/ai/runs/')({ component: RunsPage })

interface Filters {
  actor?: string
  status?: RunStatus
  tool?: string
  label?: string
  from?: Dayjs
}

const ROLE: Record<AgentRunRow['role'], string> = { buyer: '买家', merchant: '商家', platform: '平台' }
const TRIGGER: Record<AgentRunRow['trigger'], string> = { user: '对话', automation: '自动提醒', platform: '平台任务' }

function RunsPage() {
  const navigate = useNavigate()
  const [filters, setFilters] = useState<Filters>({})
  const [page, setPage] = useState(1)
  const query = useQuery({
    queryKey: ['ai-runs', filters, page],
    queryFn: () =>
      api<Paged<AgentRunRow> & { labels: string[]; tools: string[] }>('/ai/runs', {
        query: { actor: filters.actor, status: filters.status, tool: filters.tool, label: filters.label, from: filters.from?.startOf('day').toISOString(), page },
      }),
  })

  return (
    <>
      <PageHead title="运行回放" description="按用户、状态、工具与问题标签检索智能体运行，查看脱敏消息、工具调用与待确认操作。" />
      <Form<Filters> layout="inline" className="adm-toolbar" onFinish={(v) => { setFilters(v); setPage(1) }}>
        <Form.Item name="actor"><Input aria-label="用户编号或运行号" placeholder="用户编号或运行号" allowClear style={{ width: 200 }} /></Form.Item>
        <Form.Item name="status"><Select aria-label="状态" placeholder="全部状态" allowClear style={{ width: 130 }} options={Object.entries(RUN_STATUS).map(([value, s]) => ({ value, label: s.label }))} /></Form.Item>
        <Form.Item name="tool"><Select aria-label="调用过的工具" placeholder="调用过的工具" allowClear style={{ width: 210 }} options={query.data?.tools.map((t) => ({ value: t, label: t }))} /></Form.Item>
        <Form.Item name="label"><Select aria-label="问题标签" placeholder="问题标签" allowClear style={{ width: 150 }} options={query.data?.labels.map((t) => ({ value: t, label: t }))} /></Form.Item>
        <Form.Item name="from"><DatePicker aria-label="起始日期" placeholder="起始日期" /></Form.Item>
        <Button type="primary" htmlType="submit">检索</Button>
      </Form>
      <Panel flush>
        <Block query={query} rows={8} empty={{ when: (d) => d.items.length === 0, title: '没有符合条件的运行', body: '放宽筛选条件或调整起始日期。' }}>
          {(d) => (
            <Table
              rowKey="id"
              dataSource={d.items}
              onRow={(r) => ({ onClick: () => void navigate({ to: '/ai/runs/$runId', params: { runId: r.id } }), style: { cursor: 'pointer' } })}
              pagination={{ current: page, pageSize: d.page_size, total: d.total, onChange: setPage, showSizeChanger: false, showTotal: (t) => `共 ${t} 次运行` }}
              columns={[
                {
                  title: '首条消息',
                  dataIndex: 'first_message',
                  render: (v: string, r) => (
                    <div style={{ maxWidth: 440 }}>
                      <div className="vc-cell-title adm-ellipsis">{v}</div>
                      <div className="vc-cell-sub"><span className="vc-mono">{r.id}</span> · {ROLE[r.role]} {r.actor} · {TRIGGER[r.trigger]}</div>
                    </div>
                  ),
                },
                { title: '标签', dataIndex: 'labels', render: (v: string[]) => (v.length ? <div className="adm-tags">{v.map((l) => <Tag key={l} tone="danger">{l}</Tag>)}</div> : <span className="adm-faint">—</span>) },
                { title: '工具', dataIndex: 'tools', align: 'right', render: (v: number) => <span className="adm-num">{v}</span> },
                { title: 'Token', dataIndex: 'tokens', align: 'right', render: (v: number) => <span className="adm-num">{v == null ? '—' : count(v)}</span> },
                { title: '耗时', dataIndex: 'duration_ms', align: 'right', render: (v: number) => <span className="adm-num">{v == null ? '—' : ms(v)}</span> },
                { title: '时间', dataIndex: 'created_at', render: (v: string) => <span className="adm-num adm-muted">{formatTime(v)}</span> },
                { title: '状态', dataIndex: 'status', align: 'right', render: (v: RunStatus) => <Tag tone={RUN_STATUS[v].tone}>{RUN_STATUS[v].label}</Tag> },
              ]}
            />
          )}
        </Block>
      </Panel>
    </>
  )
}
