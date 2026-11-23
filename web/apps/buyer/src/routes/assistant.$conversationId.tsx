import { createFileRoute } from '@tanstack/react-router'
import { AssistantPage } from '../components/AssistantPage'
import { requireLogin } from '../lib/guard'

export const Route = createFileRoute('/assistant/$conversationId')({
  beforeLoad: requireLogin,
  component: function Page() {
    const { conversationId } = Route.useParams()
    return <AssistantPage conversationId={conversationId} />
  },
})
