// node --test scripts/loadtest/observe_buyer_notice.test.cjs
const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { setTimeout: delay } = require('node:timers/promises')
const { test } = require('node:test')
const { createRequire } = require('node:module')
const { chromium } = createRequire(path.resolve(__dirname, '../../web/package.json'))('playwright-core')
const { armObserver, observe } = require('./observe_buyer_notice.cjs')

async function exerciseDOM() {
  const list = document.querySelector('.b-messages')
  const row = document.querySelector('button')
  const body = row.querySelector('.b-muted')
  const check = (condition, name) => {
    if (!condition) throw new Error(name)
  }
  const pause = () => new Promise(resolve => setTimeout(resolve, 250))
  const unseen = async name => {
    await pause()
    check(!window.__vcNoticeSeen, name)
  }
  while (!document.hasFocus() || document.visibilityState !== 'visible') await pause()
  check(!armObserver('O123'), '加载中误发 ready')
  list.dataset.loadedType = 'trade'
  check(!armObserver('O123'), '错误筛选误发 ready')
  list.dataset.loadedType = 'assistant'
  row.style.marginTop = '200vh'
  let baselineError
  try { armObserver('O123') } catch (error) { baselineError = error.message }
  check(baselineError === '触发前已经存在此订单的消息', '遗漏屏外旧消息')

  row.style.marginTop = ''
  body.textContent = '订单 O1234 物流异常'
  check(armObserver('O123'), '阴性基线未就绪')
  await unseen('误匹配相似订单号或标题')
  row.dataset.messageType = 'trade'
  body.textContent = '订单 O123 物流异常'
  await unseen('误匹配其他消息类型')
  row.dataset.messageType = 'assistant'
  row.removeAttribute('data-message-id')
  await unseen('缺少真实消息 ID')
  row.dataset.messageId = '90071992547409931'
  list.dataset.loadedType = 'all'
  await unseen('观察期间切换筛选')
  list.dataset.loadedType = 'assistant'
  row.style.marginTop = '200vh'
  await unseen('视口外仍有布局矩形')
  row.style.marginTop = ''
  list.style.opacity = '0'
  await unseen('透明祖先仍占据布局')
  list.style.opacity = ''
  const cover = document.createElement('div')
  cover.style.cssText = 'position:fixed;inset:0;background:white;z-index:10;pointer-events:none'
  document.body.append(cover)
  await unseen('正文被遮挡')

  // 单页夹具注入后台状态，保留真实 Chrome 的布局、裁剪和绘制。
  Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' })
  cover.remove()
  document.dispatchEvent(new Event('visibilitychange'))
  await unseen('后台文档误计时')
  delete document.visibilityState
  Object.defineProperty(document, 'hasFocus', { configurable: true, value: () => false })
  document.dispatchEvent(new Event('visibilitychange'))
  await unseen('失焦文档误计时')
  const start = Date.now()
  delete document.hasFocus
  window.dispatchEvent(new Event('focus'))
  const deadline = performance.now() + 3000
  while (!window.__vcNoticeSeen && performance.now() < deadline) await pause()
  const seen = window.__vcNoticeSeen
  check(seen?.message_id === row.dataset.messageId, '首屏可见后未记录原始消息 ID')
  check(start <= seen.seen_unix_ms && seen.seen_unix_ms <= Date.now(), '首现时间越界')
  row.dataset.messageId = 'second'
  await pause()
  check(window.__vcNoticeSeen === seen, '首次命中被覆盖')
}

const markup = `<div class="b-messages"><button class="b-message" data-message-type="assistant" data-message-id="9">
  <span class="b-message__body"><strong>标题 O123</strong> <span class="b-muted">订单 O123 物流异常</span></span>
</button></div>`
const fixture = `<!doctype html><meta charset="utf-8"><title>买家观察器离线测试</title>
${markup}<pre id="result">等待前台验证</pre><script>${armObserver.toString()}
(${exerciseDOM.toString()})().then(() => result.textContent = 'PASS', e => result.textContent = 'FAIL ' + e.message)
</script>`

test('Chrome 离线验证渲染基线、身份和前台首屏可见性', async t => {
  const browser = await chromium.launch({ channel: 'chrome' })
  t.after(() => browser.close())
  const page = await browser.newPage()
  await page.bringToFront()
  await page.setContent(fixture)
  await page.waitForFunction(() => /^(PASS|FAIL)/.test(document.querySelector('#result').textContent))
  assert.equal(await page.locator('#result').textContent(), 'PASS')
})

test('私有输入缺少期限或期限非法时拒绝就绪', async t => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'notice-input-'))
  t.after(() => fs.rmSync(dir, { recursive: true }))
  for (const timeout_s of [undefined, 0, -1, '30']) {
    fs.writeFileSync(path.join(dir, 'browser-input.json'), JSON.stringify({
      order_no: 'O123', session: { access_token: 'offline', user: { id: '7' } }, timeout_s,
    }))
    await assert.rejects(observe(dir, 'http://localhost'), /timeout_s/)
    assert.ok(!fs.existsSync(path.join(dir, 'browser-ready')))
  }
})

