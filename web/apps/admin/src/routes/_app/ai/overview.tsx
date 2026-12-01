import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatCents } from '@cartpilot/api-client'
import type { AiMetrics, FeatureSwitch, ModelRoute } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { Form, InputNumber, Segmented, Select, Table } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { Chart } from '../../../components/Chart'
import { SwitchList } from '../../../components/SwitchList'
import { api } from '../../../lib/api'
import { count, ms, percent } from '../../../lib/format'

export const Route = createFileRoute('/_app/ai/overview')({ component: AiOverviewPage })

const SCENE: Record<ModelRoute['scene'], string> = { buyer_chat: '买家助手', merchant_chat: '商家助手', product_enrich: '商品智能补全', product_audit: '商品智能预审', embedding: '向量化', summary: '摘要', evaluation: '合成用例评测' }
const BREAKER: Record<ModelRoute['breaker'], { label: string; tone: 'success' | 'danger' | 'deal' }> = { closed: { label: '正常', tone: 'success' }, open: { label: '熔断中', tone: 'danger' }, half_open: { label: '半开试探', tone: 'deal' } }

function AiOverviewPage() {
  const [days, setDays] = useState(7)
  const from = new Date(Date.now() - days * 86400_000).toISOString().slice(0, 10)
  const metrics = useQuery({ queryKey: ['ai-metrics', days], queryFn: () => api<AiMetrics>('/ai/metrics', { query: { from } }) })

  return (
    <>
      <PageHead
        title="智能体运营"
        description="运行量、质量与成本；模型路由、配额与功能开关修改即时下发并记入审计。"
        actions={<Segmented value={days} onChange={setDays} options={[{ value: 1, label: '今日' }, { value: 7, label: '7 天' }, { value: 30, label: '30 天' }]} />}
      />
      <div className="adm-stack">
        <Block query={metrics} rows={3} height={96}>
          {(m) => (
            <div className="adm-stack">
              <div className="vc-kpis adm-kpis--6">
                <div className="vc-kpi"><p className="vc-kpi__label">运行量</p><p className="vc-kpi__value">{count(m.runs)}</p><p className="vc-kpi__delta">自动提醒触发 {count(m.automation_triggers)}</p></div>
                <div className="vc-kpi"><p className="vc-kpi__label">成功率</p><p className="vc-kpi__value">{percent(m.success_rate)}</p><p className="vc-kpi__delta">平均 {ms(m.avg_duration_ms)}</p></div>
                <div className="vc-kpi"><p className="vc-kpi__label">模型成本</p><p className="vc-kpi__value">{m.cost_cents == null ? '待计价' : formatCents(m.cost_cents, { compact: true })}</p><p className="vc-kpi__delta">{count(m.tokens)} Token{m.unmetered_calls ? ` · ${count(m.unmetered_calls)} 次用量待核对` : ''}</p></div>
                <div className="vc-kpi"><p className="vc-kpi__label">异常结束</p><p className="vc-kpi__value">{count(m.degraded_count)}</p><p className="vc-kpi__delta">调用失败或达到迭代上限</p></div>
                <div className="vc-kpi"><p className="vc-kpi__label">操作确认率</p><p className="vc-kpi__value">{percent(m.proposal_approval_rate)}</p><p className="vc-kpi__delta">共 {count(m.proposals_created)} 项待确认操作</p></div>
              </div>
              <div className="adm-grid adm-grid--main adm-grid--top">
                <Panel title="每日运行与成功率">
                  <Chart
                    height={240}
                    option={(p) => ({
                      grid: { left: 8, right: 8, top: 36, bottom: 4, containLabel: true },
                      legend: { top: 0, right: 0, itemWidth: 10, itemHeight: 10, icon: 'roundRect', textStyle: { color: p.text } },
                      xAxis: { type: 'category', data: m.daily.map((x) => x.date.slice(5)), axisLine: { lineStyle: { color: p.line } }, axisTick: { show: false } },
                      yAxis: [
                        { type: 'value', splitLine: { lineStyle: { color: p.line } } },
                        { type: 'value', min: 0, max: 1, splitLine: { show: false }, axisLabel: { formatter: (v: number) => `${Math.round(v * 100)}%` } },
                      ],
                      series: [
                        { name: '运行量', type: 'bar', data: m.daily.map((x) => x.runs), barWidth: '40%', itemStyle: { color: p.muted, borderRadius: [4, 4, 0, 0] } },
                        { name: '成功率', type: 'line', yAxisIndex: 1, smooth: true, data: m.daily.map((x) => x.success_rate), lineStyle: { width: 2, color: p.success }, itemStyle: { color: p.success } },
                      ],
                    })}
                  />
                </Panel>
                <Panel title="工具调用" flush>
                  <Table
                    size="small"
                    rowKey="tool"
                    pagination={false}
                    dataSource={m.by_tool.slice(0, 8)}
                    columns={[
                      { title: '工具', dataIndex: 'tool', render: (v: string) => <span className="vc-mono">{v}</span> },
                      { title: '错误率', dataIndex: 'error_rate', align: 'right', render: (v: number) => <span className={v >= 0.02 ? 'adm-num adm-warn' : 'adm-num'}>{percent(v)}</span> },
                      { title: 'P95', dataIndex: 'p95_ms', align: 'right', render: (v: number) => <span className="adm-num">{ms(v)}</span> },
                    ]}
                  />
                </Panel>
              </div>
            </div>
          )}
        </Block>
        <RoutesPanel />
        <SwitchesPanel />
      </div>
    </>
  )
}

