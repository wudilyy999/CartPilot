import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatCents, relativeTime } from '@cartpilot/api-client'
import type { ArbitrationCase } from '@cartpilot/contracts'
import { ProductImage, Tag } from '@cartpilot/ui'
import { Form, InputNumber, Radio, Segmented } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead } from '../../../components/Block'
import { api, type Paged } from '../../../lib/api'

export const Route = createFileRoute('/_app/aftersale/arbitration')({ component: ArbitrationPage })

type Ruling = { decision: 'buyer_full' | 'buyer_partial' | 'merchant'; amount?: number; reason: string }

function ArbitrationPage() {
  const [status, setStatus] = useState<'pending' | 'ruled' | 'all'>('pending')
  const query = useQuery({ queryKey: ['arbitrations', status], queryFn: () => api<Paged<ArbitrationCase>>('/aftersale/arbitrations', { query: { status, page_size: 50 } }) })

  return (
    <>
      <PageHead title="售后仲裁" description="处理买家申请平台介入的售后单。支持买家时会提交原路退款，可在售后记录核对到账状态。" />
      <div className="adm-toolbar">
        <Segmented value={status} onChange={setStatus} options={[{ value: 'pending', label: '待裁决' }, { value: 'ruled', label: '已裁决' }, { value: 'all', label: '全部' }]} />
      </div>
      <Block query={query} rows={3} height={220} empty={{ when: (d) => d.items.length === 0, title: status === 'pending' ? '没有待裁决的介入单' : '没有记录', body: '买家或商家申请平台介入后会出现在这里。' }}>
        {(d) => (
          <div className="adm-stack">
            {d.items.map((c) => (
              <article key={c.as_no} className="vc-panel">
                <div className="adm-row" style={{ alignItems: 'flex-start', gap: 20 }}>
                  <ProductImage image={c.image} alt={c.item_title} className="adm-thumb adm-thumb--lg" />
                  <div style={{ flex: 1 }}>
                    <div className="adm-row" style={{ justifyContent: 'space-between' }}>
                      <div>
                        <p className="vc-cell-title">{c.item_title}</p>
                        <p className="vc-cell-sub">
                          <span className="vc-mono">{c.as_no}</span> · 订单 <span className="vc-mono">{c.order_no}</span> · {c.shop_name} · 买家 {c.buyer_masked}
                        </p>
                      </div>
                      <div style={{ textAlign: 'right' }}>
                        <p className="adm-big">{formatCents(c.amount_cents)}</p>
                        <p className="adm-faint">申请金额 · {relativeTime(c.escalated_at)}升级</p>
                      </div>
                    </div>
                    <div className="adm-claims" style={{ marginTop: 16 }}>
                      {(['buyer', 'merchant'] as const).map((party) => (
                        <div key={party} className="adm-claim">
                          <p className="adm-claim__who">{party === 'buyer' ? '买家主张' : '商家主张'}</p>
                          <p>{party === 'buyer' ? c.buyer_claim : c.merchant_claim}</p>
                          <div className="adm-tags" style={{ marginTop: 10 }}>
                            {c.evidence.filter((e) => e.party === party).map((e) => <Tag key={e.label}>{e.label}</Tag>)}
                          </div>
                        </div>
                      ))}
                    </div>
                    <div className="adm-row" style={{ justifyContent: 'flex-end', marginTop: 16 }}>
                      {c.status === 'ruled' ? (
                        <p className="adm-muted">裁决：{c.ruling}</p>
                      ) : (
                        <ActionButton<Ruling, unknown>
                          perm="aftersale:arbitrate"
                          label="裁决"
                          buttonProps={{ type: 'primary' }}
                          danger
                          title={`裁决 ${c.as_no}`}
                          width={520}
                          consequence={<>裁决提交后不可撤销。支持买家时发起原路退款，支持商家时关闭售后。</>}
                          initialValues={{ decision: 'buyer_full' }}
                          reason={{ label: '裁决理由', required: true, placeholder: '依据的证据与规则，双方可见' }}
                          okText="确认裁决"
                          submit={(v, key) => api(`/aftersale/arbitrations/${c.as_no}/ruling`, { method: 'POST', idempotencyKey: key, body: { decision: v.decision, amount_cents: v.decision === 'buyer_partial' ? Math.round(v.amount! * 100) : undefined, reason: v.reason } })}
                          successText="裁决已登记"
                        >
                          <Form.Item name="decision" label="裁决结果">
                            <Radio.Group className="adm-radio-cards">
                              <Radio value="buyer_full"><span className="vc-cell-title">支持买家，全额退款</span><span className="vc-cell-sub">退款 {formatCents(c.amount_cents)}</span></Radio>
                              <Radio value="buyer_partial"><span className="vc-cell-title">支持买家，部分退款</span><span className="vc-cell-sub">金额须小于申请金额</span></Radio>
                              <Radio value="merchant"><span className="vc-cell-title">支持商家</span><span className="vc-cell-sub">售后关闭，不退款</span></Radio>
                            </Radio.Group>
                          </Form.Item>
                          <Form.Item noStyle dependencies={['decision']}>
                            {({ getFieldValue }) =>
                              getFieldValue('decision') === 'buyer_partial' && (
                                <Form.Item name="amount" label="退款金额（元）" rules={[{ required: true, message: '请输入退款金额' }]}>
                                  <InputNumber min={0.01} precision={2} style={{ width: 200 }} />
                                </Form.Item>
                              )
                            }
                          </Form.Item>
                        </ActionButton>
                      )}
                    </div>
                  </div>
                </div>
              </article>
            ))}
          </div>
        )}
      </Block>
    </>
  )
}
