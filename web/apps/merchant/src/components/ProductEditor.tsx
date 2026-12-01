import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { ApiError, formatTime, newIdempotencyKey } from '@cartpilot/api-client'
import type { CategoryAttribute, MerchantProductEdit, ProductDraftSuggestion, ShippingTemplate } from '@cartpilot/contracts'
import { Note, ProductImage, Tag } from '@cartpilot/ui'
import { App, Button, Form, Input, InputNumber, Select, Table, Upload } from 'antd'
import { clsx } from 'clsx'
import { Check, ImagePlus, Plus, Sparkles, Trash2, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useCan } from '../lib/me'
import { api, uploadImage } from '../lib/api'
import { PRODUCT_STATUS } from '../lib/labels'
import { toCents, toYuanInput } from '../lib/money'
import { useWrite } from '../lib/write'
import { WriteNotice, fieldErrors } from './state'

export type ProductEdit = MerchantProductEdit & { reject_reason?: string; pending_review?: { title: string; category_id: string; submitted_at: string } }
type Category = { id: string; name: string; attributes: CategoryAttribute[] }
type Sku = MerchantProductEdit['skus'][number]
type DraftTask = { task_id: string; status: 'running' | 'succeeded' | 'failed'; error?: string; suggestions?: ProductDraftSuggestion[]; model_label?: string }

export const EMPTY_PRODUCT: ProductEdit = {
  version: 0,
  title: '',
  brand: '',
  category_id: '',
  subtitle: '',
  description: '',
  images: [],
  attributes: {},
  spec_dims: [{ name: '颜色', values: [] }],
  skus: [],
  shipping_template_id: '',
  status: 'draft',
}

const specKey = (spec: Record<string, string>, dims: { name: string }[]) => dims.map((d) => spec[d.name] ?? '').join('|')

/** 规格维度变化后重新生成 SKU 组合；已有组合保留价格、库存与编码。 */
function regenerate(dims: MerchantProductEdit['spec_dims'], skus: Sku[]) {
  const usable = dims.filter((d) => d.name && d.values.length > 0)
  if (usable.length === 0) return []
  const combos = usable.reduce<Record<string, string>[]>((acc, dim) => acc.flatMap((spec) => dim.values.map((v) => ({ ...spec, [dim.name]: v }))), [{}])
  return combos.map((spec) => skus.find((s) => specKey(s.spec, usable) === specKey(spec, usable)) ?? { spec, price_cents: 0, stock: 0, code: '' })
}

