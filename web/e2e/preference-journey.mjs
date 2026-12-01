import { createServer } from 'node:http'
import { once } from 'node:events'
import assert from 'node:assert/strict'

// 回环协议夹具。仅回应这一个用例，用来核对 SDK 工具调用与真实页面状态。
export async function startPreferenceFixture() {
  const calls = []
  const quote = '我偏好无糖饮品'
  const server = createServer(async (request, response) => {
    if (request.method !== 'POST' || request.url !== '/v1/chat/completions') {
      response.writeHead(404).end()
      return
    }
    try {
      const chunks = []
      for await (const part of request) chunks.push(part)
      const body = JSON.parse(Buffer.concat(chunks).toString('utf8'))
      const lastMessage = body.messages.at(-1)
      const finished = lastMessage.role === 'tool'
      assert.ok(body.messages.some(message => message.role === 'user' && JSON.stringify(message.content).includes(quote)))
      const message = finished ? {role:'assistant',content:'已保存无糖饮品偏好。'} : {
        role:'assistant', content:null,
        tool_calls:[{id:'memory1', type:'function', function:{name:'remember_preference',arguments:JSON.stringify({quote})}}],
      }
      calls.push(finished ? 'tool-result' : 'model-request')
      response.writeHead(200, {'Content-Type':'application/json'}).end(JSON.stringify({
        id:'browser-local', object:'chat.completion', model:'browser-fixture', created:1,
        choices:[{index:0,message,finish_reason:finished ? 'stop' : 'tool_calls'}],
        usage:{prompt_tokens:12,completion_tokens:5,total_tokens:17},
      }))
    } catch { response.writeHead(422).end() }
  })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  return {url:`http://127.0.0.1:${server.address().port}/v1`, calls, quote,
    close:() => new Promise(resolve => {server.close(resolve);server.closeAllConnections()})}
}

export async function verifyPreferenceJourney(browser, env, fixture) {
  const context=await browser.newContext({baseURL:env.VC_E2E_BUYER_URL,storageState:env.VC_E2E_BUYER_STATE})
  try {
    const page=await context.newPage()
    await page.goto('/assistant', {waitUntil:'domcontentloaded'})
    await page.getByRole('textbox',{name:'给助手发消息'}).fill(`请记住：${fixture.quote}`)
    await page.getByRole('button',{name:'发送',exact:true}).click()
    await page.getByText('已保存无糖饮品偏好。',{exact:true}).first().waitFor({timeout:10000}).catch(async error => { console.error('本地助手回放', fixture.calls, new URL(page.url()).pathname, (await page.locator('body').innerText()).slice(-1200)); throw error })
    await page.getByText('已保存的偏好',{exact:true}).click()
    const panel=page.locator('details').filter({has:page.getByText('已保存的偏好',{exact:true})})
    await panel.getByText(fixture.quote,{exact:true}).waitFor()
    await panel.getByRole('button',{name:'删除偏好'}).click()
    await panel.getByRole('button',{name:'保留',exact:true}).click()
    await panel.getByText(fixture.quote,{exact:true}).waitFor()
    await panel.getByRole('button',{name:'删除偏好'}).click()
    const [deletion]=await Promise.all([
      page.waitForResponse(r=>r.request().method()==='DELETE' && new URL(r.url()).pathname.includes('/agent/memories/')),
      panel.getByRole('button',{name:'确认删除'}).click(),
    ])
    assert.equal(deletion.status(),204)
    await page.reload({waitUntil:'domcontentloaded'})
    await page.getByText('已保存的偏好',{exact:true}).click()
    await panel.getByText('还没有保存的偏好。',{exact:true}).waitFor()
    assert.deepEqual(fixture.calls,['model-request','tool-result'])
    console.log('买家在浏览器发起会话，经 AgentScope 工具保存一条偏好、保留一次、删除并重载核对')
  } finally { await context.close() }
}
