import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { relativeTime } from '@cartpilot/api-client'
import type { AdminStaff } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { Form, Input, Modal, Select, Table } from 'antd'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api } from '../../../lib/api'
import { useMe } from '../../../lib/access'

export const Route = createFileRoute('/_app/system/staff')({ component: StaffPage })

type StaffRow = AdminStaff & { title: string; role_ids: string[] }
interface StaffForm {
  name: string
  username: string
  title?: string
  role_ids: string[]
}

function StaffPage() {
  const me = useMe()
  const query = useQuery({ queryKey: ['staff'], queryFn: () => api<{ items: StaffRow[]; roles: { id: string; name: string }[] }>('/system/staff') })
  const roleOptions = query.data?.roles.map((r) => ({ value: r.id, label: r.name }))

  return (
    <>
      <PageHead
        title="运营账号"
        description="运营账号由平台管理员创建，登录需密码加动态口令。调整角色或停用后，对方的登录状态立即失效。"
        actions={
          roleOptions && (
            <ActionButton<StaffForm, { initial_password?: string; totp_secret?: string; username: string }>
              perm="system:staff:edit"
              label="新建账号"
              buttonProps={{ type: 'primary' }}
              title="新建运营账号"
              consequence="系统生成密码和验证器密钥，创建后显示一次。"
              successText="账号已创建"
              onDone={(r) => Modal.info({ title: '运营账号已创建', content: r.initial_password ? <><p>账号 {r.username}</p><p>密码 <code>{r.initial_password}</code></p><p>验证器密钥 <code>{r.totp_secret}</code></p><p>请私下交给账号使用者。</p></> : <p>凭据已在首次创建时交付。</p> })}
              submit={(v, key) => api('/system/staff', { method: 'POST', body: v, idempotencyKey: key })}
            >
              <Form.Item name="name" label="姓名" rules={[{ required: true, whitespace: true, message: '请填写姓名' }]}><Input maxLength={20} /></Form.Item>
              <Form.Item name="username" label="登录账号" rules={[{ required: true, message: '请填写登录账号' }, { pattern: /^[a-z][a-z0-9_.-]{2,31}$/, message: '3–32 位小写字母、数字或 . _ -，以字母开头' }]}><Input maxLength={32} /></Form.Item>
              <Form.Item name="title" label="职位"><Input maxLength={20} placeholder="选填" /></Form.Item>
              <Form.Item name="role_ids" label="角色" rules={[{ required: true, message: '请至少选择一个角色' }]}><Select mode="multiple" options={roleOptions} /></Form.Item>
            </ActionButton>
          )
        }
      />
      <Panel flush>
        <Block query={query} rows={7}>
          {(d) => (
            <Table
              rowKey="id"
              dataSource={d.items}
              pagination={false}
              columns={[
                {
                  title: '成员',
                  dataIndex: 'name',
                  render: (v: string, r) => (
                    <div className="adm-row">
                      <span className="adm-user__avatar" data-disabled={r.status === 'disabled' || undefined}>{v.slice(-2)}</span>
                      <div>
                        <div className="vc-cell-title">{v}{r.id === me.data?.staff.id && <span className="adm-faint">（我）</span>}</div>
                        <div className="vc-cell-sub">{r.title}</div>
                      </div>
                    </div>
                  ),
                },
                { title: '登录账号', dataIndex: 'username', render: (v: string) => <span className="vc-mono">{v}</span> },
                { title: '角色', dataIndex: 'roles', render: (v: string[]) => <div className="adm-tags">{v.map((n) => <Tag key={n}>{n}</Tag>)}</div> },
                { title: '最近登录', dataIndex: 'last_login_at', render: (v?: string) => (v ? <span className="adm-muted">{relativeTime(v)}</span> : <span className="adm-faint">从未登录</span>) },
                { title: '状态', dataIndex: 'status', render: (v: AdminStaff['status']) => (v === 'active' ? <Tag tone="success">正常</Tag> : <Tag>已停用</Tag>) },
                {
                  title: '',
                  key: 'actions',
                  align: 'right',
                  render: (_, r) =>
                    r.id !== me.data?.staff.id && (
                      <div className="adm-row" style={{ justifyContent: 'flex-end', gap: 4 }}>
                        <ActionButton<Omit<StaffForm, 'username'>, unknown>
                          perm="system:staff:edit"
                          label="编辑"
                          buttonProps={{ type: 'link', size: 'small' }}
                          title={`编辑 ${r.name}`}
                          consequence="调整角色后对方需要重新登录，新权限立即生效。"
                          initialValues={{ name: r.name, title: r.title, role_ids: r.role_ids }}
                          successText="已保存"
                          submit={(v, key) => api(`/system/staff/${r.id}`, { method: 'PUT', body: v, idempotencyKey: key })}
                        >
                          <Form.Item name="name" label="姓名" rules={[{ required: true, whitespace: true, message: '请填写姓名' }]}><Input maxLength={20} /></Form.Item>
                          <Form.Item name="title" label="职位"><Input maxLength={20} /></Form.Item>
                          <Form.Item name="role_ids" label="角色" rules={[{ required: true, message: '请至少选择一个角色' }]}><Select mode="multiple" options={roleOptions} /></Form.Item>
                        </ActionButton>
                        {r.status === 'active' ? (
                          <ActionButton<{ reason: string }, unknown>
                            perm="system:staff:edit"
                            label="停用"
                            buttonProps={{ type: 'link', size: 'small', danger: true }}
                            danger
                            title={`停用 ${r.name}`}
                            consequence={<>停用后 <span className="vc-mono">{r.username}</span> 立即退出登录且无法再登录；历史操作审计保留。</>}
                            reason={{ label: '停用原因', required: true, placeholder: '例如：已离职' }}
                            okText="确认停用"
                            successText="已停用"
                            submit={(v, key) => api(`/system/staff/${r.id}/disable`, { method: 'POST', body: v, idempotencyKey: key })}
                          />
                        ) : (
                          <ActionButton<object, unknown>
                            perm="system:staff:edit"
                            label="启用"
                            buttonProps={{ type: 'link', size: 'small' }}
                            title={`启用 ${r.name}`}
                            consequence="启用后对方可以用原密码与动态口令登录，权限按当前角色。"
                            okText="确认启用"
                            successText="已启用"
                            submit={(_v, key) => api(`/system/staff/${r.id}/enable`, { method: 'POST', idempotencyKey: key })}
                          />
                        )}
                      </div>
                    ),
                },
              ]}
            />
          )}
        </Block>
      </Panel>
    </>
  )
}