function RoutesPanel() {
  const query = useQuery({ queryKey: ['ai-routes'], queryFn: () => api<{ items: ModelRoute[]; models: string[] }>('/ai/model-routes') })
  return (
    <Panel title="模型路由与配额" hint="主模型超时或熔断时切换到备用模型；超出日配额后该场景降级" flush>
      <Block query={query}>
        {(d) => (
          <Table
            rowKey="scene"
            pagination={false}
            dataSource={d.items}
            columns={[
              { title: '场景', dataIndex: 'scene', render: (v: ModelRoute['scene']) => <><p className="vc-cell-title">{SCENE[v]}</p><p className="vc-cell-sub vc-mono">{v}</p></> },
              { title: '主模型', dataIndex: 'primary', render: (v: string) => <span className="vc-mono">{v}</span> },
              { title: '备用模型', dataIndex: 'fallback', render: (v?: string) => (v ? <span className="vc-mono">{v}</span> : <span className="adm-faint">无</span>) },
              { title: '超时', dataIndex: 'timeout_ms', align: 'right', render: (v: number) => <span className="adm-num">{ms(v)}</span> },
              { title: '日配额（Token）', dataIndex: 'daily_quota_tokens', align: 'right', render: (v: number) => <span className="adm-num">{count(v)}</span> },
              { title: '熔断', dataIndex: 'breaker', render: (v: ModelRoute['breaker']) => <Tag tone={BREAKER[v].tone}>{BREAKER[v].label}</Tag> },
              {
                title: '',
                align: 'right',
                render: (_, r) => (
                  <ActionButton<{ primary: string; fallback?: string; timeout_s: number; daily_quota_tokens: number }, unknown>
                    perm="ai:route:edit"
                    label="修改"
                    buttonProps={{ type: 'link', size: 'small' }}
                    title={`修改「${SCENE[r.scene]}」路由`}
                    consequence="修改即时下发到模型网关，进行中的运行不受影响，新运行按新路由执行。"
                    initialValues={{ primary: r.primary, fallback: r.fallback, timeout_s: r.timeout_ms / 1000, daily_quota_tokens: r.daily_quota_tokens }}
                    okText="保存并下发"
                    submit={(v, key) => api(`/ai/model-routes/${r.scene}`, { method: 'PUT', body: { primary: v.primary, fallback: v.fallback, timeout_ms: Math.round(v.timeout_s * 1000), daily_quota_tokens: v.daily_quota_tokens }, idempotencyKey: key })}
                    successText="路由已下发"
                  >
                    <Form.Item name="primary" label="主模型" rules={[{ required: true, message: '请选择主模型' }]}><Select options={d.models.map((m) => ({ value: m, label: m }))} /></Form.Item>
                    <Form.Item name="fallback" label="备用模型"><Select allowClear placeholder="无" options={d.models.map((m) => ({ value: m, label: m }))} /></Form.Item>
                    <Form.Item name="timeout_s" label="超时（秒）" rules={[{ required: true, message: '请输入超时' }]}><InputNumber min={1} max={120} style={{ width: 160 }} /></Form.Item>
                    <Form.Item name="daily_quota_tokens" label="日配额（Token）" rules={[{ required: true, message: '请输入日配额' }]}><InputNumber min={1} step={100000} style={{ width: 220 }} /></Form.Item>
                  </ActionButton>
                ),
              },
            ]}
          />
        )}
      </Block>
    </Panel>
  )
}

function SwitchesPanel() {
  const query = useQuery({ queryKey: ['ai-switches'], queryFn: () => api<{ items: FeatureSwitch[] }>('/ai/switches') })
  return (
    <Panel title="功能开关" hint="关闭后对应入口隐藏或任务暂停，其他功能不受影响。标记“自动”的开关会被熔断自动切换。">
      <Block query={query} rows={4}>{(d) => <SwitchList items={d.items} path="/ai/switches" perm="ai:switch:edit" />}</Block>
    </Panel>
  )
}