export function ProductEditor({ initial, onReload }: { initial: ProductEdit; onReload: () => void }) {
  const can = useCan()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const { message } = App.useApp()
  const [draft, setDraft] = useState<ProductEdit>(initial)
  const [dirty, setDirty] = useState(false)
  const [uploading, setUploading] = useState(false)
  const [uploadError, setUploadError] = useState<string>()
  const [fill, setFill] = useState<{ price: number | null; stock: number | null }>({ price: null, stock: null })

  const categories = useQuery({ queryKey: ['categories'], queryFn: () => api<{ items: Category[] }>('/categories'), staleTime: Infinity })
  const templates = useQuery({ queryKey: ['shipping-templates'], queryFn: () => api<{ items: ShippingTemplate[] }>('/shop/shipping-templates') })
  const category = categories.data?.items.find((c) => c.id === draft.category_id)

  function update(patch: Partial<ProductEdit>) {
    setDraft((d) => ({ ...d, ...patch }))
    setDirty(true)
  }
  const setDims = (spec_dims: ProductEdit['spec_dims']) => update({ spec_dims, skus: regenerate(spec_dims, draft.skus) })
  const setSku = (index: number, patch: Partial<Sku>) => update({ skus: draft.skus.map((s, i) => (i === index ? { ...s, ...patch } : s)) })

  const body = () => ({
    version: draft.version,
    title: draft.title,
    category_id: draft.category_id,
    subtitle: draft.subtitle,
    description: draft.description,
    images: draft.images,
    attributes: Object.fromEntries(Object.entries(draft.attributes).filter(([, v]) => v)),
    spec_dims: draft.spec_dims.filter((d) => d.name && d.values.length > 0),
    skus: draft.skus,
    shipping_template_id: draft.shipping_template_id,
  })

  const submit = useWrite(
    (input: { id: string; version: number }, key) => api<ProductEdit>(`/products/${input.id}/submit`, { method: 'POST', body: { version: input.version }, idempotencyKey: key }),
    (result) => {
      message.success('已提交审核，通常在 2 小时内出结果')
      void queryClient.invalidateQueries({ queryKey: ['products'] })
      setDraft(result)
    },
  )
  const save = useWrite(
    (input: { thenSubmit: boolean; payload: ReturnType<typeof body> }, key) =>
      draft.id
        ? api<ProductEdit>(`/products/${draft.id}`, { method: 'PUT', body: input.payload, idempotencyKey: key })
        : api<ProductEdit>('/products', { method: 'POST', body: input.payload, idempotencyKey: key }),
    (result, input) => {
      setDraft(result)
      setDirty(false)
      void queryClient.invalidateQueries({ queryKey: ['products'] })
      if (input.thenSubmit) void submit.run({ id: result.id!, version: result.version })
      else message.success(result.pending_review && !initial.pending_review ? '已保存。标题、类目或图片的修改已提交审核，线上继续售卖原版本' : '已保存')
      if (!draft.id) void navigate({ to: '/products/$spuId/edit', params: { spuId: result.id! }, replace: true })
    },
  )

  const lastError = save.state.status === 'error' ? save.state.error : submit.state.status === 'error' ? submit.state.error : undefined
  const errors = fieldErrors(lastError)
  const conflict = lastError instanceof ApiError && lastError.code === 'VERSION_MISMATCH'
  const err = (key: string) => (errors[key] ? { validateStatus: 'error' as const, help: errors[key] } : {})
  const skuErr = (index: number, field: string) => errors[`skus.${index}.${field}`]

  const auditing = draft.status === 'auditing'
  const canSubmit = draft.status === 'draft' || draft.status === 'rejected'
  const pending = save.pending || submit.pending

  return (
    <div className="m-editor">
      <div className="vc-page-head">
        <div>
          <h1>{draft.id ? '编辑商品' : '发布商品'}</h1>
          <p>
            {draft.id ? (
              <>
                <span className="vc-mono">{draft.id}</span> · <Tag tone={PRODUCT_STATUS[draft.status][1]}>{PRODUCT_STATUS[draft.status][0]}</Tag>
                {dirty && <span className="m-warn-text"> · 有未保存的修改</span>}
              </>
            ) : (
              '先选类目，再按类目模板填写属性与规格。保存后为草稿，提交审核通过后可上架。'
            )}
          </p>
        </div>
        <div className="vc-page-head__actions">
          <Button onClick={() => void navigate({ to: '/products' })}>返回列表</Button>
          {!auditing && (
            <Button loading={save.pending && !submit.pending} disabled={pending} onClick={() => void save.run({ thenSubmit: false, payload: body() })}>
              {draft.id ? '保存' : '保存草稿'}
            </Button>
          )}
          {canSubmit && (
            <Button type="primary" loading={submit.pending} disabled={pending} onClick={() => void save.run({ thenSubmit: true, payload: body() })}>
              提交审核
            </Button>
          )}
        </div>
      </div>

      <div className="m-stack" style={{ marginBottom: 20 }}>
        {auditing && <Note tone="info">商品正在审核，审核结束前不能修改。</Note>}
        {draft.reject_reason && (draft.status === 'rejected' || draft.status === 'taken_down') && <Note tone="danger">{draft.status === 'rejected' ? '驳回原因' : '下架原因'}：{draft.reject_reason}</Note>}
        {draft.pending_review && <Note tone="info">新标题「{draft.pending_review.title}」等修改于 {formatTime(draft.pending_review.submitted_at)} 提交审核，线上继续售卖原版本。</Note>}
        {draft.status === 'on_sale' && !draft.pending_review && <Note>在售商品修改标题、类目或图片需要重新审核；价格、库存、属性与详情保存后立即生效。</Note>}
        {conflict ? (
          <Note tone="warning" className="m-write-note">
            <div>
              <span>商品已在其他地方修改（可能是同事或批量操作）。加载最新版本会丢弃这里未保存的修改。</span>
              <Button size="small" onClick={onReload}>
                加载最新版本
              </Button>
            </div>
          </Note>
        ) : (
          <>
            <WriteNotice state={save.state} onRetry={save.retry} />
            <WriteNotice state={submit.state} onRetry={submit.retry} />
          </>
        )}
      </div>

      <div className="m-grid-main">
        <Form layout="vertical" requiredMark="optional" disabled={auditing} className="m-col" component="div">
          <section className="vc-panel">
            <h2 className="vc-panel__title m-panel-gap">基本信息</h2>
            <Form.Item label="商品标题" required {...err('商品标题')}>
              <Input value={draft.title} maxLength={60} showCount onChange={(e) => update({ title: e.target.value })} placeholder="品牌 + 型号 + 核心卖点，例如：Roamix 徒步登山背包 防泼水 35L" />
            </Form.Item>
            <div className="m-form-grid">
              <Form.Item label="类目" required {...err('category_id')}>
                <Select
                  value={draft.category_id || undefined}
                  placeholder="选择类目"
                  loading={categories.isPending}
                  options={categories.data?.items.map((c) => ({ value: c.id, label: c.name }))}
                  onChange={(category_id) => update({ category_id, attributes: {} })}
                />
              </Form.Item>
              <Form.Item label="运费模板" required {...err('shipping_template_id')}>
                <Select
                  value={draft.shipping_template_id || undefined}
                  placeholder="选择运费模板"
                  loading={templates.isPending}
                  options={templates.data?.items.map((t) => ({ value: t.id, label: t.name }))}
                  onChange={(shipping_template_id) => update({ shipping_template_id })}
                />
              </Form.Item>
            </div>
            <Form.Item label="副标题（卖点）" style={{ marginBottom: 0 }}>
              <Input value={draft.subtitle} maxLength={40} showCount onChange={(e) => update({ subtitle: e.target.value })} placeholder="一句话说清楚为什么值得买" />
            </Form.Item>
          </section>

          <section className="vc-panel">
            <div className="vc-panel__head">
              <h2 className="vc-panel__title">类目属性</h2>
              <span className="vc-panel__hint">{category ? `${category.name}类目模板，带 * 的为提交审核时必填` : '选择类目后显示属性'}</span>
            </div>
            {category ? (
              <div className="m-form-grid">
                {category.attributes.map((attr) => {
                  const value = draft.attributes[attr.name] ?? ''
                  const set = (v: string) => update({ attributes: { ...draft.attributes, [attr.name]: v } })
                  return (
                    <Form.Item key={attr.name} label={attr.name} required={attr.required} {...err(`attributes.${attr.name}`)}>
                      {attr.input_type === 'select' ? (
                        <Select allowClear value={value || undefined} options={attr.options!.map((o) => ({ value: o, label: o }))} onChange={(v) => set(v ?? '')} placeholder="请选择" />
                      ) : attr.input_type === 'multi_select' ? (
                        <Select mode="multiple" value={value ? value.split(',') : []} options={attr.options!.map((o) => ({ value: o, label: o }))} onChange={(v: string[]) => set(v.join(','))} placeholder="可多选" />
                      ) : (
                        <Input value={value} onChange={(e) => set(e.target.value)} placeholder={attr.name === '重量' ? '例如 680g' : undefined} />
                      )}
                    </Form.Item>
                  )
                })}
              </div>
            ) : (
              <p className="m-faint">类目决定可以填写的属性与平台佣金。</p>
            )}
          </section>

          <section className="vc-panel">
            <div className="vc-panel__head">
              <h2 className="vc-panel__title">规格与库存</h2>
              <span className="vc-panel__hint">最多 3 个规格维度；修改在售商品的库存会记入库存流水</span>
            </div>
            <div className="m-dims">
              {draft.spec_dims.map((dim, index) => (
                <div key={index} className="m-dim">
                  <Input
                    value={dim.name}
                    placeholder="规格名，如 颜色"
                    style={{ width: 160 }}
                    onChange={(e) => {
                      const name = e.target.value
                      const renamed = draft.spec_dims.map((d, i) => (i === index ? { ...d, name } : d))
                      update({ spec_dims: renamed, skus: draft.skus.map((s) => ({ ...s, spec: Object.fromEntries(Object.entries(s.spec).map(([k, v]) => [k === dim.name ? name : k, v])) })) })
                    }}
                  />
                  <Select
                    mode="tags"
                    value={dim.values}
                    placeholder="输入规格值后回车，如 黑色"
                    style={{ flex: 1 }}
                    open={false}
                    onChange={(values: string[]) => setDims(draft.spec_dims.map((d, i) => (i === index ? { ...d, values } : d)))}
                  />
                  <Button type="text" aria-label="删除规格维度" icon={<Trash2 size={15} />} disabled={draft.spec_dims.length === 1} onClick={() => setDims(draft.spec_dims.filter((_, i) => i !== index))} />
                </div>
              ))}
              {draft.spec_dims.length < 3 && (
                <Button type="dashed" icon={<Plus size={14} />} onClick={() => update({ spec_dims: [...draft.spec_dims, { name: '', values: [] }] })}>
                  添加规格维度
                </Button>
              )}
            </div>
            {errors.spec_dims && <p className="m-field-error">{errors.spec_dims}</p>}
            {draft.skus.length > 0 ? (
              <>
                <div className="m-fill">
                  <span className="m-faint">批量填充</span>
                  <InputNumber size="small" min={0.01} max={1000000} precision={2} placeholder="价格（元）" value={fill.price} onChange={(price) => setFill({ ...fill, price })} style={{ width: 130 }} />
                  <InputNumber size="small" min={0} max={999999} precision={0} placeholder="库存" value={fill.stock} onChange={(stock) => setFill({ ...fill, stock })} style={{ width: 110 }} />
                  <Button
                    size="small"
                    disabled={fill.price === null && fill.stock === null}
                    onClick={() => update({ skus: draft.skus.map((s) => ({ ...s, price_cents: fill.price === null ? s.price_cents : toCents(fill.price), stock: fill.stock ?? s.stock })) })}
                  >
                    应用到全部规格
                  </Button>
                </div>
                <Table<Sku>
                  size="small"
                  pagination={false}
                  rowKey={(row) => specKey(row.spec, draft.spec_dims)}
                  dataSource={draft.skus}
                  className="m-sku-table"
                  columns={[
                    ...draft.spec_dims
                      .filter((d) => d.name && d.values.length > 0)
                      .map((d) => ({ title: d.name, key: d.name, width: 110, render: (_: unknown, row: Sku) => row.spec[d.name] })),
                    {
                      title: '价格（元）',
                      width: 150,
                      render: (_: unknown, row: Sku, index: number) => (
                        <Form.Item validateStatus={skuErr(index, 'price_cents') ? 'error' : undefined} help={skuErr(index, 'price_cents')} noStyle={!skuErr(index, 'price_cents')}>
                          <InputNumber min={0.01} max={1000000} precision={2} value={row.price_cents ? toYuanInput(row.price_cents) : null} onChange={(v) => setSku(index, { price_cents: v === null ? 0 : toCents(v) })} style={{ width: '100%' }} />
                        </Form.Item>
                      ),
                    },
                    {
                      title: '可售库存',
                      width: 120,
                      render: (_: unknown, row: Sku, index: number) => (
                        <Form.Item validateStatus={skuErr(index, 'stock') ? 'error' : undefined} help={skuErr(index, 'stock')} noStyle={!skuErr(index, 'stock')}>
                          <InputNumber min={0} max={999999} precision={0} value={row.stock} onChange={(v) => setSku(index, { stock: v ?? 0 })} style={{ width: '100%' }} />
                        </Form.Item>
                      ),
                    },
                    {
                      title: '重量（克）',
                      width: 120,
                      render: (_: unknown, row: Sku, index: number) => (
                        <Form.Item validateStatus={skuErr(index, 'weight_g') ? 'error' : undefined} help={skuErr(index, 'weight_g')} noStyle={!skuErr(index, 'weight_g')}>
                          <InputNumber min={0} max={1000000} precision={0} value={row.weight_g || null} onChange={(v) => setSku(index, { weight_g: v ?? 0 })} style={{ width: '100%' }} />
                        </Form.Item>
                      ),
                    },
                    {
                      title: '规格编码',
                      render: (_: unknown, row: Sku, index: number) => <Input value={row.code} placeholder="留空自动生成" onChange={(e) => setSku(index, { code: e.target.value })} className="vc-mono" />,
                    },
                  ]}
                />
              </>
            ) : (
              <p className="m-faint m-sku-empty">填写规格名与规格值后，这里会生成每个组合的价格、库存与编码。</p>
            )}
            {errors.skus && <p className="m-field-error">{errors.skus}</p>}
          </section>

          <section className="vc-panel">
            <div className="vc-panel__head">
              <h2 className="vc-panel__title">商品图片</h2>
              <span className="vc-panel__hint">1–9 张，第一张为主图；JPG、PNG、WebP，不超过 5 MB</span>
            </div>
            <div className="m-upload-row">
              {draft.images.map((image, index) => (
                <div key={image} className={clsx('m-thumb m-thumb--lg', index === 0 && 'is-main')}>
                  <ProductImage image={image} alt={`商品图 ${index + 1}`} />
                  {index === 0 ? (
                    <span className="m-thumb__main">主图</span>
                  ) : (
                    !auditing && (
                      <button type="button" className="m-thumb__set" onClick={() => update({ images: [image, ...draft.images.filter((x) => x !== image)] })}>
                        设为主图
                      </button>
                    )
                  )}
                  {!auditing && (
                    <button type="button" aria-label="移除图片" onClick={() => update({ images: draft.images.filter((x) => x !== image) })}>
                      ×
                    </button>
                  )}
                </div>
              ))}
              {draft.images.length < 9 && !auditing && (
                <Upload
                  accept="image/jpeg,image/png,image/webp"
                  showUploadList={false}
                  customRequest={({ file }) => {
                    setUploading(true)
                    setUploadError(undefined)
                    uploadImage(file as File)
                      .then((url) => setDraft((d) => ({ ...d, images: [...d.images, url] })))
                      .then(() => setDirty(true))
                      .catch((error: Error) => setUploadError(error.message))
                      .finally(() => setUploading(false))
                  }}
                >
                  <button type="button" className="m-upload-tile m-upload-tile--lg" disabled={uploading}>
                    <ImagePlus size={20} aria-hidden />
                    <span>{uploading ? '上传中…' : '上传图片'}</span>
                  </button>
                </Upload>
              )}
            </div>
            {uploadError && <Note tone="danger" className="m-write-note">{uploadError}</Note>}
            {errors.images && <p className="m-field-error">{errors.images}</p>}
          </section>

          <section className="vc-panel">
            <h2 className="vc-panel__title m-panel-gap">详情文案</h2>
            <Input.TextArea value={draft.description} rows={6} maxLength={2000} showCount onChange={(e) => update({ description: e.target.value })} placeholder="材质、尺寸、使用场景、售后承诺……" />
          </section>
        </Form>

        <aside className="m-col m-sticky">
          {can('products.edit') && can('assistant.use') && <SmartFill key={JSON.stringify([draft.id, draft.category_id])} draft={draft} category={category} disabled={auditing} onAdopt={update} />}
        </aside>
      </div>
    </div>
  )
}

