import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import type { AdminRole, PermissionNode } from '@cartpilot/contracts'
import { Form, Input, Tree } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api } from '../../../lib/api'

export const Route = createFileRoute('/_app/system/roles')({ component: RolesPage })

interface RoleForm {
  name: string
  description?: string
  permissions: string[]
}

function RolesPage() {
  const roles = useQuery({ queryKey: ['roles'], queryFn: () => api<{ items: AdminRole[] }>('/system/roles') })
  const tree = useQuery({ queryKey: ['permission-tree'], queryFn: () => api<{ items: PermissionNode[] }>('/system/permissions') })
  const [selectedId, setSelectedId] = useState('role-super')

  const permissionFields = (nodes: PermissionNode[]) => (
    <>
      <Form.Item name="name" label="角色名称" rules={[{ required: true, whitespace: true, message: '请填写角色名称' }]}><Input maxLength={20} /></Form.Item>
      <Form.Item name="description" label="说明"><Input maxLength={60} placeholder="选填，例如：负责的业务范围" /></Form.Item>
      <Form.Item name="permissions" label="权限点" valuePropName="checkedKeys" trigger="onCheck" getValueFromEvent={(keys: string[]) => keys.filter((k) => k.includes(':'))} rules={[{ required: true, message: '请至少选择一个权限点' }]}>
        <Tree checkable selectable={false} defaultExpandAll treeData={nodes} fieldNames={{ title: 'label', key: 'key' }} className="adm-perm-tree" />
      </Form.Item>
    </>
  )

  return (
    <>
      <PageHead
        title="角色权限"
        description="权限点控制到按钮级：没有权限的按钮不显示，直接访问页面显示无权限。权限变更后相关账号需重新登录。"
        actions={
          tree.data && (
            <ActionButton<RoleForm, AdminRole>
              perm="system:role:edit"
              label="新建角色"
              buttonProps={{ type: 'primary' }}
              title="新建角色"
              width={560}
              successText="角色已创建"
              onDone={(r) => setSelectedId(r.id)}
              submit={(v, key) => api('/system/roles', { method: 'POST', body: v, idempotencyKey: key })}
            >
              {permissionFields(tree.data.items)}
            </ActionButton>
          )
        }
      />
      <Block query={roles} rows={6}>
        {(d) => {
          const role = d.items.find((r) => r.id === selectedId)!
          return (
            <div className="adm-grid adm-grid--side adm-grid--top">
              <Panel>
                <div className="adm-role-list">
                  {d.items.map((r) => (
                    <button key={r.id} type="button" className="adm-role" data-active={r.id === selectedId || undefined} onClick={() => setSelectedId(r.id)}>
                      <span className="vc-cell-title">{r.name}</span>
                      <span className="adm-faint">{r.permissions.length} 个权限点 · {r.staff_count} 人</span>
                    </button>
                  ))}
                </div>
              </Panel>
              <Panel
                title={role.name}
                hint={role.description}
                extra={
                  tree.data && (
                    <ActionButton<RoleForm, unknown>
                      perm="system:role:edit"
                      label="编辑权限"
                      title={`编辑角色「${role.name}」`}
                      width={560}
                      consequence={<>权限变更后相关账号需重新登录。当前有 <strong>{role.staff_count}</strong> 人使用此角色。{role.id === 'role-super' && '平台管理员角色只能新增权限，不能移除。'}</>}
                      initialValues={{ name: role.name, description: role.description, permissions: role.permissions }}
                      okText="保存并生效"
                      successText="已保存，相关账号需重新登录"
                      submit={(v, key) => api(`/system/roles/${role.id}`, { method: 'PUT', body: v, idempotencyKey: key })}
                    >
                      {permissionFields(tree.data.items)}
                    </ActionButton>
                  )
                }
              >
                <Block query={tree} rows={6} height={28}>
                  {(t) => (
                    <div className="adm-perm-groups">
                      {t.items.map((group) => (
                        <div key={group.key} className="adm-perm-group">
                          <h3 className="adm-section__title">{group.label}</h3>
                          <ul>
                            {group.children!.map((p) => (
                              <li key={p.key} data-on={role.permissions.includes(p.key) || undefined}>
                                <span>{p.label}</span>
                                <span className="vc-mono">{p.key}</span>
                              </li>
                            ))}
                          </ul>
                        </div>
                      ))}
                    </div>
                  )}
                </Block>
              </Panel>
            </div>
          )
        }}
      </Block>
    </>
  )
}
