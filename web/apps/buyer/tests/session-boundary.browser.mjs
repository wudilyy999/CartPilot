// 在买家 Vite 开发服务器上运行。Playwright 和 Chrome 由本机提供。
import assert from 'node:assert/strict'
import { setTimeout as delay } from 'node:timers/promises'
import { createRequire } from 'node:module'
import { resolve } from 'node:path'

const require = createRequire(import.meta.url)
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')
const base = process.env.BUYER_URL || 'http://127.0.0.1:5180'
const legacyDist = process.env.LEGACY_BUYER_DIST
const browser = await chromium.launch({ executablePath: process.env.CHROME, headless: true })
const path = '/me/addresses'
const error = (code, retryable = false) => ({ code, message: code, request_id: 'synthetic', retryable })
let failed = 0

function deferred() {
  return Promise.withResolvers()
}

async function test(name, run) {
  const context = await browser.newContext()
  const calls = []
  const overrides = new Map()
  await context.route('**/api/buyer/v1/**', async (route) => {
    const req = route.request()
    const endpoint = new URL(req.url()).pathname.replace('/api/buyer/v1', '')
    const auth = req.headers().authorization?.replace('Bearer token-', '')
    const method = req.method()
    const fulfill = (json, status = 200) => route.fulfill({ status, json })
    calls.push({ endpoint, auth, method })
    if (overrides.has(method + ' ' + endpoint)) return overrides.get(method + ' ' + endpoint)({ route, fulfill, auth, req })
    if (method === 'POST' && endpoint === '/auth/sessions') {
      const { phone, password } = req.postDataJSON()
      if (password === 'invalid') return fulfill(error('INVALID_CREDENTIALS'), 401)
      const id = phone.endsWith('1') ? 'A' : 'B'
      return fulfill({ access_token: 'token-' + id, refresh_token: 'refresh-' + id, user: { id, nickname: '买家' + id, phone_masked: '000****0000' } })
    }
    if (method === 'DELETE' && endpoint === '/auth/sessions/current') return route.fulfill({ status: 204 })
    if (endpoint === '/me/addresses') return auth ? fulfill({ limit: 20, items: [{ id: 'address-' + auth, receiver: '测试收货人-' + auth, detail: '合成街道-' + auth, region: '测试区', phone_masked: '000****0000', is_default: false }] }) : fulfill(error('UNAUTHENTICATED'), 401)
    if (endpoint === '/orders') {
      return fulfill({ items: [{ key: auth, orders: [{ order_no: 'order-' + auth, status: 'closed', actions: [], aftersale: 'none', shop: { id: 'shop', name: '测试店铺' }, lines: [{ image: '', title: '订单标记-' + auth, quantity: 1 }], pay_cents: 100, created_at: '2026-11-18T01:00:00Z' }] }], has_more: false })
    }
    if (endpoint === '/agent/conversations') return fulfill({ items: [{ id: 'conv', title: '会话摘要-' + auth, updated_at: '2026-11-18T01:00:00Z' }], has_more: false })
    if (endpoint === '/agent/conversations/conv') return fulfill({ id: 'conv', title: '会话标题-' + auth, messages: [{ id: 'msg', role: 'assistant', content: '旧会话标记-' + auth, created_at: '2026-11-18T01:00:00Z', run_status: 'running' }], active_run_id: auth === 'A' ? 'run-A' : undefined })
    if (endpoint === '/agent/status') return fulfill({ available: true, model_label: '模拟' })
    if (endpoint === '/events') return route.fulfill({ status: 200, contentType: 'text/event-stream', body: ': ping\n\n' })
    if (endpoint === '/cart/count') return fulfill({ count: 0 })
    if (endpoint === '/me/overview') return fulfill({ unread_messages: 0, pending_proposals: 0 })
    return fulfill({ items: [], has_more: false })
  })
  const deadline = new AbortController()
  try {
    await Promise.race([
      run({ context, calls, overrides }),
      delay(20_000, undefined, { ref: false, signal: deadline.signal }).then(() => assert.fail('用例超时')),
    ])
    console.log('PASS ' + name)
  } catch (err) {
    failed++
    console.error('FAIL ' + name + '\n' + err.stack)
    console.error('请求摘要', JSON.stringify(calls.filter(({ endpoint }) => /^\/(auth|me\/addresses|orders|agent\/runs)/.test(endpoint))))
  } finally {
    deadline.abort()
    await context.close()
  }
}

async function prepareSignIn(page, id, target = path, password = 'synthetic') {
  await page.goto(base + '/login?redirect=' + encodeURIComponent(target))
  await page.getByLabel('手机号', { exact: true }).fill(id === 'A' ? '10000000001' : '10000000002')
  await page.locator('input[type=password]').fill(password)
  await page.getByRole('checkbox').check()
  return page.getByRole('button', { name: '登录', exact: true })
}

