import assert from 'node:assert/strict'
import { readFile, mkdir, writeFile } from 'node:fs/promises'
import { setTimeout as delay } from 'node:timers/promises'

// 只读页面巡检。需要订单号、会话号等业务参数的路由由各自的业务旅程覆盖。
export async function inspectPages(browser, env) {
  const reports = []
  for (const side of ['buyer', 'merchant', 'admin']) {
    const source = await readFile(new URL(`../apps/${side}/src/routeTree.gen.ts`, import.meta.url), 'utf8')
    const routeTypes = source.split('export interface FileRoutesByTo {')[1].split('}')[0]
    const routes = Array.from(routeTypes.matchAll(/'([^']+)'/g), match => match[1])
    const paths = routes.filter(path => !path.includes('$') && !['/login', '/register', '/forgot', '/onboarding'].includes(path))
    const context = await browser.newContext({baseURL:env[`VC_E2E_${side.toUpperCase()}_URL`], storageState:env[`VC_E2E_${side.toUpperCase()}_STATE`]})
    try {
      for (const path of paths) {
        const page = await context.newPage()
        const failures = new Set()
        const observed = new Set()
        const pending = new Set()
        let lastChange = Date.now()
        function relevant(req) {
          const route = new URL(req.url()).pathname
          return route.startsWith('/api/') && !/^\/api\/(buyer|merchant)\/v1\/events$/.test(route)
        }
        page.on('pageerror', error => failures.add(error.message))
        page.on('request', req => {if (relevant(req)) {pending.add(req); lastChange=Date.now()}})
        const done = req => {if (pending.delete(req)) lastChange=Date.now()}
        page.on('requestfinished', done)
        page.on('requestfailed', done)
        page.on('response', res => {
          if (!relevant(res.request())) return
          const key = `${res.status()} ${new URL(res.url()).pathname}`
          observed.add(key)
          if (res.status() >= 400) failures.add(key)
        })
        try {
          await page.goto(path, {waitUntil:'domcontentloaded',timeout:30000})
          await page.waitForFunction(() => document.querySelector('#root')?.textContent?.trim().length > 0, undefined, {timeout:10000})
          const until = Date.now()+10000
          while (Date.now()<until && (pending.size || Date.now()-lastChange<500)) await delay(80)
          if (pending.size) failures.add('页面请求未完成')
          const text = await page.locator('body').innerText()
          const error = text.match(/没有访问权限|商家中心没能打开|Invalid time value|Cannot read properties[^\n]*|Something went wrong/)
          if (error) failures.add(error[0])
          if (new URL(page.url()).pathname === '/login') failures.add('意外回到登录页')
        } catch (error) { failures.add(error.message.split('\n')[0]) }
        finally { await page.close() }
        reports.push({side,path,requests:[...observed],errors:[...failures]})
        if (failures.size) console.log(side, path, [...failures].join(', '))
      }
    } finally {await context.close()}
  }
  const directory = new URL('../../target/acceptance/',import.meta.url)
  await mkdir(directory,{recursive:true})
  await writeFile(new URL('frontend-routes.json',directory),JSON.stringify(reports,null,2))
  console.log(`页面巡检 ${reports.length} 个入口，${reports.filter(row=>row.errors.length).length} 个入口存在异常`)
  assert.ok(reports.every(row=>row.errors.length===0),'见 frontend-routes.json')
}
