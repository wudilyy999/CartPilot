import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatTime, relativeTime } from '@cartpilot/api-client'
import type { BlocklistEntry, RiskEvent } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { DatePicker, Form, Input, InputNumber, Select, Space, Switch, Table, Tabs } from 'antd'
import type { Dayjs } from 'dayjs'
import { useState } from 'react'
import { ActionButton } from '../../components/ActionModal'
import { Block, PageHead, Panel } from '../../components/Block'
import { api, type Paged } from '../../lib/api'

export const Route = createFileRoute('/_app/risk')({ component: RiskPage })

interface RiskRule {
  key: string
  label: string
  description: string
  enabled: boolean
  threshold: number
  unit: string
  updated_by: string
  updated_at: string
}

const TYPE: Record<RiskEvent['type'], string> = { multi_account: '多账号', coupon_abuse: '刷券', flash_script: '秒杀脚本', payment_anomaly: '支付异常' }
const KIND: Record<BlocklistEntry['kind'], string> = { user: '账号', device: '设备', ip: 'IP' }
const EVENT_STATUS = { open: { label: '待处理', tone: 'accent' }, blocked: { label: '已拉黑', tone: 'danger' }, dismissed: { label: '已忽略', tone: 'neutral' } } as const

type BlockForm = { kind: BlocklistEntry['kind']; value: string; reason: string; expires_at?: Dayjs }

function BlockFields() {
  return (
    <>
      <Space size={12} align="start" style={{ width: '100%' }}>
        <Form.Item name="kind" label="类型" rules={[{ required: true, message: '请选择类型' }]}>
          <Select style={{ width: 120 }} options={Object.entries(KIND).map(([value, label]) => ({ value, label }))} />
        </Form.Item>
        <Form.Item name="value" label="值" rules={[{ required: true, whitespace: true, message: '请输入账号、设备或 IP' }]}>
          <Input style={{ width: 280 }} placeholder="27719 / 设备指纹 / 47.101.3.18" />
        </Form.Item>
      </Space>
      <Form.Item name="expires_at" label="到期时间" extra="不填为永久">
        <DatePicker showTime style={{ width: '100%' }} />
      </Form.Item>
    </>
  )
}

const blockBody = (v: BlockForm, eventId?: string) => ({ kind: v.kind, value: v.value, reason: v.reason, expires_at: v.expires_at?.toDate().toISOString(), event_id: eventId })

function RiskPage() {
  return (
    <>
      <PageHead title="风控" description="展示最近 1,000 条秒杀设备或 IP 多账号命中。黑名单和规则调整在下次申请秒杀资格时生效。" />
      <Tabs
        items={[
          { key: 'events', label: '风险事件', children: <EventsTab /> },
          { key: 'blocklist', label: '黑名单', children: <BlocklistTab /> },
          { key: 'rules', label: '规则', children: <RulesTab /> },
        ]}
      />
    </>
  )
}

function EventsTab() {
  const [type, setType] = useState('')
  const [page, setPage] = useState(1)
  const query = useQuery({ queryKey: ['risk-events', type, page], queryFn: () => api<Paged<RiskEvent & { kind?: BlocklistEntry['kind'] }>>('/risk/events', { query: { type, page } }) })
  return (
    <>
      <div className="adm-toolbar">
        <Select aria-label="类型" style={{ width: 160 }} value={type} onChange={(v) => { setType(v); setPage(1) }} options={[{ value: '', label: '全部类型' }, ...Object.entries(TYPE).map(([value, label]) => ({ value, label }))]} />
      </div>
      <Panel flush>
        <Block query={query} empty={{ when: (d) => d.items.length === 0, title: '没有风险事件', body: '规则命中后事件会出现在这里。' }}>
          {(d) => (
            <Table
              rowKey="id"
              dataSource={d.items}
              pagination={{ current: page, pageSize: d.page_size, total: d.total, onChange: setPage, hideOnSinglePage: true }}
              columns={[
                { title: '分数', dataIndex: 'score', width: 72, render: (v: number) => <span className={v >= 90 ? 'adm-big adm-bad' : v >= 70 ? 'adm-big adm-warn' : 'adm-big'} style={{ fontSize: 18 }}>{v ?? '—'}</span> },
                { title: '事件', render: (_, r) => <><p className="vc-cell-title">{TYPE[r.type]} · <span className="vc-mono">{r.subject}</span></p><p className="vc-cell-sub">{r.detail}</p></> },
                { title: '时间', dataIndex: 'time', width: 120, render: (v: string) => <span className="adm-muted">{relativeTime(v)}</span> },
                { title: '状态', dataIndex: 'status', width: 96, render: (v: RiskEvent['status']) => <Tag tone={EVENT_STATUS[v].tone}>{EVENT_STATUS[v].label}</Tag> },
                {
                  title: '',
                  align: 'right',
                  width: 150,
                  render: (_, r) =>
                    r.status === 'open' && (
                      <Space size={0}>
                        <ActionButton<BlockForm, unknown>
                          perm="risk:blocklist:edit"
                          label="拉黑"
                          buttonProps={{ type: 'link', size: 'small', danger: true }}
                          danger
                          title="加入黑名单"
                          consequence="拉黑后该账号、设备或 IP 的秒杀资格请求会被拒绝，可能影响共用设备或出口 IP 的正常用户。"
                          initialValues={{ kind: r.kind ?? (r.subject.startsWith('设备') ? 'device' : r.subject.startsWith('IP') ? 'ip' : 'user'), value: r.kind ? r.subject : r.subject.replace(/^(设备|IP|用户)\s*/, '') }}
                          reason={{ label: '拉黑原因', required: true }}
                          okText="确认拉黑"
                          submit={(v, key) => api('/risk/blocklist', { method: 'POST', body: blockBody(v, r.id), idempotencyKey: key })}
                          successText="已加入黑名单"
                        >
                          <BlockFields />
                        </ActionButton>
                        <ActionButton
                          perm="risk:blocklist:edit"
                          label="忽略"
                          buttonProps={{ type: 'link', size: 'small' }}
                          title="忽略风险事件"
                          consequence="忽略后事件关闭，不做处置。误报原因会用于调整规则。"
                          reason={{ label: '忽略原因', required: true, placeholder: '例如：公司出口 IP，误报' }}
                          submit={(v: { reason: string }, key) => api(`/risk/events/${r.id}/dismiss`, { method: 'POST', body: v, idempotencyKey: key })}
                          successText="已忽略"
                        />
                      </Space>
                    ),
                },
              ]}
            />
          )}
        </Block>
      </Panel>
    </>
  )
}

