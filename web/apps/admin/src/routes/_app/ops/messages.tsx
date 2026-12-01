import { useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatTime } from '@cartpilot/api-client'
import type { DeadLetter, JobStatus, MqTopic, OutboxStatus } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { Drawer, Segmented, Select, Table } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api, type Paged } from '../../../lib/api'
import { usePermissions } from '../../../lib/access'
import { count, ms } from '../../../lib/format'

export const Route = createFileRoute('/_app/ops/messages')({ component: MessagesPage })

type DeadLetterRow = Omit<DeadLetter, 'payload'> & { reason?: string; handled_by?: string; handled_at?: string }
type DeadLetterStatus = DeadLetter['status'] | 'all'

const DL_STATUS: Record<DeadLetter['status'], { label: string; tone: 'danger' | 'success' | 'neutral' }> = { open: { label: '待处理', tone: 'danger' }, replayed: { label: '已重放', tone: 'success' }, discarded: { label: '已丢弃', tone: 'neutral' } }
type ObservedJob = Omit<JobStatus, 'last_result'> & { last_result: JobStatus['last_result'] | 'unobserved' }
const JOB_RESULT: Record<ObservedJob['last_result'], { label: string; tone: 'success' | 'danger' | 'accent' | 'neutral' }> = { unobserved: { label: '暂无执行记录', tone: 'neutral' }, succeeded: { label: '成功', tone: 'success' }, failed: { label: '失败', tone: 'danger' }, running: { label: '运行中', tone: 'accent' } }

