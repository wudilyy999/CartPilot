import { useEffect, useState } from 'react'

/**
 * 购物车数量（docs/platform/02 §4.1）：步进器先显示用户输入的草稿，停手 300ms 后提交；
 * 提交结束（无论成功失败）丢弃草稿，显示服务端返回的数量——超过库存或限购时以服务端回退值为准。
 * commit 结束后必须调用 settle。提交期间又改了数量，则保留新草稿等待下一次提交。
 */
export function useQuantityDraft(server: number, commit: (quantity: number, settle: () => void) => void, delay = 300) {
  const [draft, setDraft] = useState<number>()
  useEffect(() => {
    if (draft === undefined) return
    const timer = setTimeout(() => commit(draft, () => setDraft((current) => (current === draft ? undefined : current))), delay)
    return () => clearTimeout(timer)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [draft])
  return [draft ?? server, setDraft] as const
}
