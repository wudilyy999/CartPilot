import { ApiError } from '@cartpilot/api-client'
import { UnknownOutcomeState } from '@cartpilot/ui'
import { App, Button, Form, Input, Modal, type ButtonProps, type FormInstance } from 'antd'
import { useState, type ReactNode } from 'react'
import { Can } from '../lib/access'
import { useAction } from '../lib/action'

export interface ActionModalProps<V, R> {
  open: boolean
  onClose: () => void
  title: string
  /** 写明后果，例如“冻结后商家无法上架与提现” */
  consequence?: ReactNode
  danger?: boolean
  okText?: string
  /** 原因输入框；required 时不填不能提交 */
  reason?: { label: string; required: boolean; placeholder?: string }
  initialValues?: Partial<V>
  /** 额外的表单项 */
  children?: ReactNode | ((form: FormInstance<V>) => ReactNode)
  submit: (values: V, idempotencyKey: string) => Promise<R>
  onDone?: (result: R) => void
  successText?: string | false
  autoRetry?: boolean
  width?: number
}

/**
 * 写操作确认框：二次确认写明后果、必填原因、提交期间禁用、同一内容重试复用幂等键、结果未知时提示正在确认。
 */
export function ActionModal<V extends object, R>(props: ActionModalProps<V, R>) {
  const { message } = App.useApp()
  const [form] = Form.useForm<V>()
  const action = useAction<V, R>(props.submit, (result) => {
    if (props.successText !== false) message.success(props.successText ?? '已完成')
    form.resetFields()
    props.onClose()
    props.onDone?.(result)
  }, props.autoRetry)
  const checking = action.isPending && !!action.uncertain
  const locked = action.isPending || !!action.uncertain
  const error = action.error

  return (
    <Modal
      open={props.open}
      title={props.title}
      width={props.width ?? 480}
      onCancel={() => !action.isPending && props.onClose()}
      destroyOnHidden={!action.uncertain}
      okText={action.uncertain ? '按原提交核对' : (props.okText ?? '确认')}
      okButtonProps={{ danger: props.danger, loading: action.isPending }}
      cancelButtonProps={{ disabled: action.isPending }}
      onOk={() => action.uncertain ? action.retryOriginal() : form.submit()}
    >
      <div className="adm-action">
        {props.consequence && <div className={props.danger ? 'adm-consequence adm-consequence--danger' : 'adm-consequence'}>{props.consequence}</div>}
        {checking && <UnknownOutcomeState body="正在用原提交的内容和幂等键核对结果。" />}
        <Form form={form} onFinish={action.start} layout="vertical" initialValues={props.initialValues} requiredMark={false} inert={locked} disabled={locked}>
          {typeof props.children === 'function' ? props.children(form) : props.children}
          {props.reason && (
            <Form.Item
              name="reason"
              label={props.reason.label}
              rules={props.reason.required ? [{ required: true, whitespace: true, message: `请填写${props.reason.label}` }] : undefined}
              extra={props.reason.required ? '必填，将写入操作审计' : '选填，将写入操作审计'}
            >
              <Input.TextArea rows={3} maxLength={500} showCount placeholder={props.reason.placeholder} />
            </Form.Item>
          )}
        </Form>
        {!action.isPending && action.uncertain ? (
          <div className="adm-action__error" role="alert">
            <p>结果仍待核实。表单已锁定，可以按原提交再次核对。</p>
            <p className="vc-mono">{action.uncertain.requestId ? `原审计请求号 ${action.uncertain.requestId}` : '尚未收到原审计请求号。'}</p>
          </div>
        ) : error && !action.isPending && (
          <div className="adm-action__error" role="alert">
            <p>{error.message}</p>
            {error instanceof ApiError && error.body.request_id && <p className="vc-mono">请求号 {error.body.request_id}</p>}
          </div>
        )}
      </div>
    </Modal>
  )
}

/** 带权限点的操作按钮：无权限不渲染；点击打开确认框。 */
export function ActionButton<V extends object, R>({ perm, label, buttonProps, ...modal }: Omit<ActionModalProps<V, R>, 'open' | 'onClose'> & { perm: string; label: ReactNode; buttonProps?: ButtonProps }) {
  const [open, setOpen] = useState(false)
  return (
    <Can perm={perm}>
      <Button {...buttonProps} onClick={() => setOpen(true)}>
        {label}
      </Button>
      <ActionModal {...modal} open={open} onClose={() => setOpen(false)} />
    </Can>
  )
}