function MessagesPage() {
  const cache = useQueryClient()
  const topics = useQuery({ queryKey: ['mq-topics'], queryFn: () => api<{ items: MqTopic[]; unavailable_services?: string[] }>('/ops/mq/topics'), refetchInterval: 10_000 })
  const outbox = useQuery({ queryKey: ['outbox'], queryFn: () => api<{ items: OutboxStatus[]; unavailable_services?: string[] }>('/ops/outbox'), refetchInterval: 10_000 })
  const jobs = useQuery({ queryKey: ['jobs'], queryFn: () => api<{ items: ObservedJob[]; unavailable_services?: string[] }>('/ops/jobs') })
  const [status, setStatus] = useState<DeadLetterStatus>('open')
  const [topic, setTopic] = useState<string>()
  const [page, setPage] = useState(1)
  const [openId, setOpenId] = useState<string>()
  const letters = useQuery({ queryKey: ['dead-letters', status, topic, page], queryFn: () => api<Paged<DeadLetterRow> & { unavailable_services?: string[] }>('/ops/mq/dead-letters', { query: { status, topic, page } }) })

  return (
    <>
      <PageHead title="消息与任务" description="查看实际订阅、死信、本地消息表与定时任务。重放与丢弃均记入操作审计。" />
      <div className="adm-stack">
        {[...new Set([topics.data, outbox.data, jobs.data, letters.data].flatMap((d) => d?.unavailable_services ?? []))].map((name) => <div role="status" key={name}>{name} 服务暂不可用，当前结果缺少该服务的数据。</div>)}
        <div className="adm-grid adm-grid--main adm-grid--top">
          <Panel flush title="主题与消费组" hint="列出实际启动的消费组及其订阅。未采集的代理端指标显示为未知。">
            <Block query={topics} rows={6}>
              {(d) => (
                <Table
                  rowKey={(r) => `${r.topic}/${r.group}`}
                  dataSource={d.items}
                  pagination={false}
                  size="middle"
                  columns={[
                    { title: '主题', dataIndex: 'topic', render: (v: string) => <span className="vc-mono">{v}</span> },
                    { title: '消费组', dataIndex: 'group', render: (v: string) => <span className="vc-mono adm-muted">{v}</span> },
                    { title: '积压', dataIndex: 'backlog', align: 'right', render: (v: number) => <span className={v > 1000 ? 'adm-num adm-warn' : 'adm-num'}>{v == null ? '未知' : count(v)}</span> },
                    { title: '消费速率', dataIndex: 'tps', align: 'right', render: (v: number) => <span className="adm-num adm-muted">{v == null ? '未知' : count(v) + ' 条/秒'}</span> },
                    {
                      title: '死信',
                      dataIndex: 'dead_letters',
                      align: 'right',
                      render: (v: number, r) =>
                        v > 0 ? (
                          <button type="button" className="adm-link adm-bad" onClick={() => { setTopic(r.topic); setStatus('open'); setPage(1) }}>{v}</button>
                        ) : (
                          <span className="adm-num adm-faint">0</span>
                        ),
                    },
                  ]}
                />
              )}
            </Block>
          </Panel>
          <Panel title="本地消息表" hint="各服务未投递的 outbox 记录；最久等待超过 60 秒说明投递扫描异常。">
            <Block query={outbox} rows={6} height={32}>
              {(d) => (
                <dl className="adm-stat-list">
                  {d.items.map((o) => (
                    <div key={o.service} className="adm-stat">
                      <dt className="vc-mono">{o.service}</dt>
                      <dd>
                        {count(o.pending)} 条 <span className={o.oldest_s > 60 ? 'adm-warn' : 'adm-faint'}>· 最久 {o.oldest_s} 秒</span>
                      </dd>
                    </div>
                  ))}
                </dl>
              )}
            </Block>
          </Panel>
        </div>

        <Panel
          flush
          title="死信"
          hint="超过最大投递次数的消息。重放使用原消费组和消息键。弃置需填写原因。"
          extra={
            <div className="adm-row">
              <Select aria-label="主题" placeholder="全部主题" allowClear value={topic} onChange={(v) => { setTopic(v); setPage(1) }} style={{ width: 180 }} options={[...new Set(topics.data?.items.map((t) => t.topic))].map((t) => ({ value: t, label: t }))} />
              <Segmented<DeadLetterStatus> value={status} onChange={(v) => { setStatus(v); setPage(1) }} options={[{ value: 'open', label: '待处理' }, { value: 'replayed', label: '已重放' }, { value: 'discarded', label: '已丢弃' }, { value: 'all', label: '全部' }]} />
            </div>
          }
        >
          <Block query={letters} rows={4} empty={{ when: (d) => d.items.length === 0, title: status === 'open' ? '没有待处理的死信' : '没有记录', body: undefined }}>
            {(d) => (
              <Table
                rowKey="id"
                dataSource={d.items}
                onRow={(r) => ({ onClick: () => setOpenId(r.id), style: { cursor: 'pointer' } })}
                pagination={{ current: page, pageSize: d.page_size, total: d.total, onChange: setPage, showSizeChanger: false, hideOnSinglePage: true }}
                columns={[
                  { title: '死信', dataIndex: 'id', render: (v: string, r) => <><div className="vc-cell-title vc-mono">{v}</div><div className="vc-cell-sub vc-mono">{r.topic} / {r.group}</div></> },
                  { title: '事件', dataIndex: 'event_type', render: (v: string, r) => <><div className="vc-mono">{v}</div><div className="vc-cell-sub vc-mono">{r.key}</div></> },
                  { title: '最后错误', dataIndex: 'last_error', render: (v: string) => <div className="adm-ellipsis adm-muted" style={{ maxWidth: 360 }} title={v}>{v}</div> },
                  { title: '投递次数', dataIndex: 'attempts', align: 'right', render: (v: number) => <span className="adm-num">{v ?? '未知'}</span> },
                  { title: '死信入库', dataIndex: 'first_failed_at', render: (v: string) => <span className="adm-num adm-muted">{v ? formatTime(v) : '—'}</span> },
                  { title: '状态', dataIndex: 'status', align: 'right', render: (v: DeadLetter['status']) => <Tag tone={DL_STATUS[v].tone}>{DL_STATUS[v].label}</Tag> },
                ]}
              />
            )}
          </Block>
        </Panel>

        <Panel flush title="定时任务" hint="显示各服务当前受访实例自启动后的最近一次执行。">
          <Block query={jobs} rows={6}>
            {(d) => (
              <Table
                rowKey={(r) => `${r.service}/${r.name}`}
                dataSource={d.items}
                pagination={false}
                columns={[
                  { title: '任务', dataIndex: 'name', render: (v: string, r) => <><div className="vc-cell-title">{v}</div><div className="vc-cell-sub vc-mono">{r.service}</div></> },
                  { title: '周期', dataIndex: 'schedule', render: (v: string) => <span className="adm-muted">{v}</span> },
                  { title: '最近执行实例', dataIndex: 'leader', render: (v: string) => <span className="vc-mono adm-muted">{v}</span> },
                  { title: '上次运行', dataIndex: 'last_run_at', render: (v: string) => <span className="adm-num adm-muted">{v ? formatTime(v) : '—'}</span> },
                  { title: '耗时', dataIndex: 'duration_ms', align: 'right', render: (v: number) => <span className="adm-num">{v == null ? '—' : ms(v)}</span> },
                  { title: '结果', dataIndex: 'last_result', align: 'right', render: (v: ObservedJob['last_result']) => <Tag tone={JOB_RESULT[v].tone}>{JOB_RESULT[v].label}</Tag> },
                ]}
              />
            )}
          </Block>
        </Panel>
      </div>
      <Drawer open={!!openId} onClose={() => setOpenId(undefined)} size={560} title="死信详情" destroyOnHidden>
        {openId && <DeadLetterDetail id={openId} onHandled={() => { setOpenId(undefined); void cache.invalidateQueries({ queryKey: ['dead-letters'] }); void cache.invalidateQueries({ queryKey: ['mq-topics'] }) }} />}
      </Drawer>
    </>
  )
}

