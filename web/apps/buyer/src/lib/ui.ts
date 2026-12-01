import type { PageContext, ProductCard } from '@cartpilot/contracts'
import { create } from 'zustand'
import { persist } from 'zustand/middleware'

/** 跨组件的界面状态（docs/platform/02 §1）：助手面板、对比栏、轻提示。服务端数据一律走 TanStack Query。 */
interface UiState {
  assistantOpen: boolean
  /** 面板线程：nonce 变化时重建；prompt 为页面入口预填的问题；conversationId 为当前面板会话 */
  thread: { nonce: number; prompt?: string; context?: PageContext; conversationId?: string }
  setAssistantOpen: (open: boolean) => void
  askAssistant: (prompt?: string, context?: PageContext) => void
  newAssistantThread: () => void
  setPanelConversation: (id: string) => void
  compare: ProductCard[]
  toggleCompare: (product: ProductCard) => boolean
  removeCompare: (id: string) => void
  clearCompare: () => void
  toasts: { id: number; text: string; tone: 'neutral' | 'success' | 'danger'; meta?: string }[]
  toast: (text: string, tone?: 'neutral' | 'success' | 'danger', meta?: string) => void
  dismissToast: (id: number) => void
}

let toastSeq = 0
export const COMPARE_LIMIT = 4

export const useUi = create<UiState>()(
  persist(
    (set, get) => ({
      assistantOpen: false,
      thread: { nonce: 0 },
      setAssistantOpen: (open) => set({ assistantOpen: open }),
      askAssistant: (prompt, context) => set((s) => ({ assistantOpen: true, thread: { nonce: s.thread.nonce + 1, prompt, context } })),
      newAssistantThread: () => set((s) => ({ thread: { nonce: s.thread.nonce + 1 } })),
      setPanelConversation: (id) => set((s) => ({ thread: { ...s.thread, conversationId: id } })),
      compare: [],
      toggleCompare: (product) => {
        const list = get().compare
        if (list.some((p) => p.id === product.id)) {
          set({ compare: list.filter((p) => p.id !== product.id) })
          return true
        }
        if (list.length >= COMPARE_LIMIT) return false
        set({ compare: [...list, product] })
        return true
      },
      removeCompare: (id) => set((s) => ({ compare: s.compare.filter((p) => p.id !== id) })),
      clearCompare: () => set({ compare: [] }),
      toasts: [],
      toast: (text, tone = 'neutral', meta) => {
        const id = ++toastSeq
        set((s) => ({ toasts: [...s.toasts.slice(-2), { id, text, tone, meta }] }))
        setTimeout(() => get().dismissToast(id), tone === 'danger' ? 6000 : 3200)
      },
      dismissToast: (id) => set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) })),
    }),
    { name: 'vc.buyer.ui', partialize: (s) => ({ compare: s.compare }) },
  ),
)
