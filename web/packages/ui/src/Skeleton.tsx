import type { CSSProperties } from 'react'

export function Skeleton({ width, height = 16, radius, style }: { width?: number | string; height?: number | string; radius?: number; style?: CSSProperties }) {
  return <span className="vc-skeleton" aria-hidden style={{ display: 'block', width, height, borderRadius: radius, ...style }} />
}
