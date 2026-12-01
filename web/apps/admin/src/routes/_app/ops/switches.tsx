import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { relativeTime } from '@cartpilot/api-client'
import type { FeatureSwitch, RateLimitRule } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { Form, InputNumber, Table } from 'antd'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { SwitchList } from '../../../components/SwitchList'
import { api } from '../../../lib/api'
import { count } from '../../../lib/format'

export const Route = createFileRoute('/_app/ops/switches')({ component: SwitchesPage })

type RateLimitRow = RateLimitRule & { updated_by: string; updated_at: string }

const SCOPE: Record<RateLimitRule['scope'], string> = { gateway: '网关实例', user: '每用户', ip: '每 IP', hotspot: '热点参数' }
const WINDOW: Record<string, string> = { '1s': '秒', '1m': '分钟', '1h': '小时' }

function SwitchesPage() {
  const switches = useQuery({ queryKey: ['ops-switches'], queryFn: () => api<{ items: FeatureSwitch[] }>('/ops/switches') })
  const limits = useQuery({ queryKey: ['rate-limits'], queryFn: () => api<{ items: RateLimitRow[] }>('/ops/rate-limits') })

  return (
    <>
      <PageHead title="开关与降级" description="管理运营订单检索与买家认证接口的 IP 限流。所有修改必填原因并记入操作审计。" />
      <div className="adm-stack">
        <Panel title="降级开关" hint="手动调整在下一次请求生效。">
          <Block query={switches} rows={5} height={56}>
            {(d) => <SwitchList items={d.items} path="/ops/switches" perm="ops:switch:edit" />}
          </Block>
        </Panel>
        <Panel flush title="限流阈值" hint="超出阈值的请求返回 429 并提示稍后重试。调低阈值会立即影响正在进行的流量。">
          <Block query={limits} rows={6}>
            {(d) => (
              <Table
                rowKey="key"
                dataSource={d.items}
                pagination={false}
                columns={[
                  { title: '规则', dataIndex: 'label', render: (v: string, r) => <><div className="vc-cell-title">{v}</div><div className="vc-cell-sub vc-mono">{r.key}</div></> },
                  { title: '维度', dataIndex: 'scope', render: (v: RateLimitRule['scope']) => <Tag>{SCOPE[v]}</Tag> },
                  { title: '阈值', dataIndex: 'limit', align: 'right', render: (v: number, r) => <span className="adm-num"><strong>{count(v)}</strong> <span className="adm-muted">次 / {WINDOW[r.window]}</span></span> },
                  { title: '最近修改', dataIndex: 'updated_at', render: (v: string, r) => <span className="adm-muted">{r.updated_by}{v && ' · ' + relativeTime(v)}</span> },
                  {
                    title: '',
                    key: 'edit',
                    align: 'right',
                    render: (_, r) => (
                      <ActionButton<{ limit: number; reason: string }, unknown>
                        perm="ops:ratelimit:edit"
                        label="调整"
                        buttonProps={{ type: 'link', size: 'small' }}
                        title={`调整限流「${r.label}」`}
                        consequence={<>当前 {count(r.limit)} 次 / {WINDOW[r.window]}（{SCOPE[r.scope]}）。新阈值<strong>即时下发</strong>到全部网关实例；调低会让更多请求被拒绝，调高可能压垮下游。</>}
                        initialValues={{ limit: r.limit }}
                        reason={{ label: '修改原因', required: true, placeholder: '例如：双 11 零点前扩容后放宽' }}
                        okText="确认下发"
                        successText="已下发"
                        submit={(v, key) => api(`/ops/rate-limits/${r.key}`, { method: 'PUT', body: v, idempotencyKey: key })}
                      >
                        <Form.Item name="limit" label={`新阈值（次 / ${WINDOW[r.window]}）`} rules={[{ required: true, message: '请填写阈值' }]}>
                          <InputNumber min={1} max={1_000_000} precision={0} style={{ width: '100%' }} />
                        </Form.Item>
                      </ActionButton>
                    ),
                  },
                ]}
              />
            )}
          </Block>
        </Panel>
      </div>
    </>
  )
}