test('文件交接使用剩余期限，独占 ready 并原子发布首现回执', async t => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'notice-files-'))
  t.after(() => fs.rmSync(dir, { recursive: true }))
  const ready = path.join(dir, 'browser-ready')
  const seen = path.join(dir, 'browser-seen.json')
  const session = { access_token: 'offline', user: { id: '7' } }
  const input = path.join(dir, 'browser-input.json')
  const manifest = { order_no: 'O123', timeout_s: 0.01, session }
  fs.writeFileSync(input, JSON.stringify(manifest))
  let baselineBudget
  let loads = 0
  let seenTime
  // 这里只验证 Node 侧交接与期限；可见性由上面的真实浏览器用例覆盖。
  const page = {
    context: () => ({ newCDPSession: async () => ({ send: async () => {} }) }),
    bringToFront: async () => {},
    goto: async url => {
      assert.equal(url, 'http://localhost/messages?type=assistant')
      loads++
      await delay(20)
    },
    waitForFunction: async (fn, order, { timeout }) => {
      if (fn === armObserver) {
        assert.equal(order, 'O123')
        baselineBudget = timeout
        await delay(20)
        return
      }
      assert.ok(timeout > 0 && timeout < baselineBudget && baselineBudget <= 2000)
      assert.ok(fs.existsSync(ready))
      seenTime = Date.now()
      return { jsonValue: async () => ({ message_id: '90071992547409931', seen_unix_ms: seenTime }) }
    },
  }
  t.mock.method(chromium, 'launch', async () => ({
    newPage: async ({ storageState }) => {
      assert.deepEqual(JSON.parse(storageState.origins[0].localStorage[0].value), session)
      return page
    },
    close: async () => {},
  }))
  const run = () => observe(dir, 'http://localhost')
  await assert.rejects(run, /观察超时/)
  assert.ok(!fs.existsSync(ready))
  fs.writeFileSync(input, JSON.stringify({ ...manifest, timeout_s: 2 }))

  const link = fs.linkSync
  t.mock.method(fs, 'linkSync', (temp, dest) => {
    assert.equal(dest, seen)
    assert.deepEqual(JSON.parse(fs.readFileSync(temp)), {
      order_no: 'O123', message_id: '90071992547409931', seen_unix_ms: seenTime,
    })
    link(temp, dest)
  })
  await run()
  assert.equal(loads, 2)
  assert.equal(fs.statSync(seen).mode & 0o777, 0o600)
  assert.ok(seenTime >= Number(fs.readFileSync(ready)))
  const first = fs.readFileSync(seen, 'utf8')
  await assert.rejects(run, { code: 'EEXIST' })
  fs.unlinkSync(ready)
  await assert.rejects(run, { code: 'EEXIST' })
  assert.equal(fs.readFileSync(seen, 'utf8'), first)
  assert.ok(!fs.existsSync(path.join(dir, 'browser-seen.tmp')))
})

test('真实 Chrome 与私有回执按 ready、显示、seen 顺序对接', async t => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'notice-roundtrip-'))
  t.after(() => fs.rmSync(dir, { recursive: true }))
  const ready = path.join(dir, 'browser-ready')
  const server = require('node:http').createServer((req, res) => {
    if (req.url === '/messages?type=assistant') {
      res.setHeader('Content-Type', 'text/html; charset=utf-8')
      res.end(`<div class="b-messages" data-loaded-type="assistant"></div><script>
        const refresh = setInterval(async () => {
          if ((await fetch('/ready')).status !== 200) return
          clearInterval(refresh)
          document.querySelector('.b-messages').innerHTML =
            '<button class="b-message" data-message-type="assistant" data-message-id="90071992547409931"><span class="b-message__body"><span class="b-muted">订单 O123 物流异常</span></span></button>'
        }, 80)
      </script>`)
    } else {
      res.writeHead(req.url === '/ready' && fs.existsSync(ready) ? 200 : 404).end()
    }
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => new Promise(resolve => server.close(resolve)))
  fs.writeFileSync(path.join(dir, 'browser-input.json'), JSON.stringify({
    order_no: 'O123', session: { access_token: 'offline', user: { id: '7' } }, timeout_s: 12,
  }))
  await observe(dir, 'http://127.0.0.1:' + server.address().port)
  const seen = JSON.parse(fs.readFileSync(path.join(dir, 'browser-seen.json')))
  assert.equal(seen.order_no, 'O123')
  assert.equal(seen.message_id, '90071992547409931')
  assert.ok(seen.seen_unix_ms >= Number(fs.readFileSync(ready)) && seen.seen_unix_ms <= Date.now())
})
