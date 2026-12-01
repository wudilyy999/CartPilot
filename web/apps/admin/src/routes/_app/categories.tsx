import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatDate } from '@cartpilot/api-client'
import type { AdminCategory, CategoryAttribute } from '@cartpilot/contracts'
import { EmptyState, Tag } from '@cartpilot/ui'
import { Button, Form, Input, InputNumber, Select, Space, Switch, Table, Tree, type TreeDataNode } from 'antd'
import { Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { ActionButton } from '../../components/ActionModal'
import { Block, PageHead, Panel } from '../../components/Block'
import { api } from '../../lib/api'

export const Route = createFileRoute('/_app/categories')({ component: CategoriesPage })

type Attribute = CategoryAttribute & { filterable?: boolean }
type Node = AdminCategory & { attributes?: Attribute[] }
interface CategoryData {
  items: Node[]
  commission_history: Record<string, { rate_bp: number; effective_at: string; actor: string }[]>
}

const INPUT_TYPE: Record<CategoryAttribute['input_type'], string> = { text: '文本', select: '单选', multi_select: '多选', number: '数字' }

const toTree = (n: Node): TreeDataNode => ({
  key: n.id,
  title: (
    <span className="adm-tree-node">
      <span>{n.name}</span>
      {n.level === 1 && <span className="adm-faint">{n.commission_rate_bp / 100}%</span>}
    </span>
  ),
  children: n.children?.map(toTree),
})

function CategoriesPage() {
  const query = useQuery({ queryKey: ['categories'], queryFn: () => api<CategoryData>('/categories') })
  const [selectedId, setSelectedId] = useState<string>()
  const nodes = (query.data?.items ?? []).flatMap((l1) => [l1, ...(l1.children ?? []).flatMap((l2) => [l2, ...(l2.children ?? [])])])
  const selected = nodes.find((n) => n.id === selectedId) ?? nodes[0]
  const root = selected && nodes.find((n) => n.level === 1 && (n.id === selected.id || n.id === selected.parent_id || n.children?.some((c) => c.id === selected.parent_id)))

  return (
    <>
      <PageHead title="类目与属性" description="三级类目树。佣金按一级类目配置，属性模板挂在三级类目上，决定商家发布商品时要填写的字段与买家端筛选项。" />
      <Block query={query} rows={6} height={64}>
        {(d) => (
          <div className="adm-grid adm-grid--side adm-grid--top">
            <Panel title="类目树" hint={`${d.items.length} 个一级类目`}>
              <Tree
                blockNode
                defaultExpandedKeys={d.items.slice(0, 1).map((n) => n.id)}
                selectedKeys={selected ? [selected.id] : []}
                onSelect={(keys) => keys[0] && setSelectedId(String(keys[0]))}
                treeData={d.items.map(toTree)}
              />
            </Panel>
            {selected && root && (
              <div className="adm-stack">
                <Panel
                  title={selected.name}
                  hint={`${['', '一级', '二级', '三级'][selected.level]}类目 · ${selected.id}`}
                  extra={
                    <Space>
                      {selected.level > 1 && (
                        <ActionButton<{ name: string }, unknown>
                          perm="category:edit"
                          label="重命名"
                          title={`重命名「${selected.name}」`}
                          consequence="类目名称立即在商家后台与买家端生效，已发布商品不受影响。"
                          initialValues={{ name: selected.name }}
                          submit={(v, key) => api(`/categories/${selected.id}`, { method: 'PUT', body: v, idempotencyKey: key })}
                          successText="已重命名"
                        >
                          <Form.Item name="name" label="类目名称" rules={[{ required: true, whitespace: true, message: '请输入类目名称' }]}>
                            <Input maxLength={20} />
                          </Form.Item>
                        </ActionButton>
                      )}
                      {selected.level < 3 && (
                        <ActionButton<{ name: string }, unknown>
                          perm="category:edit"
                          label={`新增${selected.level === 1 ? '二' : '三'}级类目`}
                          buttonProps={{ type: 'primary' }}
                          title={`在「${selected.name}」下新增类目`}
                          submit={(v, key) => api('/categories', { method: 'POST', body: { ...v, parent_id: selected.id }, idempotencyKey: key })}
                          successText="已新增类目"
                        >
                          <Form.Item name="name" label="类目名称" rules={[{ required: true, whitespace: true, message: '请输入类目名称' }]}>
                            <Input maxLength={20} />
                          </Form.Item>
                        </ActionButton>
                      )}
                    </Space>
                  }
                >
                  <dl className="adm-kv">
                    <dt>佣金比例</dt>
                    <dd>
                      <span className="adm-big">{selected.commission_rate_bp / 100}%</span>
                      {selected.level > 1 && selected.commission_rate_bp === root.commission_rate_bp && <span className="adm-faint">　所属一级类目「{root.name}」</span>}
                    </dd>
                    {selected.level === 1 && <><dt>在售商品</dt><dd>{selected.product_count} 件</dd></>}
                  </dl>
                </Panel>
                {selected.level === 1 && <CommissionPanel node={selected} history={d.commission_history[selected.id]} />}
                {selected.level === 3 && <AttributesPanel key={selected.id} node={selected} />}
                {selected.level === 2 && (
                  <Panel>
                    <EmptyState title="属性模板在三级类目上配置" body={`展开「${selected.name}」并选择一个三级类目。`} />
                  </Panel>
                )}
              </div>
            )}
          </div>
        )}
      </Block>
    </>
  )
}

function CommissionPanel({ node, history }: { node: Node; history: CategoryData['commission_history'][string] }) {
  return (
    <Panel
      title="佣金"
      hint="调整后对新产生的订单生效，已下单订单按下单时费率结算"
      extra={
        <ActionButton<{ rate: number; reason: string }, unknown>
          perm="category:edit"
          label="调整佣金"
          title={`调整「${node.name}」佣金比例`}
          danger
          consequence={<>新费率对<strong>调整后新下单</strong>的订单生效，影响该类目下全部商家的结算金额。</>}
          initialValues={{ rate: node.commission_rate_bp / 100 }}
          reason={{ label: '调整原因', required: true }}
          okText="确认调整"
          submit={(v, key) => api(`/categories/${node.id}/commission`, { method: 'PUT', body: { rate_bp: Math.round(v.rate * 100), reason: v.reason }, idempotencyKey: key })}
          successText="佣金比例已调整"
        >
          <Form.Item name="rate" label="佣金比例（%）" rules={[{ required: true, message: '请输入佣金比例' }]}>
            <InputNumber min={0} max={30} step={0.5} precision={2} style={{ width: 160 }} suffix="%" />
          </Form.Item>
        </ActionButton>
      }
    >
      <Table
        size="small"
        rowKey="effective_at"
        pagination={false}
        dataSource={history}
        columns={[
          { title: '生效时间', dataIndex: 'effective_at', render: (v: string) => formatDate(v) },
          { title: '费率', dataIndex: 'rate_bp', align: 'right', render: (v: number) => <span className="adm-num">{v / 100}%</span> },
          { title: '操作人', dataIndex: 'actor', align: 'right' },
        ]}
      />
    </Panel>
  )
}

function AttributesPanel({ node }: { node: Node }) {
  const attrs = node.attributes ?? []
  return (
    <Panel
      title="属性模板"
      hint={`${attrs.length} 个属性 · 必填属性在商家发布时校验，可筛选属性出现在买家端筛选栏`}
      extra={
          <ActionButton<{ items: Attribute[] }, unknown>
            perm="category:edit"
            label="编辑属性"
            title={`编辑「${node.name}」属性模板`}
            width={760}
            consequence="保存后商家新发布与编辑商品时按新模板校验；已发布商品不受影响。"
            initialValues={{ items: attrs }}
            okText="保存模板"
            submit={(v, key) => api(`/categories/${node.id}/attributes`, { method: 'PUT', body: { items: v.items ?? [] }, idempotencyKey: key })}
            successText="属性模板已保存"
          >
            <Form.List name="items">
              {(fields, { add, remove }) => (
                <div className="adm-attr-editor">
                  <div className="adm-attr-row adm-attr-row--head">
                    <span>属性名</span><span>类型</span><span>可选值</span><span>必填</span><span>筛选</span><span />
                  </div>
                  {fields.map((field) => (
                    <div key={field.key} className="adm-attr-row">
                      <Form.Item name={[field.name, 'name']} rules={[{ required: true, whitespace: true, message: '必填' }]} noStyle>
                        <Input placeholder="属性名" />
                      </Form.Item>
                      <Form.Item name={[field.name, 'input_type']} initialValue="text" noStyle>
                        <Select options={Object.entries(INPUT_TYPE).map(([value, label]) => ({ value, label }))} />
                      </Form.Item>
                      <Form.Item name={[field.name, 'options']} noStyle>
                        <Select mode="tags" placeholder="回车添加" tokenSeparators={[',', '，']} maxTagCount="responsive" />
                      </Form.Item>
                      <Form.Item name={[field.name, 'required']} valuePropName="checked" initialValue={false} noStyle>
                        <Switch size="small" />
                      </Form.Item>
                      <Form.Item name={[field.name, 'filterable']} valuePropName="checked" initialValue={false} noStyle>
                        <Switch size="small" />
                      </Form.Item>
                      <Button type="text" size="small" aria-label="删除属性" icon={<Trash2 size={14} />} onClick={() => remove(field.name)} />
                    </div>
                  ))}
                  <Button type="dashed" icon={<Plus size={14} />} onClick={() => add({ input_type: 'text', required: false, filterable: false })}>
                    添加属性
                  </Button>
                </div>
              )}
            </Form.List>
          </ActionButton>
      }
    >
      {attrs.length === 0 ? (
        <EmptyState title="还没有属性" body="添加属性后，商家发布该类目商品时需要填写。" />
      ) : (
        <Table
          size="small"
          rowKey="name"
          pagination={false}
          dataSource={attrs}
          columns={[
            { title: '属性名', dataIndex: 'name', render: (v: string) => <span className="vc-cell-title">{v}</span> },
            { title: '类型', dataIndex: 'input_type', render: (v: CategoryAttribute['input_type']) => INPUT_TYPE[v] },
            { title: '可选值', dataIndex: 'options', render: (v?: string[]) => (v?.length ? <div className="adm-tags">{v.map((o) => <Tag key={o}>{o}</Tag>)}</div> : <span className="adm-faint">—</span>) },
            { title: '必填', dataIndex: 'required', align: 'center', render: (v: boolean) => (v ? '是' : <span className="adm-faint">否</span>) },
            { title: '用于筛选', dataIndex: 'filterable', align: 'center', render: (v?: boolean) => (v ? '是' : <span className="adm-faint">否</span>) },
          ]}
        />
      )}
    </Panel>
  )
}
