import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatTime } from '@cartpilot/api-client'
import type { AuditLogRow } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { Button, DatePicker, Form, Input, Table } from 'antd'
import type { Dayjs } from 'dayjs'
import { useState } from 'react'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api, type Paged } from '../../../lib/api'

export const Route = createFileRoute('/_app/system/audit')({ component: AuditPage })

interface Filters {
  actor?: string
  action?: string
  range?: [Dayjs, Dayjs]
}

function AuditPage() {
  const [filters, setFilters] = useState<Filters>({})
  const [page, setPage] = useState(1)
  const query = useQuery({
    queryKey: ['audit-logs', filters, page],
    queryFn: () =>
      api<Paged<AuditLogRow>>('/system/audit-logs', {
        query: { actor: filters.actor, action: filters.action, from: filters.range?.[0].startOf('day').toISOString(), to: filters.range?.[1].endOf('day').toISOString(), page },
      }),
  })

  return (
    <>
      <PageHead title="操作审计" description="运营端全部写操作（含失败）按时间倒序记录，只读不可删除。" />
      <Form<Filters> layout="inline" className="adm-toolbar" onFinish={(v) => { setFilters(v); setPage(1) }}>
        <Form.Item name="actor"><Input aria-label="操作人" placeholder="操作人" allowClear style={{ width: 160 }} /></Form.Item>
        <Form.Item name="action"><Input aria-label="关键词" placeholder="权限点、对象或摘要关键词" allowClear style={{ width: 260 }} /></Form.Item>
        <Form.Item name="range"><DatePicker.RangePicker aria-label="时间范围" /></Form.Item>
        <Button type="primary" htmlType="submit">查询</Button>
      </Form>
      <Panel flush>
        <Block query={query} rows={8} empty={{ when: (d) => d.items.length === 0, title: '没有符合条件的操作记录' }}>
          {(d) => (
            <Table
              rowKey="id"
              dataSource={d.items}
              pagination={{ current: page, pageSize: d.page_size, total: d.total, onChange: setPage, showSizeChanger: false, showTotal: (t) => `共 ${t} 条` }}
              columns={[
                { title: '时间', dataIndex: 'time', width: 150, render: (v: string) => <span className="adm-num adm-muted">{formatTime(v)}</span> },
                { title: '操作人', dataIndex: 'actor', width: 110, render: (v: string, r) => <><div>{v}</div><div className="vc-cell-sub vc-mono">{r.ip}</div></> },
                { title: '对象', dataIndex: 'target', width: 200, render: (v: string, r) => <><div className="vc-cell-title">{v}</div><div className="vc-cell-sub vc-mono">{r.permission}</div></> },
                { title: '摘要', dataIndex: 'summary', render: (v: string) => <span className="adm-muted">{v}</span> },
                { title: '结果', dataIndex: 'result', width: 90, align: 'right', render: (v: AuditLogRow['result']) => (v === 'succeeded' ? <Tag tone="success">成功</Tag> : <Tag tone="danger">失败</Tag>) },
              ]}
            />
          )}
        </Block>
      </Panel>
    </>
  )
}
