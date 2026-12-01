import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatCents, formatTime } from '@cartpilot/api-client'
import { Tag } from '@cartpilot/ui'
import { Button, Drawer, Form, Input, Table } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api, type Paged } from '../../../lib/api'

export const Route = createFileRoute('/_app/finance/settlements')({ component: SettlementsPage })

interface Cycle {
  id: string
  shop_id: string
  period: string
  order_count: number
  net_cents: number
  created_at: string
  status: 'pending_review' | 'settled' | 'rejected'
  reason?: string
}
interface Line {
  order_no: string
  pay_cents: number
  refund_cents: number
  commission_cents: number
  subsidy_cents: number
  settle_cents: number
}
const endpoint = '/finance/settlement-cycles'
const permission = 'finance:settlement:review'
const states = {pending_review: '待审核', settled: '已结算', rejected: '已驳回'}

function SettlementsPage() {
  const [page, setPage] = useState(1)
  const [open, setOpen] = useState<Cycle>()
  const query = useQuery({queryKey:['settlements', page], queryFn:() => api<Paged<Cycle>>(endpoint, {query:{page}})})
  return <>
    <PageHead title="结算" description="按店铺汇总已完成订单。审核通过后，结算净额转入店铺可提现余额。" actions={
      <ActionButton<{shop_id: string}, Cycle> perm={permission} label="生成结算批次" title="生成结算批次" okText="生成批次"
        consequence="已纳入批次和售后处理中的订单会跳过。" submit={(values,key) => api(endpoint,{method:'POST',body:values,idempotencyKey:key})}
        onDone={setOpen} successText="已生成结算批次">
        <Form.Item name="shop_id" label="店铺 ID" rules={[{required:true,whitespace:true,message:'请填写店铺 ID'}]}><Input /></Form.Item>
      </ActionButton>
    } />
    <Panel flush><Block query={query} empty={{when:d => d.items.length === 0, title:'还没有结算批次', body:'有已完成订单时，可按店铺生成批次。'}}>{d =>
      <Table rowKey="id" dataSource={d.items} pagination={{current:page,pageSize:d.page_size,total:d.total,onChange:setPage,hideOnSinglePage:true}} columns={[
        {title:'批次',dataIndex:'id',render:(_,row:Cycle)=><Button type="link" onClick={()=>setOpen(row)}>{row.id}</Button>},
        {title:'店铺',dataIndex:'shop_id'}, {title:'结算范围',dataIndex:'period'}, {title:'订单数',dataIndex:'order_count'},
        {title:'应结净额',dataIndex:'net_cents',render:(cents:number)=>formatCents(cents)},
        {title:'生成时间',dataIndex:'created_at',render:(time:string)=>formatTime(time)},
        {title:'状态',dataIndex:'status',render:(state:Cycle['status'])=>states[state]},
      ]} />
    }</Block></Panel>
    <Drawer open={!!open} onClose={()=>setOpen(undefined)} title="结算批次" width={760} destroyOnHidden>
      {open && <BatchDetail key={open.id} cycle={open} />}
    </Drawer>
  </>
}

function BatchDetail({cycle}:{cycle:Cycle}) {
  const [cursors,setCursors]=useState([''])
  const cursor=cursors.at(-1)!
  const path=`${endpoint}/${cycle.id}`
  const query=useQuery({queryKey:['settlement',cycle.shop_id,cycle.id,cursor],queryFn:()=>api<Cycle & {lines:Line[];next_cursor:string|null}>(path,{query:{shop_id:cycle.shop_id,after_order_no:cursor}})})
  return <Block query={query}>{d=><>
    <p className="vc-mono">{d.id}</p><p className="adm-big">{formatCents(d.net_cents)}</p>
    <p>{d.shop_id} · {d.period} · {d.order_count} 笔订单</p>
    {d.status==='pending_review' ? <div className="adm-row">
      <ActionButton perm={permission} label="审核通过" title="审核结算批次" okText="确认结算" danger
        consequence={`通过后，${formatCents(d.net_cents)} 将转入店铺可提现余额。`}
        submit={(_:object,key)=>api(`${path}/decision`,{method:'POST',body:{shop_id:d.shop_id,decision:'approve'},idempotencyKey:key})} successText="批次已结算" />
      <ActionButton<{reason:string},Cycle> perm={permission} label="驳回" title="驳回结算批次" reason={{label:'驳回原因',required:true}} okText="确认驳回"
        submit={(values,key)=>api(`${path}/decision`,{method:'POST',body:{...values,shop_id:d.shop_id,decision:'reject'},idempotencyKey:key})} successText="批次已驳回" />
    </div> : <Tag tone={d.status==='settled'?'success':'danger'}>{states[d.status]}</Tag>}
    {d.reason && <p>{d.reason}</p>}
    <Table rowKey="order_no" size="small" pagination={false} dataSource={d.lines} columns={[
      {title:'订单号',dataIndex:'order_no'}, {title:'实付',dataIndex:'pay_cents',render:(v:number)=>formatCents(v)},
      {title:'退款',dataIndex:'refund_cents',render:(v:number)=>formatCents(v)}, {title:'佣金',dataIndex:'commission_cents',render:(v:number)=>formatCents(v)},
      {title:'平台补贴',dataIndex:'subsidy_cents',render:(v:number)=>formatCents(v)}, {title:'应结净额',dataIndex:'settle_cents',render:(v:number)=>formatCents(v)},
    ]} />
    <div className="adm-row">
      {cursors.length>1 && <Button onClick={()=>setCursors(cursors.slice(0,-1))}>上一页</Button>}
      {d.next_cursor && <Button onClick={()=>setCursors([...cursors,d.next_cursor!])}>下一页</Button>}
    </div>
  </>}</Block>
}
