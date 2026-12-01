import type { Client } from '@cartpilot/api-client'
import type { AgentStatus } from '@cartpilot/contracts'
import { Sparkles, SquarePen, X, Maximize2 } from 'lucide-react'
import { useEffect, useState, type ReactNode } from 'react'
import { AssistantThread, type ThreadProps } from './AssistantThread'

/**
 * 助手侧栏：桌面右侧滑出（不遮挡页面，可边看边聊），手机底部全屏抽屉。⌘J 开合，Esc 关闭。
 * 关闭时保留在文档中但不可交互，保证进行中的回复不中断。
 * 模型不可用时显示降级说明，页面其他功能不受影响。
 */
export function AssistantPanel({
  client,
  open,
  onOpenChange,
  status,
  title = '助手',
  onExpand,
  threadKey,
  onNewConversation,
  ...thread
}: Omit<ThreadProps, 'client' | 'variant'> & {
  client: Client
  open: boolean
  onOpenChange: (open: boolean) => void
  status?: AgentStatus
  title?: string
  onExpand?: () => void
  /** 变化时重建线程（例如从页面入口带着新问题打开） */
  threadKey?: string | number
  onNewConversation?: () => void
  children?: ReactNode
}) {
  useEffect(() => {
    function onKey(event: KeyboardEvent) {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'j') {
        event.preventDefault()
        onOpenChange(!open)
      }
      if (event.key === 'Escape' && open) onOpenChange(false)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open, onOpenChange])

  return (
    <aside className="vc-ag-panel" data-open={open} aria-label={title} aria-hidden={!open} inert={!open}>
          <header className="vc-ag-panel__head">
            <h2 className="vc-ag-panel__title">
              <Sparkles aria-hidden />
              {title}
            </h2>
            {status && <span className="vc-ag-panel__model">{status.available ? status.model_label : '暂不可用'}</span>}
            <div className="vc-ag-panel__tools">
              {onNewConversation && (
                <button type="button" aria-label="新对话" onClick={onNewConversation}>
                  <SquarePen aria-hidden />
                </button>
              )}
              {onExpand && (
                <button type="button" aria-label="在全页中打开" onClick={onExpand}>
                  <Maximize2 aria-hidden />
                </button>
              )}
              <button type="button" aria-label="关闭助手" onClick={() => onOpenChange(false)}>
                <X aria-hidden />
              </button>
            </div>
          </header>
          {status && !status.available ? (
            <div className="vc-ag-unavailable" role="status">
              <Sparkles aria-hidden />
              <p className="vc-ag-unavailable__title">助手暂时不可用</p>
              <p>{status.reason ?? '模型服务正在恢复。浏览、下单与售后都不受影响。'}</p>
            </div>
          ) : (
            <AssistantThread key={threadKey} client={client} variant="panel" {...thread} />
          )}
    </aside>
  )
}

/** 打开面板时可携带的入口信息（页面入口预填问题与上下文）。 */
export interface AssistantLaunch {
  prompt?: string
  nonce: number
}

export function useAssistantLaunch() {
  const [launch, setLaunch] = useState<AssistantLaunch>({ nonce: 0 })
  return [launch, (prompt?: string) => setLaunch((prev) => ({ prompt, nonce: prev.nonce + 1 }))] as const
}
