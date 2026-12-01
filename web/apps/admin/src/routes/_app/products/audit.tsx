import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatCents, relativeTime } from '@cartpilot/api-client'
import { ProductImage, Tag, productImageUrl } from '@cartpilot/ui'
import { App, Button, Drawer, Form, Image, Input, Segmented, Space, Table } from 'antd'
import { useState } from 'react'
import { ActionModal } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { Can } from '../../../lib/access'
import { api, type Paged } from '../../../lib/api'
import { priceRange } from '../../../lib/format'

export const Route = createFileRoute('/_app/products/audit')({ component: AuditPage })

type Kind = 'new' | 'revision'
interface QueueItem {
  spu_id: string
  title: string
  image: string
  shop_id: string
  shop_name: string
  category: string
  min_price_cents?: number
  max_price_cents?: number
  audit_kind: Kind
  updated_at: string
}
interface Content {
  title: string
  brand: string
  category_id: string
  subtitle: string
  description: string
  images: string[]
  attributes: Record<string, string>
  spec_dims: { name: string; values: string[] }[] | null
}
interface Sku {
  id: string
  spec: Record<string, string>
  price_cents: number
  code: string
}
type AuditDetail = Content & {
  spu_id: string
  version: string
  skus: Sku[]
  revision?: Content & { submitted_at_ms: number; sku_specs: Record<string, Sku['spec']> | null }
}
type Target = { id: string; title: string; version: string; revisionTime?: number }
type Decision = { targets: Target[]; decision: 'approve' | 'reject' }
interface AuditResult {
  results: { spu_id: string; ok: boolean; code?: string; message?: string }[]
}

function AuditPage() {
  const { modal } = App.useApp()
  const [filters, setFilters] = useState({ kind: 'all' as Kind | 'all', q: '', page: 1 })
  const [openId, setOpenId] = useState<string>()
  const [selected, setSelected] = useState<Target[]>([])
  const [decision, setDecision] = useState<Decision>()
  const query = useQuery({ queryKey: ['audit-queue', filters], queryFn: () => api<Paged<QueueItem>>('/products/audit-queue', { query: filters }) })

  function report(result: AuditResult) {
    const failed = result.results.filter((r) => !r.ok)
    setSelected((previous) => previous.filter((target) => !result.results.some((r) => r.spu_id === target.id)))
    setOpenId(undefined)
    if (failed.length) {
      modal.info({
        title: `已处理 ${result.results.length - failed.length} 件`,
        content: (
          <>
            {failed.map((f) => <p key={f.spu_id}>{f.spu_id}：{f.message ?? f.code}</p>)}
            <p className="adm-muted">请从队列重新打开未通过审核的资料。</p>
          </>
        ),
      })
    }
  }

  return (
    <>
      <PageHead title="商品审核" description="打开资料核对新商品或修改稿。核对后可逐件处理，也可加入批量审核。" />
      <div className="adm-toolbar">
        <Segmented<Kind | 'all'>
          value={filters.kind}
          onChange={(kind) => setFilters({ ...filters, kind, page: 1 })}
          options={[{ value: 'all', label: '全部' }, { value: 'new', label: '新商品' }, { value: 'revision', label: '修改稿' }]}
        />
        <Input.Search aria-label="搜索待审商品" placeholder="商品名、品牌或编号" allowClear style={{ width: 240 }} onSearch={(q) => setFilters({ ...filters, q, page: 1 })} />
        <div className="adm-toolbar__spacer" />
        <Can perm="product:audit">
          {selected.length > 0 && (
            <Space wrap>
              <Button type="text" onClick={() => setSelected([])}>清空已选 {selected.length} 件</Button>
              <Button onClick={() => setDecision({ targets: selected, decision: 'reject' })}>批量驳回</Button>
              <Button type="primary" onClick={() => setDecision({ targets: selected, decision: 'approve' })}>批量通过</Button>
            </Space>
          )}
        </Can>
      </div>
      <Panel flush>
        <Block query={query} empty={{ when: (d) => d.items.length === 0, title: '没有符合条件的待审商品', body: '商家提交新商品或修改稿后会出现在队列中。' }}>
          {(d) => (
            <Table
              rowKey="spu_id"
              dataSource={d.items}
              pagination={{ current: filters.page, pageSize: d.page_size, total: d.total, onChange: (page) => setFilters({ ...filters, page }), showSizeChanger: false }}
              columns={[
                { title: '商品', render: (_, r) => (
                  <div className="adm-row">
                    <ProductImage image={r.image} alt="" className="adm-thumb" />
                    <div><p className="vc-cell-title">{r.title}</p><p className="vc-cell-sub vc-mono">{r.spu_id}</p></div>
                  </div>
                ) },
                { title: '店铺', render: (_, r) => r.shop_name || r.shop_id },
                { title: '类目', dataIndex: 'category' },
                { title: '价格', render: (_, r) => priceRange(r.min_price_cents, r.max_price_cents) },
                { title: '类型', render: (_, r) => <Tag tone="accent">{r.audit_kind === 'new' ? '新商品' : '修改稿'}</Tag> },
                { title: '更新', render: (_, r) => relativeTime(r.updated_at) },
                { title: '', render: (_, r) => <Button type="link" onClick={() => setOpenId(r.spu_id)}>核对资料</Button> },
              ]}
            />
          )}
        </Block>
      </Panel>
      <Drawer open={openId !== undefined} onClose={() => setOpenId(undefined)} size={720} title="核对商品资料" destroyOnHidden>
        {openId && (
          <AuditDetailView
            id={openId}
            selected={selected}
            onSelect={(target) => {
              setSelected((previous) => [...previous.filter((p) => p.id !== target.id), target])
              setOpenId(undefined)
            }}
            onDecide={(target, decision) => setDecision({ targets: [target], decision })}
          />
        )}
      </Drawer>
      {decision && (
        <ActionModal<{ reason?: string }, AuditResult>
          open
          onClose={() => setDecision(undefined)}
          title={`${decision.decision === 'approve' ? '通过' : '驳回'} ${decision.targets.length} 件商品`}
          danger={decision.decision === 'reject'}
          consequence={decision.decision === 'approve'
            ? '新商品进入商家仓库；修改稿通过后替换当前商品资料。'
            : '新商品退回修改；修改稿驳回后保留当前商品资料。'}
          okText={decision.decision === 'approve' ? '确认通过' : '确认驳回'}
          submit={(v, key) => api<AuditResult>('/products/audit', { method: 'POST', body: {
            spu_ids: decision.targets.map((t) => t.id),
            decision: decision.decision,
            versions: Object.fromEntries(decision.targets.map((t) => [t.id, t.version])),
            revision_submitted_at_ms: Object.fromEntries(decision.targets.flatMap((t) => t.revisionTime === undefined ? [] : [[t.id, t.revisionTime]])),
            ...v,
          }, idempotencyKey: key })}
          successText="已收到审核结果"
          onDone={report}
        >
          <ul className="adm-box">{decision.targets.map((t) => <li key={t.id}>{t.title}</li>)}</ul>
          {decision.decision === 'reject' && (
            <Form.Item name="reason" label="驳回原因" rules={[{ required: true, whitespace: true, message: '请填写驳回原因' }]}>
              <Input.TextArea rows={3} maxLength={200} showCount placeholder="请说明商家需要修改的地方" />
            </Form.Item>
          )}
        </ActionModal>
      )}
    </>
  )
}