function DeadLetterDetail({ id, onHandled }: { id: string; onHandled: () => void }) {
  const permissions = usePermissions()
  const query = useQuery({ queryKey: ['dead-letter', id], queryFn: () => api<DeadLetter & { reason?: string; handled_by?: string; handled_at?: string }>(`/ops/mq/dead-letters/${id}`) })
  return (
    <Block query={query} rows={6}>
      {(d) => (
        <>
          <section className="adm-section">
            <dl className="adm-kv">
              <dt>死信编号</dt><dd className="vc-mono">{d.id}</dd>
              <dt>主题 / 消费组</dt><dd className="vc-mono">{d.topic} / {d.group}</dd>
              <dt>事件类型</dt><dd className="vc-mono">{d.event_type}</dd>
              <dt>消息键指纹</dt><dd className="vc-mono">{d.key}</dd>
              <dt>投递次数</dt><dd>{d.attempts ?? '未知'}</dd>
              <dt>死信入库</dt><dd>{formatTime(d.first_failed_at)}</dd>
              <dt>状态</dt><dd><Tag tone={DL_STATUS[d.status].tone}>{DL_STATUS[d.status].label}</Tag></dd>
              {d.handled_by && <><dt>处理人</dt><dd>{d.handled_by} · {formatTime(d.handled_at!)}</dd></>}
              {d.reason && <><dt>处理原因</dt><dd>{d.reason}</dd></>}
            </dl>
          </section>
          <section className="adm-section">
            <h3 className="adm-section__title">最后错误</h3>
            <pre className="adm-code adm-box--danger">{d.last_error}</pre>
          </section>
          <section className="adm-section">
            <h3 className="adm-section__title">消息体摘要</h3>
            <pre className="adm-code">{JSON.stringify(JSON.parse(d.payload), null, 2)}</pre>
          </section>
          {d.status === 'open' && (d.topic !== 'vc_review' || d.group !== 'cg_order' || permissions.includes('review:replay')) && (
            <section className="adm-section adm-row">
              <ActionButton<{ reason?: string }, unknown>
                perm="ops:deadletter:handle"
                label="重放"
                buttonProps={{ type: 'primary' }}
                title={`重放死信 ${d.id}`}
                consequence={<>将调用原消费处理器 <span className="vc-mono">{d.topic} / {d.group}</span>。请先确认导致失败的问题已修复。失败时保留待处理记录。</>}
                reason={{ label: '重放说明', required: d.group === 'cg_order' && d.topic === 'vc_review', placeholder: '说明修复情况' }}
                successText="已重放"
                onDone={onHandled}
                submit={(v, key) => api(`/ops/mq/dead-letters/${d.id}/replay`, { method: 'POST', body: v, idempotencyKey: key })}
              />
              <ActionButton<{ reason: string }, unknown>
                perm="ops:deadletter:handle"
                label="丢弃"
                buttonProps={{ danger: true }}
                danger
                title={`丢弃死信 ${d.id}`}
                consequence="丢弃后该消息不再投递，下游不会收到这条事件。只在已通过其他途径补偿、或事件已无意义时丢弃。"
                reason={{ label: '丢弃原因', required: true, placeholder: '例如：交易已关闭并转退款流程，无需再处理' }}
                okText="确认丢弃"
                successText="已丢弃"
                onDone={onHandled}
                submit={(v, key) => api(`/ops/mq/dead-letters/${d.id}/discard`, { method: 'POST', body: v, idempotencyKey: key })}
              />
            </section>
          )}
        </>
      )}
    </Block>
  )
}
