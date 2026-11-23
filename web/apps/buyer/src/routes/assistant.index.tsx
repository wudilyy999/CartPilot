import { createFileRoute } from '@tanstack/react-router'
import { AssistantPage } from '../components/AssistantPage'
import { requireLogin } from '../lib/guard'

export const Route = createFileRoute('/assistant/')({ beforeLoad: requireLogin, component: () => <AssistantPage /> })
