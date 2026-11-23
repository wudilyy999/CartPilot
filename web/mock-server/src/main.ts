import { serve } from '@hono/node-server'
import { Hono } from 'hono'
import { Fail, errorBody, idempotent, latency, requestId } from './http'
import { adminRoutes } from './routes/admin'
import { buyerRoutes } from './routes/buyer'
import { merchantRoutes } from './routes/merchant'

/**
 * 前端开发用模拟网关。路径与 docs/platform/04-06 一致，三个前端通过 Vite 代理访问。
 * 数据保存在内存中，重启即恢复为种子数据。
 */
const app = new Hono()

app.use('*', async (c, next) => {
  const id = requestId()
  c.set('requestId' as never, id as never)
  c.header('X-Request-Id', id)
  await next()
})
app.use('/api/*', latency)
app.use('/api/*', idempotent)

app.route('/api/buyer/v1', buyerRoutes)
app.route('/api/merchant/v1', merchantRoutes)
app.route('/api/admin/v1', adminRoutes)
app.get('/healthz', (c) => c.text('ok'))

app.onError((error, c) => {
  const id = c.res.headers.get('X-Request-Id') ?? requestId()
  if (error instanceof Fail) return c.json(errorBody(error, id), error.status)
  console.error(error)
  return c.json({ code: 'INTERNAL', message: '服务暂时不可用', request_id: id, retryable: true }, 500)
})
app.notFound((c) => c.json({ code: 'NOT_FOUND', message: `接口不存在：${c.req.method} ${c.req.path}`, request_id: requestId(), retryable: false }, 404))

const port = Number(process.env.PORT ?? 18100)
serve({ fetch: app.fetch, port, hostname: '127.0.0.1' })
console.log(`voyacart mock gateway on http://127.0.0.1:${port}`)
