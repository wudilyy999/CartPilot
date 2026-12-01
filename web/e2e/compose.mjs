import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'
import { pathToFileURL } from 'node:url'

export async function verifyGateways({ env = process.env, browser: existingBrowser } = {}) {
  const browser = existingBrowser ?? await chromium.launch({ channel: env.VC_BROWSER_CHANNEL || 'chrome', headless: true })
  const failures = []

  async function check(side, port, callback) {
    const base = env['VC_E2E_' + side.toUpperCase() + '_URL'] || 'http://127.0.0.1:' + port
    const storageState = env['VC_E2E_' + side.toUpperCase() + '_STATE']
    assert.ok(storageState, side + ' 缺少专用验收账号的浏览器会话文件')
    const context = await browser.newContext({ baseURL: base, storageState })
    try {
      const page = await context.newPage()
      page.on('pageerror', error => failures.push(side + ' ' + error.message))
      const api = async (path, action, expectedQuery = {}) => {
        const [response] = await Promise.all([
          page.waitForResponse(r => {
            const url = new URL(r.url())
            return url.origin === new URL(base).origin && url.pathname === '/api/' + side + '/v1' + path && Object.entries(expectedQuery).every(([k, v]) => url.searchParams.get(k) === v)
          }),
          action(),
        ])
        assert.equal(response.status(), 200, side + ' ' + path)
        assert.match(response.headers()['content-type'], /application\/json/)
        return response.json()
      }
      await callback(page, api)
      console.log(side + ' 浏览器页面、操作和同源平台 API 核对通过')
    } catch (error) {
      console.error(side + ' 浏览器验收失败', error.message)
      failures.push(side + ' ' + error.message)
    } finally {
      await context.close()
    }
  }

  try {
    await check('buyer', 18080, async (page, api) => {
      const id = env.VC_E2E_SPU
      assert.match(id || '', /^[A-Za-z0-9_-]+$/)
      const detail = await api('/products/' + id, () => page.goto('/p/' + id))
      await page.getByRole('heading', { name: detail.title, exact: true }).waitFor()
      await api('/cart', () => page.goto('/cart'))
      await page.getByRole('heading', { name: '购物车', exact: true }).waitFor()
      await api('/orders', () => page.goto('/orders'))
      await api('/orders', () => page.getByRole('tab', { name: '待付款', exact: true }).click(), {status: 'pending_payment'})
    })
    await check('merchant', 18081, async (page, api) => {
      await api('/finance/ledger', () => page.goto('/finance'))
      await page.getByRole('heading', { name: '资金', exact: true }).waitFor()
      const data = await api('/finance/statements', () => page.getByText('结算单', { exact: true }).first().click())
      assert.ok(Array.isArray(data.items))
      const ranking = await api('/data/product-ranking', () => page.goto('/data'))
      assert.ok(Array.isArray(ranking.items))
    })
    await check('admin', 18082, async (page, api) => {
      const data = await api('/finance/withdrawals', () => page.goto('/finance/withdrawals'))
      assert.ok(Array.isArray(data.items))
      await page.getByRole('heading', { name: /提现/ }).first().waitFor()
      await api('/ops/mq/dead-letters', () => page.goto('/ops/messages'))
      const categories = await api('/categories', () => page.goto('/categories'))
      assert.ok(Array.isArray(categories.items))
      const runs = await api('/ai/runs', () => page.goto('/ai/runs'))
      assert.ok(Array.isArray(runs.items))
      const suites = await api('/ai/eval-suites', () => page.goto('/ai/evals'))
      assert.ok(Array.isArray(suites.items))
    })
    assert.deepEqual(failures, [])
  } finally {
    if (!existingBrowser) await browser.close()
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) await verifyGateways()