function AuditDetailView({ id, selected, onSelect, onDecide }: {
  id: string
  selected: Target[]
  onSelect: (target: Target) => void
  onDecide: (target: Target, decision: Decision['decision']) => void
}) {
  const query = useQuery({ queryKey: ['audit-product', id], queryFn: () => api<AuditDetail>(`/products/${id}/audit`) })
  return (
    <Block query={query}>
      {(item) => {
        const revision = item.revision
        const target: Target = { id, title: revision?.title ?? item.title, version: item.version, revisionTime: revision?.submitted_at_ms }
        const alreadySelected = selected.find((p) => p.id === id)
        const sameVersion = alreadySelected?.version === target.version
        return (
          <>
            <p className="adm-faint vc-mono">商品编号 {item.spu_id}</p>
            {revision && <AuditContent title="待审修改稿" content={revision} skus={item.skus} specs={revision.sku_specs} />}
            <AuditContent title={revision ? '当前商品资料' : '待审新商品'} content={item} skus={item.skus} />
            <Can perm="product:audit">
              <Space className="adm-section" wrap>
                <Button type="primary" onClick={() => onDecide(target, 'approve')}>通过</Button>
                <Button danger onClick={() => onDecide(target, 'reject')}>驳回</Button>
                <Button disabled={sameVersion || (!alreadySelected && selected.length >= 50)} onClick={() => onSelect(target)}>
                  {sameVersion ? '已加入批量' : alreadySelected ? '更新批量中的版本' : '加入批量审核'}
                </Button>
              </Space>
            </Can>
          </>
        )
      }}
    </Block>
  )
}

function AuditContent({ title, content, skus, specs }: { title: string; content: Content; skus: Sku[]; specs?: Record<string, Sku['spec']> | null }) {
  return (
    <section className="adm-section">
      <h3 className="adm-section__title">{title}</h3>
      <dl className="adm-kv">
        <dt>标题</dt><dd>{content.title}</dd>
        <dt>品牌</dt><dd>{content.brand || '—'}</dd>
        <dt>类目编号</dt><dd>{content.category_id}</dd>
        <dt>副标题</dt><dd>{content.subtitle || '—'}</dd>
        <dt>详情</dt><dd style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>{content.description || '—'}</dd>
        <dt>属性</dt><dd>{Object.entries(content.attributes).map(([name, value]) => `${name}：${value}`).join('；') || '—'}</dd>
        <dt>规格维度</dt><dd>{content.spec_dims?.map((d) => `${d.name}：${d.values.join('、')}`).join('；') || '—'}</dd>
      </dl>
      <Image.PreviewGroup>
        <Space wrap>
          {content.images.filter(Boolean).map((image, i) => (
            <Image key={i} width={112} src={productImageUrl(image)} alt={`${title}图片 ${i + 1}`} />
          ))}
        </Space>
      </Image.PreviewGroup>
      <Table
        size="small"
        rowKey="id"
        pagination={false}
        dataSource={skus}
        columns={[
          { title: '规格编号', render: (_, sku) => sku.code || sku.id },
          { title: '规格取值', render: (_, sku) => Object.entries(specs?.[sku.id] ?? sku.spec).map(([name, value]) => `${name}：${value}`).join('；') || '—' },
          { title: '价格', render: (_, sku) => formatCents(sku.price_cents) },
        ]}
      />
    </section>
  )
}