async function signIn(page, id, target = path, password = 'synthetic') {
  await (await prepareSignIn(page, id, target, password)).click()
  if (password !== 'invalid') await page.waitForURL((url) => url.pathname === target, { timeout: 5000 })
}

async function signOut(page) {
  await page.getByRole('button', { name: '我的账户' }).click()
  await page.getByRole('menuitem', { name: '退出登录' }).click()
  await page.waitForURL((url) => url.pathname === '/', { timeout: 5000 })
}

const seen = (page, value) => page.getByText(value, { exact: true }).first().waitFor({ timeout: 4000 })
const open = (page, url) => page.goto(base + url)
const ignoreStorage = (page) => page.addInitScript(() => {
  window.addEventListener('storage', (event) => event.stopImmediatePropagation(), true)
})

await test('正常退出 A 再登录 B：旧标签地址与订单缓存只出现 B 数据', async ({ context, calls }) => {
  const current = await context.newPage()
  await signIn(current, 'A')
  const old = await context.newPage()
  await open(old, '/orders')
  await seen(old, '订单标记-A')
  await old.getByRole('button', { name: '我的账户' }).click()
  await old.getByRole('menuitem', { name: '收货地址' }).click()
  await seen(old, '测试收货人-A')
  await signOut(current)
  await signIn(current, 'B')
  await seen(current, '测试收货人-B')
  await seen(old, '测试收货人-B')
  assert.equal(await old.getByText('测试收货人-A', { exact: true }).count(), 0)
  await old.getByRole('button', { name: '我的账户' }).click()
  await old.getByRole('menuitem', { name: '我的订单' }).click()
  await seen(old, '订单标记-B')
  assert.equal(await old.getByText('订单标记-A', { exact: true }).count(), 0)
  assert(calls.some(({ method, endpoint, auth }) => method === 'DELETE' && endpoint === '/auth/sessions/current' && auth === 'A'))
})

await test('旧地址写入收到 503 后已排队：跨标签登录不能把重试发给 B', async ({ context, calls, overrides }) => {
  const old = await context.newPage()
  const next = await context.newPage()
  const first = deferred()
  overrides.set('PUT /me/addresses/address-A', ({ auth, fulfill }) => {
    first.resolve()
    return fulfill(error('TEMPORARY', true), 503)
  })
  await signIn(old, 'A')
  await seen(old, '测试收货人-A')
  // 延迟重试窗口内让另一标签完成真实登录，保留原始 503。
  const submit = await prepareSignIn(next, 'B')
  await old.getByRole('button', { name: '设为默认' }).click()
  await first.promise
  await submit.click()
  await seen(next, '测试收货人-B')
  await delay(1300)
  assert.deepEqual(calls.filter((c) => c.endpoint === '/me/addresses/address-A'), [{ endpoint: '/me/addresses/address-A', auth: 'A', method: 'PUT' }])
  await seen(old, '测试收货人-B')
})

await test('A 的迟到 401：即使旧标签尚未收到 storage 通知，也不能清 B 会话', async ({ context, overrides }) => {
  const old = await context.newPage()
  await ignoreStorage(old)
  await signIn(old, 'A')
  const inFlight = deferred()
  const release = deferred()
  overrides.set('PUT /me/addresses/address-A', async ({ fulfill, req }) => {
    inFlight.resolve(req)
    await release.promise
    return fulfill(error('UNAUTHENTICATED'), 401)
  })
  await seen(old, '测试收货人-A')
  await old.getByRole('button', { name: '设为默认' }).click()
  await inFlight.promise
  const next = await context.newPage()
  await signIn(next, 'B')
  await seen(next, '测试收货人-B')
  release.resolve()
  await delay(500)
  assert.equal(await next.evaluate(() => JSON.parse(localStorage.getItem('vc.buyer.session.v2'))?.user.id), 'B')
  await seen(old, '测试收货人-B')
})