function draftFields(draft: ProductEdit) {
  return { spu_id: draft.id, title: draft.title, category_id: draft.category_id, subtitle: draft.subtitle, description: draft.description, attributes: Object.fromEntries(Object.entries(draft.attributes).filter(([, v]) => v)) }
}

/** 智能补全（M-AG-03）：异步生成字段级建议，逐字段采纳到表单，再走正常保存。 */
function SmartFill({ draft, category, disabled, onAdopt }: { draft: ProductEdit; category?: Category; disabled: boolean; onAdopt: (patch: Partial<ProductEdit>) => void }) {
  const [state, setState] = useState<{ status: 'idle' | 'running' | 'done' | 'error'; suggestions?: ProductDraftSuggestion[]; error?: unknown; model?: string }>({ status: 'idle' })
  const [handled, setHandled] = useState<Record<string, 'adopted' | 'ignored'>>({})

  const basis = useRef<string | null>(null)
  const stale = basis.current !== JSON.stringify(draftFields(draft))
  const active = useRef<AbortController | null>(null)
  const retry = useRef<{ body: string; key: string } | null>(null)
  useEffect(() => () => { active.current?.abort(); active.current = null }, [])

  async function start() {
    active.current?.abort()
    const controller = new AbortController()
    active.current = controller
    const timer = setTimeout(() => controller.abort(new Error('读取补全任务超时，请重试')), 38_000)
    setState({ status: 'running' })
    setHandled({})
    const body = draftFields(draft)
    const fingerprint = JSON.stringify(body)
    basis.current = fingerprint
    if (retry.current?.body !== fingerprint) retry.current = { body: fingerprint, key: newIdempotencyKey() }
    try {
      let result = await api<DraftTask>('/agent/product-drafts', { method: 'POST', body, idempotencyKey: retry.current.key, signal: controller.signal })
      while (result.status === 'running') {
        await new Promise((resolve) => setTimeout(resolve, 800))
        controller.signal.throwIfAborted()
        result = await api<DraftTask>(`/agent/product-drafts/${result.task_id}`, { signal: controller.signal })
      }
      controller.signal.throwIfAborted()
      retry.current = null
      if (result.status === 'failed') throw new Error(result.error || '补全失败，请重新生成')
      const suggestions = result.suggestions ?? []
      const allowed = new Set(['title', 'subtitle', 'description', ...(category?.attributes ?? []).map((attr) => `attribute:${attr.name}`)])
      if (result.status !== 'succeeded' || suggestions.some((s) => !allowed.has(s.field))) throw new Error('补全服务返回了无效字段')
      setState({ status: 'done', suggestions, model: result.model_label })
    } catch (error) {
      if (active.current === controller) {
        setState({ status: 'error', error: controller.signal.aborted ? controller.signal.reason : error })
      }
    } finally {
      clearTimeout(timer)
    }
  }

  const current = (s: ProductDraftSuggestion) => (s.field.startsWith('attribute:') ? (draft.attributes[s.field.slice(10)] ?? '') : String(draft[s.field as 'subtitle' | 'description' | 'title']))
  function adopt(list: ProductDraftSuggestion[]) {
    if (stale) return
    const patch: Partial<ProductEdit> = { attributes: { ...draft.attributes } }
    for (const s of list) {
      if (s.field.startsWith('attribute:')) patch.attributes![s.field.slice(10)] = s.suggested
      else if (s.field === 'title' || s.field === 'subtitle' || s.field === 'description') patch[s.field] = s.suggested
    }
    basis.current = JSON.stringify(draftFields({ ...draft, ...patch }))
    onAdopt(patch)
    setHandled((h) => ({ ...h, ...Object.fromEntries(list.map((s) => [s.field, 'adopted' as const])) }))
  }
  const open = state.suggestions?.filter((s) => !handled[s.field]) ?? []
  const degraded = state.error instanceof ApiError && state.error.code === 'DEGRADED'

  return (
    <section className="vc-panel m-smart">
      <div className="m-smart__head">
        <span className="m-smart__icon">
          <Sparkles size={16} aria-hidden />
        </span>
        <div>
          <h2 className="vc-panel__title">智能补全</h2>
          <p className="m-faint">根据当前商品资料与类目模板生成属性、卖点与详情建议，逐项确认后才会写入表单。</p>
        </div>
      </div>
      {state.status === 'idle' && (
        <Button block icon={<Sparkles size={14} />} disabled={disabled || !draft.title || !draft.category_id} onClick={() => void start()}>
          {draft.title && draft.category_id ? '生成建议' : '先填写标题并选择类目'}
        </Button>
      )}
      {state.status === 'running' && (
        <div className="m-smart__running" role="status">
          <span className="vc-spinner" aria-hidden /> 正在分析商品资料…
        </div>
      )}
      {state.status === 'error' &&
        (degraded ? (
          <Note tone="info">助手暂时不可用，可以先手动填写。 <Button size="small" onClick={() => void start()}>重试</Button></Note>
        ) : (
          <Note tone="danger" className="m-write-note">
            <div>
              <span>
                {(state.error as Error).message}
                {state.error instanceof ApiError && <span className="vc-num"> · 请求号 {state.error.body.request_id}</span>}
              </span>
              <Button size="small" onClick={() => void start()}>
                重试
              </Button>
            </div>
          </Note>
        ))}
      {state.status === 'done' && (
        <>
          {state.suggestions!.length === 0 ? (
            <p className="m-muted">没有需要补充的内容，属性与文案已经比较完整。</p>
          ) : (
            <ul className="m-suggestions">
              {state.suggestions!.map((s) => (
                <li key={s.field} className={clsx('m-suggestion', handled[s.field] && `is-${handled[s.field]}`)}>
                  <div className="m-suggestion__head">
                    <span className="m-suggestion__label">{s.label}</span>
                    {handled[s.field] === 'adopted' && (
                      <span className="m-success-text m-suggestion__done">
                        <Check size={13} aria-hidden /> 已采纳
                      </span>
                    )}
                    {handled[s.field] === 'ignored' && <span className="m-faint">已忽略</span>}
                  </div>
                  {!handled[s.field] && (
                    <>
                      <div className="m-diff">
                        {current(s) && <p className="m-diff__old">{current(s)}</p>}
                        <p className="m-diff__new">{s.suggested}</p>
                      </div>
                      <p className="m-suggestion__why">原资料摘录 · {s.evidence}</p>
                      <div className="m-row">
                        <Button size="small" type="primary" disabled={disabled || stale} onClick={() => adopt([s])}>
                          采纳
                        </Button>
                        <Button size="small" type="text" icon={<X size={13} />} onClick={() => setHandled((h) => ({ ...h, [s.field]: 'ignored' }))}>
                          忽略
                        </Button>
                      </div>
                    </>
                  )}
                </li>
              ))}
            </ul>
          )}
          <div className="m-row m-smart__foot">
            {open.length > 1 && (
              <Button size="small" disabled={disabled || stale} onClick={() => adopt(open)}>
                采纳剩余 {open.length} 项
              </Button>
            )}
            <span className="m-gap" />
            <Button size="small" type="text" onClick={() => void start()}>
              重新生成
            </Button>
          </div>
          <p className="m-faint">{stale ? '商品资料已修改，请重新生成建议。' : '请核对建议中的颜色、规格和卖点，采纳后仍需保存。'}</p>
        </>
      )}
    </section>
  )
}