function BlocklistTab() {
  const query = useQuery({ queryKey: ['blocklist'], queryFn: () => api<{ items: BlocklistEntry[] }>('/risk/blocklist') })
  return (
    <Panel
      title="生效中的黑名单"
      hint="已过期的条目自动移除"
      flush
      extra={
        <ActionButton<BlockForm, unknown>
          perm="risk:blocklist:edit"
          label="加入黑名单"
          buttonProps={{ type: 'primary' }}
          danger
          title="加入黑名单"
          consequence="拉黑后该账号、设备或 IP 的秒杀资格请求会被拒绝。"
          initialValues={{ kind: 'user' }}
          reason={{ label: '拉黑原因', required: true }}
          okText="确认拉黑"
          submit={(v, key) => api('/risk/blocklist', { method: 'POST', body: blockBody(v), idempotencyKey: key })}
          successText="已加入黑名单"
        >
          <BlockFields />
        </ActionButton>
      }
    >
      <Block query={query} empty={{ when: (d) => d.items.length === 0, title: '黑名单为空' }}>
        {(d) => (
          <Table
            rowKey="id"
            pagination={false}
            dataSource={d.items}
            columns={[
              { title: '类型', dataIndex: 'kind', width: 80, render: (v: BlocklistEntry['kind']) => <Tag>{KIND[v]}</Tag> },
              { title: '值', dataIndex: 'value', render: (v: string) => <span className="vc-mono">{v}</span> },
              { title: '原因', dataIndex: 'reason' },
              { title: '到期', dataIndex: 'expires_at', render: (v?: string) => (v ? <span className="adm-num">{formatTime(v)}</span> : <span className="adm-warn">永久</span>) },
              { title: '操作人', dataIndex: 'created_by' },
              {
                title: '',
                align: 'right',
                render: (_, r) => (
                  <ActionButton
                    perm="risk:blocklist:edit"
                    label="移出"
                    buttonProps={{ type: 'link', size: 'small' }}
                    title={`将 ${r.value} 移出黑名单`}
                    consequence="移出后立即恢复访问。"
                    submit={(_: object, key) => api(`/risk/blocklist/${r.id}`, { method: 'DELETE', idempotencyKey: key })}
                    successText="已移出黑名单"
                  />
                ),
              },
            ]}
          />
        )}
      </Block>
    </Panel>
  )
}

function RulesTab() {
  const query = useQuery({ queryKey: ['risk-rules'], queryFn: () => api<{ items: RiskRule[] }>('/risk/rules') })
  return (
    <Block query={query} rows={4} height={88}>
      {(d) => (
        <div className="adm-stack">
          {d.items.map((r) => (
            <div key={r.key} className="vc-panel adm-switch-row">
              <div className="adm-switch-row__main">
                <p className="vc-cell-title">{r.label} <span className="vc-mono adm-faint">{r.key}</span></p>
                <p className="adm-muted">{r.description}</p>
                <p className="adm-faint">{r.updated_by}{r.updated_at && ' · ' + relativeTime(r.updated_at) + '更新'}</p>
              </div>
              <div className="adm-switch-row__value">
                <span className="adm-big">{r.threshold}</span>
                <span className="adm-faint"> {r.unit}</span>
              </div>
              <Tag tone={r.enabled ? 'success' : 'neutral'}>{r.enabled ? '启用' : '停用'}</Tag>
              <ActionButton<{ enabled: boolean; threshold: number }, unknown>
                perm="risk:rule:edit"
                label="修改"
                title={`修改规则「${r.label}」`}
                consequence="修改即时下发到网关与风控服务。阈值过低会误伤正常用户，过高会放过脚本。"
                initialValues={{ enabled: r.enabled, threshold: r.threshold }}
                okText="保存并下发"
                submit={(v, key) => api(`/risk/rules/${r.key}`, { method: 'PUT', body: v, idempotencyKey: key })}
                successText="规则已下发"
              >
                <Form.Item name="enabled" label="启用" valuePropName="checked"><Switch /></Form.Item>
                <Form.Item name="threshold" label={`阈值（${r.unit}）`} rules={[{ required: true, message: '请输入阈值' }]}><InputNumber min={1} style={{ width: 160 }} /></Form.Item>
              </ActionButton>
            </div>
          ))}
        </div>
      )}
    </Block>
  )
}
