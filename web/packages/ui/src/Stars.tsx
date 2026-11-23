import { Star } from 'lucide-react'

export function Stars({ rating, count }: { rating: number; count?: number }) {
  return (
    <span className="vc-stars" aria-label={`评分 ${rating.toFixed(1)}${count !== undefined ? `，${count} 条评价` : ''}`}>
      <Star aria-hidden />
      {rating.toFixed(1)}
      {count !== undefined && <span>({count.toLocaleString('zh-CN')})</span>}
    </span>
  )
}
