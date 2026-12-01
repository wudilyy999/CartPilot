import * as Dialog from '@radix-ui/react-dialog'
import { Button } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { X } from 'lucide-react'
import type { ReactNode } from 'react'

/** 对话框：桌面居中，手机为底部抽屉。 */
export function Modal({
  open,
  onOpenChange,
  title,
  description,
  children,
  footer,
  wide,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  description?: ReactNode
  children?: ReactNode
  footer?: ReactNode
  wide?: boolean
}) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="b-overlay" />
        <Dialog.Content className={clsx('b-modal', wide && 'is-wide')} aria-describedby={description ? undefined : undefined}>
          <header className="b-modal__head">
            <Dialog.Title className="b-modal__title">{title}</Dialog.Title>
            <Dialog.Close className="b-icon-btn" aria-label="关闭">
              <X aria-hidden />
            </Dialog.Close>
          </header>
          {description ? <Dialog.Description className="b-modal__desc">{description}</Dialog.Description> : <Dialog.Description className="vc-visually-hidden">{title}</Dialog.Description>}
          {children && <div className="b-modal__body">{children}</div>}
          {footer && <footer className="b-modal__foot">{footer}</footer>}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

/** 危险操作二次确认：确认框写明后果（docs/platform/02 §2.2）。 */
export function Confirm({
  open,
  onOpenChange,
  title,
  consequence,
  confirmLabel,
  onConfirm,
  loading,
  danger,
  children,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  consequence: ReactNode
  confirmLabel: string
  onConfirm: () => void
  loading?: boolean
  danger?: boolean
  children?: ReactNode
}) {
  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={title}
      description={consequence}
      footer={
        <>
          <Button variant="secondary" onClick={() => onOpenChange(false)} disabled={loading}>
            再想想
          </Button>
          <Button variant={danger ? 'danger' : 'primary'} loading={loading} onClick={onConfirm}>
            {confirmLabel}
          </Button>
        </>
      }
    >
      {children}
    </Modal>
  )
}