await test('同一文档登录 B：A 的在途 401 和已排队写入无效，B 的 401 仍能提示过期', async ({ context, calls, overrides }) => {
  const page = await context.newPage()
  await signIn(page, 'A')
  await seen(page, '测试收货人-A')
  const inFlight = deferred()
  const release = deferred()
  overrides.set('PUT /me/addresses/address-A', async ({ fulfill }) => {
    inFlight.resolve()
    await release.promise
    return fulfill(error('UNAUTHENTICATED'), 401)
  })
  overrides.set('DELETE /me/addresses/address-A', ({ fulfill }) => fulfill(error('TEMPORARY', true), 503))
  await page.getByRole('button', { name: '设为默认' }).click()
  await inFlight.promise
  await page.getByRole('button', { name: '删除', exact: true }).click()
  const rejected = page.waitForResponse((res) => res.request().method() === 'DELETE' && res.url().endsWith('/me/addresses/address-A') && res.status() === 503)
  await page.getByRole('dialog').getByRole('button', { name: '删除', exact: true }).click()
  await rejected
  await page.evaluate(async () => {
    const { signIn } = await import('/src/lib/login.ts')
    void signIn({ phone: '10000000002', password: 'synthetic' }, crypto.randomUUID(), '/me/addresses')
  })
  await delay(500)
  release.resolve()
  await seen(page, '测试收货人-B')
  await delay(700)
  assert.deepEqual(calls.filter((c) => c.endpoint === '/me/addresses/address-A').map(({ method, auth }) => [method, auth]), [['PUT', 'A'], ['DELETE', 'A']])
  assert.equal(await page.evaluate(() => JSON.parse(localStorage.getItem('vc.buyer.session.v2'))?.user.id), 'B')
  overrides.set('GET /me/addresses', ({ fulfill }) => fulfill(error('UNAUTHENTICATED'), 401))
  await page.reload()
  await page.getByText('登录已过期，请重新登录。').waitFor({ timeout: 4000 })
  assert.equal(await page.evaluate(() => localStorage.getItem('vc.buyer.session.v2')), null)
  assert.equal(new URL(page.url()).searchParams.get('redirect'), path)
})

await test('不依赖 AbortSignal.any：助手旧流终止且不续传，B 不显示 A 的会话', async ({ context, calls, overrides }) => {
  await context.addInitScript(() => {
    Reflect.deleteProperty(AbortSignal, 'any')
    Reflect.deleteProperty(AbortSignal.prototype, 'throwIfAborted')
  })
  const stream = deferred()
  const finish = deferred()
  const old = await context.newPage()
  const next = await context.newPage()
  const canceled = deferred()
  const hidden = deferred()
  const reloadStarted = deferred()
  const allowReload = deferred()
  let switching = false
  await old.exposeFunction('reportHiddenBuyerDocument', () => { if (switching) hidden.resolve() })
  await old.addInitScript(() => {
    const observer = new MutationObserver(() => {
      if (document.documentElement?.style.display === 'none') {
        observer.disconnect()
        void window.reportHiddenBuyerDocument()
      }
    })
    observer.observe(document, { subtree: true, attributes: true, attributeFilter: ['style'] })
  })
  old.on('requestfailed', (req) => {
    if (switching && req.url().endsWith('/agent/runs/run-A/events')) canceled.resolve(req.failure()?.errorText)
  })
  overrides.set('GET /agent/runs/run-A/events', async ({ route }) => {
    stream.resolve()
    await finish.promise
    return route.fulfill({ status: 200, contentType: 'text/event-stream', body: 'data: {"type":"message.delta","message_id":"msg","delta":"A的迟到数据"}\n\n' })
  })
  await signIn(old, 'A', '/assistant/conv')
  try {
    await Promise.race([stream.promise, delay(4000).then(() => assert.fail('未建立 A 助手流'))])
    await seen(old, '会话标题-A')
    const submit = await prepareSignIn(next, 'B')
    await old.route(base + '/assistant/conv', async (route) => {
      reloadStarted.resolve()
      await allowReload.promise
      return route.continue()
    })
    switching = true
    await submit.click()
    await seen(next, '测试收货人-B')
    assert.equal(await Promise.race([canceled.promise, delay(2500).then(() => 'timeout')]), 'net::ERR_ABORTED')
    await Promise.race([reloadStarted.promise, delay(2500).then(() => assert.fail('旧文档未重新加载'))])
    await Promise.race([hidden.promise, delay(1000).then(() => assert.fail('旧文档未立即隐藏'))])
    const before = calls.filter((c) => c.endpoint === '/agent/runs/run-A/events').length
    finish.resolve()
    await delay(700)
    assert.deepEqual(calls.filter((c) => c.endpoint === '/agent/runs/run-A/events').map((c) => c.auth), Array(before).fill('A'))
    allowReload.resolve()
    await seen(old, '会话标题-B')
    assert.equal(await old.getByText('会话标题-A', { exact: true }).count(), 0)
    assert.equal(await old.getByText('A的迟到数据', { exact: true }).count(), 0)
  } finally {
    finish.resolve()
    allowReload.resolve()
  }
})

