import { Buffer } from 'node:buffer'
import { Hono } from 'hono'
import { expect, it } from 'vitest'
import { errorBody, Fail, idempotent } from '../http'
import { currentShop } from '../store/merchant-extra'
import { merchantRoutes } from './merchant'

it('上传重放校验身份、店铺、内容和 MIME，成功对象只写一次', async () => {
  const app = new Hono()
  app.use('/api/*', idempotent)
  app.route('/api/merchant/v1', merchantRoutes)
  app.onError((error, c) => {
    if (error instanceof Fail) return c.json(errorBody(error, 'test'), error.status)
    throw error
  })
  const owner = 'm-roamix-owner'
  const operator = 'm-roamix-ops'
  currentShop.set(owner, 's-roamix')
  currentShop.set(operator, 's-roamix')
  const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a5c8AAAAASUVORK5CYII=', 'base64')
  const reserve = () => app.request('/api/merchant/v1/uploads/presign', {
    method: 'POST',
    headers: { Authorization: 'Bearer demo-merchant-' + owner, 'Idempotency-Key': 'r', 'Content-Type': 'application/json' },
    body: JSON.stringify({ content_type: 'image/png', size: png.length }),
  })
  try {
    const response = await reserve()
    expect(response.status).toBe(201)
    const { upload_url, url } = await response.json() as { upload_url: string; url: string }
    expect(await (await reserve()).json()).toMatchObject({ upload_url, url })
    const put = (key: string, staff = owner, mime = 'image/png', bytes = png) => app.request(upload_url, {
      method: 'PUT', headers: { Authorization: 'Bearer demo-merchant-' + staff, 'Idempotency-Key': key, 'Content-Type': mime }, body: bytes,
    })
    expect((await put('')).status).toBe(400)
    expect((await put('write', operator)).status).toBe(404)
    expect((await put('write')).status).toBe(201)
    expect((await put('write')).status).toBe(201)
    expect((await put('write', owner, 'image/jpeg')).status).toBe(409)
    const changed = Buffer.from(png)
    changed[changed.length - 1] ^= 1
    expect((await put('write', owner, 'image/png', changed)).status).toBe(409)
    expect((await put('other')).status).toBe(409)
    expect(Buffer.from(await (await app.request(url)).arrayBuffer())).toEqual(png)
    currentShop.set(owner, 's-sonic')
    expect((await put('write')).status).toBe(404)
  } finally {
    currentShop.delete(owner)
    currentShop.delete(operator)
  }
})
