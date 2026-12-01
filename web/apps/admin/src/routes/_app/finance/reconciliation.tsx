import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatCents, formatTime } from '@cartpilot/api-client'
import { EmptyState } from '@cartpilot/ui'
import { Form, Input, Select, Table } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api } from '../../../lib/api'

export const Route = createFileRoute('/_app/finance/reconciliation')({ component: ReconciliationPage })

const endpoint = '/finance/payment-reconciliation'
const kinds = {
  amount_mismatch: '金额不符',
  channel_txn_mismatch: '通道流水号不符',
  ledger_mismatch: '记账凭证不符',
  channel_only: '仅通道有记录',
  platform_only: '仅平台有记录',
}
type Difference = {
  payment_no: string
  kind: keyof typeof kinds
  platform_amount_cents?: number
  channel_amount_cents?: number
  resolved_by?: string
  resolved_at?: string
  reason?: string
}
type Report = {
  report_id?: string
  business_day: string
  channel: string
  checked_at: string
  platform_count: number
  channel_count: number
  differences: Difference[]
}
type Bill = { business_day: string; rows: string }
const money = (amount?: number) => amount === undefined ? '无记录' : formatCents(amount)

function ReconciliationPage() {
  const channel = 'mockpay_wallet'
  const [day, setDay] = useState<string>()
  const query = useQuery({queryKey:['payment-reconciliation', channel, day], queryFn:()=>api<{dates:string[]; report:Report|null}>(endpoint, {query:{channel,business_day:day}})})
  return <>
    <PageHead title="资金对账" description="核对模拟钱包账单、平台支付流水及记账凭证。" actions={
      <ActionButton<Bill, Report> perm="finance:payment:view" label="核对账单" title="核对支付账单" okText="开始核对"
        consequence="同一营业日的新账单会生成新的核对结果。" onDone={report=>setDay(report.business_day)}
        submit={(values,key)=>api(endpoint,{method:'POST',body:{channel,business_day:values.business_day,rows:JSON.parse(values.rows)},idempotencyKey:key})}>
        <Form.Item name="business_day" label="营业日" rules={[{required:true,message:'请选择已结束的营业日'}]}><Input type="date" /></Form.Item>
        <Form.Item name="rows" label="通道明细 JSON" extra="每行需要支付单号 payment_no、通道流水号 channel_txn_no 和整数分金额 amount_cents。" rules={[
          {required:true,message:'请填入通道明细'},
          {validator:(_,text)=> {try {if (Array.isArray(JSON.parse(text))) return Promise.resolve()} catch {} return Promise.reject(new Error('请填入 JSON 数组'))}},
        ]}><Input.TextArea rows={5} placeholder='[{"payment_no":"...","channel_txn_no":"...","amount_cents":100}]' /></Form.Item>
      </ActionButton>
    } />
    <Block query={query}>{({dates,report})=> <Panel>
      {dates.length>0 && <Select aria-label="对账日期" style={{width:170}} value={day ?? dates[0]} options={dates.map(value=>({value,label:value}))} onChange={setDay} />}
      {!report ? <EmptyState title="还没有这一天的对账记录" body="提交已结束营业日的通道明细后可查看结果。" /> : <>
        <p>{report.business_day} · 平台 {report.platform_count} 笔 · 通道 {report.channel_count} 笔 · 差异 {report.differences.length} 项</p>
        <p className="adm-faint">核对时间 {formatTime(report.checked_at)}</p>
        <Table rowKey={row=>`${row.payment_no}/${row.kind}`} size="small" dataSource={report.differences} pagination={{pageSize:20,hideOnSinglePage:true}} columns={[
          {title:'支付单号',dataIndex:'payment_no'}, {title:'差异',dataIndex:'kind',render:(kind:Difference['kind'])=>kinds[kind]},
          {title:'平台金额',dataIndex:'platform_amount_cents',render:money}, {title:'通道金额',dataIndex:'channel_amount_cents',render:money},
          {title:'处置',render:(_,row:Difference)=>row.resolved_at ? <><p>已核实</p><p>{row.reason}</p><p className="adm-faint">{row.resolved_by} · {formatTime(row.resolved_at)}</p></> : report.report_id ?
            <ActionButton<{reason:string},Report> perm="finance:reconcile:resolve" label="登记核实" title="登记差异核实结果" okText="确认登记"
              reason={{label:'核实依据',required:true}} consequence="保存当前差异的核实依据与操作记录。"
              submit={(values,key)=>api(`${endpoint}/${report.report_id}/resolve`,{method:'POST',body:{...values,channel,business_day:report.business_day,payment_no:row.payment_no,kind:row.kind},idempotencyKey:key})} /> : '历史报告'},
        ]} />
      </>}
    </Panel>}</Block>
  </>
}
