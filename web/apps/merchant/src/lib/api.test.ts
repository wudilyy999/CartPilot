import { afterEach, expect, it, vi } from 'vitest'
import { download, session, uploadImage } from './api'

afterEach(() => {
  session.clear()
  vi.unstubAllGlobals()
})

it.each([
  ['https://objects.example/upload', false],
  ['/api/merchant/v1/uploads/objects/sample', true],
])('keeps the merchant token scoped to the merchant API for %s', async (uploadUrl, authenticated) => {
  session.set('merchant-test-token')
  const presign = { upload_url: uploadUrl, url: uploadUrl, headers: { 'Content-Type': 'image/png' } }
  const fetcher = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(presign))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))
  vi.stubGlobal('fetch', fetcher)

  await expect(uploadImage(new File(['test'], 'test.png', { type: 'image/png' }))).resolves.toBe(uploadUrl)
  const options = fetcher.mock.calls[1][1]
  const headers = new Headers(options?.headers)
  expect(headers.get('Content-Type')).toBe('image/png')
  expect(headers.get('Authorization')).toBe(authenticated ? 'Bearer merchant-test-token' : null)
  expect(headers.has('Idempotency-Key')).toBe(authenticated)
  expect(options?.credentials).toBe(authenticated ? 'same-origin' : 'omit')
})

it('omits merchant credentials when downloading an external object', async () => {
  session.set('merchant-test-token')
  const fetcher = vi.fn<typeof fetch>().mockResolvedValue(Response.json({ message: '文件不存在' }, { status: 404 }))
  vi.stubGlobal('fetch', fetcher)

  const url = 'https://objects.example/report'
  await expect(download(url)).rejects.toThrow('文件不存在')
  expect(fetcher).toHaveBeenCalledWith(url, { credentials: 'omit' })
})
