import { strict as assert } from 'node:assert'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { join } from 'node:path'
import { createRequire } from 'node:module'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { createHmac, randomInt, randomUUID } from 'node:crypto'
import { chromium } from 'playwright-core'
import { verifyGateways } from './compose.mjs'
import { verifyOrderJourney } from './order-journey.mjs'
import { inspectPages } from './page-inventory.mjs'
import { startPreferenceFixture, verifyPreferenceJourney } from './preference-journey.mjs'

// 独立的内存库和合成账号。测试连接实际打包后的 Java 服务，以及三个生产构建。
const root = fileURLToPath(new URL('../../', import.meta.url))
const java = process.env.JAVA_HOME ? join(process.env.JAVA_HOME, 'bin', process.platform === 'win32' ? 'java.exe' : 'java') : 'java'
const compose = process.argv.includes('--compose')
const withAgent = process.argv.includes('--agent')
if (withAgent && compose) throw Error('本地模型夹具需要独立启动 Java 进程')
const fixture = withAgent ? await startPreferenceFixture() : undefined
const ports = {buyer: 18080, merchant: 18081, admin: 18082}
const runNumber = String(randomInt(1_000_000)).padStart(6, '0')
const employeePhone = `13951${runNumber}`
const sessionPhone = `13952${runNumber}`
const probe = compose ? undefined : spawn(java, ['-jar', 'target/cartpilot-1.0.0.jar', '--server.port=0'], {
  cwd: root, windowsHide: true, env: { ...process.env, CARTPILOT_DB: 'jdbc:h2:mem:browser;DATABASE_TO_LOWER=TRUE', CARTPILOT_DEV_SMS: 'true', CARTPILOT_MERCHANT_PASSWORD: 'local-merchant', CARTPILOT_ADMIN_PASSWORD: 'local-ops', CARTPILOT_ADMIN_TOTP_SECRET: 'GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ', MODEL_BASE_URL: fixture?.url ?? '', MODEL_API_KEY: fixture ? 'local-test' : '', MODEL_NAME: fixture ? 'browser-fixture' : '' }, stdio: ['ignore', 'pipe', 'inherit'],
})
let timer, browser
const servers = []
try {
  const port = compose ? 18100 : await new Promise((resolve,reject) => {
    timer=setTimeout(()=>reject(Error('Java startup timed out')),60000)
    probe.on('error',reject); probe.on('exit',code=>reject(Error(`Java exited ${code}`)))
    probe.stdout.on('data',b=>{const port=/Tomcat started on port (\d+)/.exec(b.toString());if(port)resolve(port[1])})
  }); clearTimeout(timer)
  const api=`http://127.0.0.1:${port}`
  async function request(side,path,body) {
    const response=await fetch(`${api}/api/${side}/v1${path}`, {method:body?'POST':'GET', headers:{'Content-Type':'application/json','Idempotency-Key':randomUUID()},body:body?JSON.stringify(body):undefined})
    assert.ok(response.ok,`${side}${path} HTTP ${response.status}`);return response.json()
  }
  const sms=await request('buyer','/auth/sms-codes',{phone:sessionPhone,scene:'login'})
  const buyer=await request('buyer','/auth/sessions',{phone:sessionPhone,sms_code:sms.dev_code})
  const captcha=await request('merchant','/auth/captcha');const captcha_code=Buffer.from(captcha.image.split(',')[1],'base64').toString().match(/>(\d{6})</)[1]
  const merchant=await request('merchant','/auth/sessions',{account:'merchant',password:'local-merchant',captcha_id:captcha.captcha_id,captcha_code})
  const ts=Buffer.alloc(8);ts.writeBigUInt64BE(BigInt(Math.floor(Date.now()/30000)));const mac=createHmac('sha1','12345678901234567890').update(ts).digest();const otp=String((mac.readUInt32BE(mac.at(-1)&15)&0x7fffffff)%1000000).padStart(6,'0')
  const admin=await request('admin','/auth/sessions',{username:'admin',password:'local-ops',totp:otp})
  browser=await chromium.launch({
    ...(process.env.CARTPILOT_BROWSER_EXECUTABLE ? {executablePath:process.env.CARTPILOT_BROWSER_EXECUTABLE} : {channel:process.env.CARTPILOT_BROWSER || 'msedge'}),
    headless:true,
  })
  const sides=[['buyer','vc.buyer.session.v2',JSON.stringify(buyer),'/p/P1001','/products/P1001','旅行三件套'],['merchant','vc.merchant.token',merchant.session.access_token,'/inventory','/inventory','库存'],['admin','vc.admin.token',admin.access_token,'/','/dashboard/realtime','今日 GMV']]
  const gatewayEnvironment = { VC_E2E_JAVA_LOGISTICS: true, VC_E2E_SPU: 'P1001', buyerPhone: `13953${runNumber}` }
  for (const [side,storedKey,storedValue,route,endpoint,label] of sides) {
    let origin = `http://127.0.0.1:${ports[side]}`
    if (!compose) {
      const app = new URL(`../apps/${side}/`, import.meta.url)
      const req = createRequire(new URL('package.json', app))
      const {preview} = await import(pathToFileURL(req.resolve('vite')).href)
      const server = await preview({root:fileURLToPath(app), configFile:false, preview:{host:'127.0.0.1', port:0, proxy:{'/api':api}}})
      servers.push(server)
      origin = `http://127.0.0.1:${server.httpServer.address().port}`
    }
    gatewayEnvironment[`VC_E2E_${side.toUpperCase()}_URL`] = origin
    gatewayEnvironment[`VC_E2E_${side.toUpperCase()}_STATE`] = { cookies: [], origins: [{ origin, localStorage: [{name:storedKey,value:storedValue}] }] }
    const context=await browser.newContext();try{
      await context.addInitScript(([key,value])=>localStorage.setItem(key,value),[storedKey,storedValue]);const page=await context.newPage();const errors=[];page.on('pageerror',e=>errors.push(e.message))
      const failedRequests = []
      page.on('requestfailed', request => failedRequests.push(`${new URL(request.url()).pathname} ${request.failure()?.errorText}`))
      try {
        const [response] = await Promise.all([
          page.waitForResponse(r=>new URL(r.url()).pathname===`/api/${side}/v1${endpoint}`),
          page.goto(`${origin}${route}`, {waitUntil:'domcontentloaded'}),
        ])
        assert.equal(response.status(),200)
      } catch (error) {
        console.error(side, route, '加载失败', {errors, failedRequests})
        throw error
      }
      await page.getByText(label,{exact:false}).first().waitFor();assert.deepEqual(errors,[]);console.log(`${side}: Java login + ${route} + ${endpoint} OK`)
      if (side === 'merchant') {
        await page.goto(`${origin}/shop/settings?tab=staff`)
        await page.getByRole('button', {name: '添加员工'}).click({timeout:5000}).catch(async error => {console.error('settings page', new URL(page.url()).pathname, (await page.locator('body').innerText()).slice(0,1500), errors); throw error})
        const invite = page.getByRole('dialog')
        await invite.getByLabel('手机号').fill(employeePhone)
        await invite.getByLabel('姓名').fill('浏览器验收员工')
        await invite.getByRole('button', {name: /^添\s*加$/}).click()
        const code = await page.getByRole('textbox', {name:'员工激活码', exact:true}).inputValue()
        assert.ok(code.length >= 32)
        const employee = await browser.newContext()
        try {
          const login = await employee.newPage()
          await login.goto(`${origin}/login`)
          await login.getByRole('button', {name: '受邀员工激活账号'}).click()
          const dialog = login.getByRole('dialog')
          await dialog.getByLabel('受邀手机号').fill(employeePhone)
          await dialog.getByLabel('店主提供的激活码').fill(code)
          await dialog.getByLabel('新密码').fill('LocalTeamBrowser123')
          const activated = login.waitForResponse(r => new URL(r.url()).pathname.endsWith('/auth/activation'))
          await dialog.getByRole('button', {name: /^激\s*活$/}).click()
          assert.equal((await activated).status(), 204)
          await dialog.waitFor({state:'hidden'})
          assert.equal(await login.getByPlaceholder('账号或手机号').inputValue(), employeePhone)
          assert.ok(Number(await login.getByPlaceholder('右侧验证码').getAttribute('maxlength')) >= 6)
          await login.getByLabel('密码',{exact:true}).fill('LocalTeamBrowser123')
          const image = await login.getByRole('img',{name:'验证码',exact:true}).getAttribute('src')
          const digits = Buffer.from(image.split(',')[1],'base64').toString().match(/>(\d{6})</)[1]
          await login.getByPlaceholder('右侧验证码').fill(digits)
          const shopSession = login.waitForResponse(r=>new URL(r.url()).pathname.endsWith('/auth/sessions/shop') && r.request().method()==='POST')
          await login.getByRole('button',{name:/^登\s*录$/}).click()
          assert.equal((await shopSession).status(),200)
          await login.waitForURL(url=>url.pathname!=='/login')
          await login.getByText('实时提醒已连接',{exact:true}).waitFor()
          console.log('merchant: invitation, employee activation, sign-in and scoped shop session through the UI OK')
        } finally { await employee.close() }
      }
    }finally{await context.close()}
  }
  if (fixture) await verifyPreferenceJourney(browser, gatewayEnvironment, fixture)
  await verifyGateways({ env: gatewayEnvironment, browser })
  await verifyOrderJourney(browser, gatewayEnvironment)
  if (process.argv.includes('--pages')) await inspectPages(browser, gatewayEnvironment)
} finally {clearTimeout(timer);if(browser)await browser.close();for(const server of servers)await server.close();if(probe && probe.exitCode===null){const ended=once(probe,'exit');probe.kill();await ended}if(fixture)await fixture.close()}
