import { createFileRoute } from '@tanstack/react-router'
import { EMPTY_PRODUCT, ProductEditor } from '../../../components/ProductEditor'

export const Route = createFileRoute('/_app/products/new')({
  component: () => <ProductEditor initial={EMPTY_PRODUCT} onReload={() => undefined} />,
})
