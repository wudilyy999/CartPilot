import { createServer } from 'node:http'
import { once } from 'node:events'
import assert from 'node:assert/strict'

// 回环协议夹具。仅回应这里的合成用例，用来核对 SDK 工具调用与真实页面状态。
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
      const prompt = body.messages.filter(message => message.role === 'user').at(-1)?.content
      const cart = JSON.stringify(prompt).includes('预览加购一件旅行套装')
      assert.ok(cart || JSON.stringify(prompt).includes(quote))
      const tool = cart ? 'propose_cart' : 'remember_preference'
      const args = cart ? {sku_id:'P1001-S1',quantity:1} : {quote}
      if (finished) {
        const data = JSON.parse(lastMessage.content)
        assert.equal(typeof data, 'object', `${tool} 应返回一次解码即可读取的对象`)
        if (cart) {
          assert.equal(data.kind, 'cart_changes')
          assert.equal(data.status, 'pending')
          assert.equal(data.amount, 1)
        } else {
          assert.equal(data.content, quote)
          assert.ok(data.source_message_id)
        }
      }
      const message = finished ? {role:'assistant',content:cart ? '加购提案已生成，请核对。' : '已保存无糖饮品偏好。'} : {
        role:'assistant', content:null,
        tool_calls:[{id:'call1', type:'function', function:{name:tool,arguments:JSON.stringify(args)}}],
      }
      calls.push(`${tool}/${finished ? 'tool-result' : 'model-request'}`)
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
    assert.deepEqual(fixture.calls,['remember_preference/model-request','remember_preference/tool-result'])
    console.log('买家在浏览器发起会话，经 AgentScope 工具保存一条偏好、保留一次、删除并重载核对')
    await page.getByRole('link',{name:'新对话'}).click()
    await page.waitForURL(url=>url.pathname.replace(/\/$/,'')==='/assistant')
    await page.getByRole('heading',{name:'CartPilot 助手',exact:true}).waitFor()
    await page.getByRole('textbox',{name:'给助手发消息'}).fill('预览加购一件旅行套装')
    await page.getByRole('button',{name:'发送',exact:true}).click()
    const proposal=page.getByRole('region',{name:'对话'}).getByRole('article',{name:'待确认操作：加入购物车'})
    await proposal.getByRole('button',{name:'确认',exact:true}).waitFor()
    const cartPage=await context.newPage()
    async function readCartCount() {
      const [response]=await Promise.all([
        cartPage.waitForResponse(r=>new URL(r.url()).pathname==='/api/buyer/v1/cart'),
        cartPage.goto('/cart',{waitUntil:'domcontentloaded'}),
      ])
      return (await response.json()).summary.selected_count
    }
    assert.equal(await readCartCount(),0)
    await proposal.getByRole('button',{name:'确认',exact:true}).click()
    await proposal.getByText('已执行',{exact:true}).waitFor()
    assert.equal(await readCartCount(),1)
    assert.deepEqual(fixture.calls.slice(2),['propose_cart/model-request','propose_cart/tool-result'])
    console.log('买家助手生成加购提案，另一标签页核对确认前购物车为空，确认后增加一件')
  } finally { await context.close() }
}
