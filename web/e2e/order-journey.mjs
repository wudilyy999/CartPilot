import assert from 'node:assert/strict'

// 在独立的本地演示库下运行。通过页面填写的收货人和手机号均为合成数据。
export async function verifyOrderJourney(browser, env) {
  const contexts = []
  const pages = []
  const errors = []
  async function open(side) {
    const context = await browser.newContext({
      baseURL: env[`VC_E2E_${side}_URL`],
      storageState: side === 'BUYER' ? undefined : env[`VC_E2E_${side}_STATE`],
    })
    contexts.push(context)
    const page = await context.newPage()
    pages.push(page)
    page.setDefaultTimeout(12000)
    page.setDefaultNavigationTimeout(30000)
    page.on('pageerror', e => errors.push(`${side} ${e.message}`))
    page.on('response', response => {
      if (response.url().includes('/api/') && response.status() >= 400) errors.push(`${side} ${new URL(response.url()).pathname} ${response.status()}`)
    })
    return page
  }
  try {
    const buyer = await open('BUYER')
    await buyer.goto('/login')
    await buyer.getByRole('button', {name:'验证码登录'}).click()
    await buyer.getByLabel('手机号').fill(env.buyerPhone)
    await buyer.getByRole('button', {name:'获取验证码'}).click()
    const sms = await buyer.getByText(/模拟短信：验证码 \d+/).innerText()
    await buyer.getByLabel('验证码', {exact:true}).fill(sms.match(/\d{6}/)[0])
    await buyer.getByRole('checkbox').check()
    await buyer.getByRole('button', {name:'登录',exact:true}).click()
    await buyer.waitForURL(url => url.pathname !== '/login')
    await buyer.goto('/me/addresses')
    await buyer.getByRole('button', {name:'新增地址'}).first().click()
    const address = buyer.getByRole('dialog')
    await address.getByLabel('收货人').fill('合成买家')
    await address.getByLabel('手机号').fill(env.buyerPhone)
    await address.getByLabel('所在地区').fill('上海市 徐汇区')
    await address.getByLabel('详细地址').fill('验收样本街道一号')
    await address.getByRole('button',{name:'保存'}).click()
    await address.waitFor({state:'hidden'})
    await buyer.goto('/p/P1001')
    await Promise.all([buyer.waitForResponse(r=>r.url().endsWith('/cart/items') && r.request().method()==='POST' && r.ok()),buyer.getByRole('button',{name:'加入购物车'}).click()])
    await buyer.goto('/cart')
    await buyer.getByRole('button',{name:/去结算/}).click()
    await buyer.getByRole('button',{name:'提交订单'}).click()
    const merchant = await open('MERCHANT')
    await merchant.goto('/orders')
    await merchant.getByText('实时提醒已连接', {exact:true}).waitFor()
    await buyer.getByRole('button',{name:'去支付'}).click()
    await buyer.getByRole('heading',{name:'支付成功'}).waitFor()
    await buyer.getByRole('link',{name:'查看订单'}).click()
    await buyer.waitForURL(/\/orders\/[^/?]+$/)
    const orderNo = new URL(buyer.url()).pathname.split('/').at(-1)
    await merchant.getByText('有新订单待发货', {exact:true}).waitFor()
    await merchant.goto(`/orders/${orderNo}`)
    await merchant.getByPlaceholder('例如：买家电话确认改为周末送达').fill('门店内部合成备注')
    await Promise.all([merchant.waitForResponse(r=>r.url().endsWith('/notes') && r.ok()), merchant.getByRole('button',{name:/^添\s*加$/}).click()])
    await merchant.reload()
    await merchant.getByText('门店内部合成备注',{exact:true}).waitFor()
    await merchant.getByRole('button',{name:/^发\s*货$/}).click()
    const shipment = merchant.getByRole('dialog')
    await shipment.getByLabel('承运商').click()
    await merchant.getByRole('option').first().press('Enter')
    await shipment.getByLabel('运单号').fill('SF1234567890')
    await shipment.getByRole('button',{name:'确认发货'}).click()
    await shipment.waitFor({state:'hidden'})
    await buyer.reload()
    await buyer.getByText(/SF1234567890/).first().waitFor()
    assert.ok(!(await buyer.locator('body').innerText()).includes('门店内部合成备注'))
    await buyer.getByRole('button',{name:'确认收货'}).click()
    await buyer.getByRole('dialog').getByRole('button',{name:'确认收货'}).click()
    await buyer.getByText('已完成',{exact:true}).first().waitFor()
    const admin = await open('ADMIN')
    await admin.goto('/orders', {waitUntil:'domcontentloaded'})
    await admin.getByRole('textbox',{name:'订单号',exact:true}).fill(orderNo)
    await admin.getByRole('button',{name:/检\s*索/}).click()
    const row = admin.getByRole('row').filter({hasText:orderNo})
    await row.getByText('已完成',{exact:true}).waitFor()
    assert.ok(!(await row.innerText()).includes(env.buyerPhone))
    assert.deepEqual(errors,[])
    console.log('浏览器同一笔订单通过买家短信登录、地址录入、购物车、模拟支付、商家发货、买家收货、运营查单核对')
  } catch (e) {
    for (const page of pages) console.error(new URL(page.url()).pathname, (await page.locator('body').innerText()).slice(-1400))
    console.error(errors)
    throw e
  } finally { await Promise.all(contexts.map(c => c.close())) }
}
