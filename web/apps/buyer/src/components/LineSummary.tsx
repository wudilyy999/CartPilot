import { Link } from '@tanstack/react-router'
import { Price, ProductImage } from '@cartpilot/ui'
import type { OrderLineView } from '../lib/types'

/** 售后、评价页顶部的商品摘要。 */
export function LineSummary({ line, orderNo }: { line: OrderLineView; orderNo: string }) {
  return (
    <div className="b-card b-line-summary">
      <div className="b-line">
        <ProductImage image={line.image} alt={line.title} className="b-line__media" />
        <div className="b-line__body">
          <span className="b-line__title">{line.title}</span>
          <span className="b-line__spec">{line.spec_label}</span>
          <Link to="/orders/$orderNo" params={{ orderNo }} className="vc-link b-small vc-num">
            订单 {orderNo}
          </Link>
        </div>
        <div className="b-line__side">
          <span className="b-muted b-small">实付</span>
          <Price cents={line.pay_cents} />
          <span className="b-line__qty vc-num">× {line.quantity}</span>
        </div>
      </div>
    </div>
  )
}
