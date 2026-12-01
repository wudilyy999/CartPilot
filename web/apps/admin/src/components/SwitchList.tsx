import { relativeTime } from '@cartpilot/api-client'
import type { FeatureSwitch } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { Form, Switch } from 'antd'
import { api } from '../lib/api'
import { ActionButton } from './ActionModal'

/** 功能开关与降级开关列表：修改必填原因、即时下发、记审计。 */
export function SwitchList({ items, path, perm }: { items: FeatureSwitch[]; path: string; perm: string }) {
  return (
    <div className="adm-list">
      {items.map((s) => (
        <div key={s.key} className="adm-list__item" style={{ alignItems: 'center' }}>
          <div className="adm-list__main">
            <p className="adm-list__title">
              {s.label} <span className="vc-mono adm-faint">{s.key}</span> {s.auto && <Tag>自动</Tag>}
            </p>
            <p className="adm-muted" style={{ fontSize: 13 }}>{s.description}</p>
            <p className="adm-list__meta">{s.updated_by}{s.updated_at && ` · ${relativeTime(s.updated_at)}` }</p>
          </div>
          <Tag tone={s.enabled ? 'success' : 'danger'}>{s.enabled ? '开启' : '已关闭'}</Tag>
          <ActionButton<{ enabled: boolean; reason: string }, unknown>
            perm={perm}
            label={s.enabled ? '关闭' : '开启'}
            buttonProps={{ size: 'small', danger: s.enabled }}
            danger={s.enabled}
            title={`${s.enabled ? '关闭' : '开启'}「${s.label}」`}
            consequence={<>{s.description}。修改<strong>即时下发</strong>{s.auto && '，并转为手动控制'}。</>}
            initialValues={{ enabled: !s.enabled }}
            reason={{ label: '修改原因', required: true }}
            okText={s.enabled ? '确认关闭' : '确认开启'}
            submit={(v, key) => api(`${path}/${s.key}`, { method: 'PUT', body: v, idempotencyKey: key })}
            successText="已下发"
          >
            <Form.Item name="enabled" hidden valuePropName="checked"><Switch /></Form.Item>
          </ActionButton>
        </div>
      ))}
    </div>
  )
}
