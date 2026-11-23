// 使用正式买家页面与通知流。私有目录须为每轮新建，原始会话仅保存在该目录。
const fs = require('node:fs')
const path = require('node:path')
const { createRequire } = require('node:module')
const { chromium } = createRequire(path.resolve(__dirname, '../../web/package.json'))('playwright-core')

// 在同一次浏览器回调内检查已提交的列表并装好观察器，然后才允许驱动触发订单事件。
function armObserver(orderNo) {
  const list = '.b-messages[data-loaded-type="assistant"]'
  const foreground = () => document.visibilityState === 'visible' && document.hasFocus()
  if (!foreground() || !document.querySelector(list)) return false

  const bodies = () => Array.from(document.querySelectorAll(
    list + ' button.b-message[data-message-type="assistant"] .b-message__body > .b-muted',
  )).filter(body => body.textContent.startsWith('订单 ' + orderNo + ' '))
  // 即使旧消息在屏外，也不能作为本轮事件后的首现。
  if (bodies().length) throw new Error('触发前已经存在此订单的消息')

  // Chrome 的可见性跟踪同时考虑视口、祖先裁剪、透明度与遮挡。
  const tracked = new Set()
  let foregroundSince = performance.now()
  const visibility = new IntersectionObserver(entries => {
    if (!foreground()) return
    for (const entry of entries) {
      if (entry.time < foregroundSince || !entry.isVisible || !entry.intersectionRect.width || !entry.intersectionRect.height) continue
      if (!bodies().includes(entry.target)) continue
      const message_id = entry.target.closest('button').dataset.messageId
      if (!message_id?.trim()) continue
      window.__vcNoticeSeen = { message_id, seen_unix_ms: Math.floor(performance.timeOrigin + entry.time) }
      changes.disconnect()
      visibility.disconnect()
      window.removeEventListener('focus', resetForeground)
      window.removeEventListener('blur', resetForeground)
      document.removeEventListener('visibilitychange', resetForeground)
      return
    }
  }, { trackVisibility: true, delay: 100 })

  function track() {
    const matches = new Set(foreground() ? bodies().filter(body => body.closest('button').dataset.messageId?.trim()) : [])
    for (const body of tracked) {
      if (!matches.has(body)) {
        visibility.unobserve(body)
        tracked.delete(body)
      }
    }
    for (const body of matches) {
      if (!tracked.has(body)) {
        tracked.add(body)
        visibility.observe(body)
      }
    }
  }
  function resetForeground() {
    foregroundSince = performance.now()
    visibility.disconnect()
    visibility.takeRecords()
    tracked.clear()
    track()
  }
  const changes = new MutationObserver(track)
  changes.observe(document.body, {
    childList: true, characterData: true, subtree: true,
    attributeFilter: ['data-loaded-type', 'data-message-type', 'data-message-id'],
  })
  window.addEventListener('focus', resetForeground)
  window.addEventListener('blur', resetForeground)
  document.addEventListener('visibilitychange', resetForeground)
  return true
}

async function observe(directory, url) {
  const { order_no, session, timeout_s } = JSON.parse(fs.readFileSync(path.join(directory, 'browser-input.json'), 'utf8'))
  const origin = new URL(url).origin
  if (!['localhost', '127.0.0.1', '[::1]'].includes(new URL(origin).hostname)) throw new Error('只允许本机验收入口')
  if (typeof order_no !== 'string' || !order_no.trim() || !session?.access_token || !session.user?.id) throw new Error('需要真实买家会话和隔离订单号')
  if (!Number.isFinite(timeout_s) || timeout_s <= 0) throw new Error('timeout_s 必须是正的有限秒数')
  const deadline = performance.now() + timeout_s * 1000
  function remaining() {
    const ms = Math.ceil(deadline - performance.now())
    if (ms <= 0) throw new Error('买家 DOM 观察超时')
    return ms
  }
  const browser = await chromium.launch({ channel: 'chrome', headless: true, timeout: remaining() })
  try {
    const page = await browser.newPage({ storageState: { cookies: [], origins: [{
      origin, localStorage: [{ name: 'vc.buyer.session.v2', value: JSON.stringify(session) }],
    }] } })
    // Playwright 默认模拟页面有焦点，测量时恢复 Chrome 实际的前台状态。
    const cdp = await page.context().newCDPSession(page)
    await cdp.send('Emulation.setFocusEmulationEnabled', { enabled: false })
    await page.goto(origin + '/messages?type=assistant', { waitUntil: 'domcontentloaded', timeout: remaining() })
    await page.bringToFront()
    await page.waitForFunction(armObserver, order_no, { timeout: remaining() })
    const timeout = remaining()
    fs.writeFileSync(path.join(directory, 'browser-ready'), String(Date.now()), { flag: 'wx', mode: 0o600 })
    const result = await page.waitForFunction(() => window.__vcNoticeSeen, undefined, { timeout })
    const seen = { order_no, ...await result.jsonValue() }
    const temp = path.join(directory, 'browser-seen.tmp')
    fs.writeFileSync(temp, JSON.stringify(seen) + '\n', { flag: 'wx', mode: 0o600 })
    try {
      fs.linkSync(temp, path.join(directory, 'browser-seen.json'))
    } finally {
      fs.unlinkSync(temp)
    }
    console.log('已打开的买家消息页显示本次订单的助手提醒')
  } finally {
    await browser.close()
  }
}

module.exports = { armObserver, observe }
if (require.main === module) {
  observe(process.argv[2], process.argv[3]).catch(error => { console.error(error.message); process.exitCode = 1 })
}
