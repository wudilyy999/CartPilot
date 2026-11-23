import { useEffect, useState } from 'react'

/** 以服务端时间校准的倒计时：serverTime 为接口返回的服务端当前时间。 */
export function useCountdown(target: string | undefined, serverTime?: string) {
  const [offset] = useState(() => (serverTime ? new Date(serverTime).getTime() - Date.now() : 0))
  const [now, setNow] = useState(() => Date.now() + offset)
  useEffect(() => {
    if (!target) return
    const timer = window.setInterval(() => setNow(Date.now() + offset), 1000)
    return () => window.clearInterval(timer)
  }, [target, offset])
  const total = target ? Math.max(0, Math.floor((new Date(target).getTime() - now) / 1000)) : 0
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return { total, h, m, s, text: h > 0 ? `${pad(h)}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}` }
}