await test('匿名进入保护页跳登录，错误密码 401 保持登录页，正确登录返回保护页', async ({ context }) => {
  const page = await context.newPage()
  await open(page, path)
  await page.waitForURL(/\/login\?/, { timeout: 4000 })
  assert.equal(new URL(page.url()).searchParams.get('redirect'), path)
  await signIn(page, 'A', path, 'invalid')
  await page.getByRole('alert').filter({ hasText: 'INVALID_CREDENTIALS' }).waitFor({ timeout: 4000 })
  assert.equal(await page.evaluate(() => localStorage.getItem('vc.buyer.session.v2')), null)
  await signIn(page, 'A')
  await seen(page, '测试收货人-A')
})

await test('缺 Web Locks：匿名浏览正常，认证和退出均提示且不发请求', async ({ context, calls, overrides }) => {
  await context.addInitScript(() => {
    Object.defineProperty(Navigator.prototype, 'locks', { value: undefined })
  })
  overrides.set('GET /categories', ({ fulfill }) => fulfill({ items: [{ id: 'test', name: '模拟类目', children: [] }] }))
  const page = await context.newPage()
  await open(page, '/categories')
  await page.getByRole('heading', { name: '模拟类目', exact: true }).waitFor({ timeout: 4000 })
  await open(page, path)
  await page.waitForURL(/\/login\?/, { timeout: 4000 })
  const unsupported = page.getByRole('alert').filter({ hasText: '当前浏览器无法安全管理登录会话' })
  await unsupported.waitFor({ timeout: 4000 })
  assert.equal(await page.locator('form.b-form').count(), 0)
  for (const route of ['/register', '/forgot']) {
    await open(page, route)
    await unsupported.waitFor({ timeout: 4000 })
    assert.equal(await page.locator('form.b-form').count(), 0)
  }
  // 模拟同一浏览器的能力被关闭，但存储仍有一份新版会话。
  await page.evaluate(() => localStorage.setItem('vc.buyer.session.v2', JSON.stringify({
    access_token: 'token-A', refresh_token: 'refresh-A', user: { id: 'A', nickname: '买家A' },
  })))
  await open(page, path)
  await seen(page, '测试收货人-A')
  await page.getByRole('button', { name: '我的账户' }).click()
  await page.getByRole('menuitem', { name: '退出登录' }).click()
  await unsupported.waitFor({ timeout: 4000 })
  assert.equal(await page.evaluate(() => JSON.parse(localStorage.getItem('vc.buyer.session.v2'))?.user.id), 'A')
  assert.deepEqual(calls.filter(({ endpoint }) => endpoint.startsWith('/auth/')), [])
})

// 用同源的真实旧构建驱动旧标签，其文档及资源来自旧 dist，API 仍共用模拟。
if (legacyDist) await test('新旧构建混跑：清掉旧登录，旧写入不能拿 B 的令牌重试', async ({ context, calls, overrides }) => {
  const old = await context.newPage()
  const next = await context.newPage()
  await old.route(base + '/**', (route) => {
    const pathname = new URL(route.request().url()).pathname
    if (route.request().isNavigationRequest()) return route.fulfill({ path: resolve(legacyDist, 'index.html') })
    if (pathname.startsWith('/assets/')) return route.fulfill({ path: resolve(legacyDist, pathname.slice(1)) })
    return route.fallback()
  })
  const first = deferred()
  const release = deferred()
  const retried = deferred()
  overrides.set('PUT /me/addresses/address-A', async ({ fulfill }) => {
    if (calls.filter(({ endpoint }) => endpoint === '/me/addresses/address-A').length > 1) {
      retried.resolve()
      return fulfill(error('UNAUTHENTICATED'), 401)
    }
    first.resolve()
    await release.promise
    return fulfill(error('TEMPORARY', true), 503)
  })
  try {
    await signIn(old, 'A')
    await seen(old, '测试收货人-A')
    assert.equal(await old.evaluate(() => JSON.parse(localStorage.getItem('vc.buyer.session'))?.user.id), 'A')
    await old.getByRole('button', { name: '设为默认' }).click()
    await first.promise
    const submit = await prepareSignIn(next, 'B')
    const beforeLogin = await next.evaluate(() => [
      localStorage.getItem('vc.buyer.session'),
      localStorage.getItem('vc.buyer.session.v2'),
    ])
    await submit.click()
    await seen(next, '测试收货人-B')
    release.resolve()
    await retried.promise
    const writes = calls.filter(({ endpoint }) => endpoint === '/me/addresses/address-A')
    console.log('  混版写入请求所用身份:', JSON.stringify(writes.map(({ auth }) => auth ?? '匿名')))
    assert.deepEqual(writes.map(({ auth }) => auth), ['A', undefined])
    assert.deepEqual(beforeLogin, [null, null])
    assert.equal(await next.evaluate(() => localStorage.getItem('vc.buyer.session')), null)
    await next.reload()
    await seen(next, '测试收货人-B')
  } finally {
    release.resolve()
  }
})

await browser.close()
process.exitCode = failed ? 1 : 0
