import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { Skeleton } from '@cartpilot/ui'
import { ProductEditor, type ProductEdit } from '../../../components/ProductEditor'
import { QueryBlock } from '../../../components/state'
import { api } from '../../../lib/api'

export const Route = createFileRoute('/_app/products/$spuId/edit')({ component: EditProduct })

function EditProduct() {
  const { spuId } = Route.useParams()
  const product = useQuery({ queryKey: ['product', spuId], queryFn: () => api<ProductEdit>(`/products/${spuId}`), staleTime: 0 })
  return (
    <QueryBlock
      query={product}
      title="商品没能加载出来"
      skeleton={
        <div className="m-stack">
          <Skeleton width={220} height={30} />
          <Skeleton height={220} radius={18} />
          <Skeleton height={320} radius={18} />
        </div>
      }
    >
      {(data) => <ProductEditor key={product.dataUpdatedAt} initial={data} onReload={() => void product.refetch()} />}
    </QueryBlock>
  )
}
