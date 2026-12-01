import type { ToolActivity } from '@cartpilot/contracts'
import { clsx } from 'clsx'
import { Check, ChevronRight, LoaderCircle, X } from 'lucide-react'
import { useState } from 'react'

/** 工具活动折叠行：默认只显示一句话进度，展开查看每一步的结果摘要与耗时。 */
export function ToolActivityList({ tools }: { tools: ToolActivity[] }) {
  const [open, setOpen] = useState(false)
  if (tools.length === 0) return null
  const running = tools.find((t) => t.status === 'running')
  const failed = tools.filter((t) => t.status === 'failed').length
  const headline = running ? `${running.label}…` : `完成了 ${tools.length} 个步骤${failed ? `，${failed} 个失败` : ''}`
  return (
    <div className={clsx('vc-ag-tools', open && 'is-open')}>
      <button type="button" className="vc-ag-tools__toggle" aria-expanded={open} onClick={() => setOpen(!open)}>
        {running ? <LoaderCircle className="vc-ag-spin" aria-hidden /> : <Check aria-hidden />}
        <span>{headline}</span>
        <ChevronRight className="vc-ag-tools__chevron" aria-hidden />
      </button>
      {open && (
        <ol className="vc-ag-tools__list">
          {tools.map((tool) => (
            <li key={tool.id} className={`is-${tool.status}`}>
              {tool.status === 'running' ? <LoaderCircle className="vc-ag-spin" aria-hidden /> : tool.status === 'failed' ? <X aria-hidden /> : <Check aria-hidden />}
              <div>
                <span className="vc-ag-tools__label">{tool.label}</span>
                {tool.summary && <span className="vc-ag-tools__summary">{tool.summary}</span>}
              </div>
              <code>{tool.tool}</code>
              {tool.duration_ms !== undefined && <span className="vc-ag-tools__time vc-num">{(tool.duration_ms / 1000).toFixed(1)}s</span>}
            </li>
          ))}
        </ol>
      )}
    </div>
  )
}
