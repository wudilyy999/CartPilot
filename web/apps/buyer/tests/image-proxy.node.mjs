import assert from 'node:assert/strict'
import { once } from 'node:events'
import { createServer } from 'node:http'
import { fileURLToPath } from 'node:url'
import { test } from 'node:test'
import { createServer as createViteServer, loadConfigFromFile } from 'vite'

test('三端 Vite 将公开图片转给指定网关，其余 API 仍使用各端目标', async (t) => {
  const targets = []
  for (const name of ['api', 'image']) {
    const server = createServer((req, res) => res.end(name + req.url))
    server.listen(0, '127.0.0.1')
    await once(server, 'listening')
    t.after(() => new Promise((resolve) => server.close(resolve)))
    targets.push('http://127.0.0.1:' + server.address().port)
  }
  const [apiTarget, imageTarget] = targets
  const path = '/api/merchant/v1/uploads/objects/3-0123456789abcdef0123456789abcdef'
  for (const [app, targetEnv] of [['buyer', 'VC_MOCK_TARGET'], ['merchant', 'MOCK_TARGET'], ['admin', 'ADMIN_API_PROXY']]) {
    await t.test(app, async () => {
      const root = fileURLToPath(new URL('../../' + app + '/', import.meta.url))
      const configFile = root + 'vite.config.ts'
      process.env[targetEnv] = apiTarget
      delete process.env.VC_MERCHANT_IMAGE_TARGET
      const { config } = await loadConfigFromFile({ command: 'serve', mode: 'development' }, configFile, root)
      assert.equal(config.server.proxy['/api/merchant/v1/uploads/objects/'], apiTarget)

      process.env.VC_MERCHANT_IMAGE_TARGET = imageTarget
      const vite = await createViteServer({ root, configFile, server: { port: 0, hmr: false, watch: null }, logLevel: 'error' })
      try {
        await vite.listen()
        const base = 'http://127.0.0.1:' + vite.httpServer.address().port
        assert.equal(await (await fetch(base + path)).text(), 'image' + path)
        const apiPath = '/api/' + app + '/v1/test'
        assert.equal(await (await fetch(base + apiPath)).text(), 'api' + apiPath)
      } finally {
        await vite.close()
      }
    })
  }
})
