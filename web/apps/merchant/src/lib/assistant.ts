import type { PageContext } from '@cartpilot/contracts'
import { createContext, useContext } from 'react'

/** 页面内入口：打开右侧助手并预填问题与上下文（docs/platform/02 §3）。 */
export const AssistantContext = createContext<{ available: boolean; open: (prompt?: string, context?: PageContext) => void }>(null!)

export const useAssistant = () => useContext(AssistantContext)
