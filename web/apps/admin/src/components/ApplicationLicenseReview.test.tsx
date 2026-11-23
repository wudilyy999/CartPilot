import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, expect, it, vi } from 'vitest'
import { api } from '../lib/api'
import { LicenseReview } from '../routes/_app/merchants/applications'

vi.mock('../lib/api', () => ({ api: vi.fn() }))
vi.mock('./ActionModal', () => ({
  ActionButton: ({ label, buttonProps }: { label: string; buttonProps?: { disabled?: boolean } }) =>
    <button disabled={buttonProps?.disabled}>{label}</button>,
}))

const application: Parameters<typeof LicenseReview>[0]['application'] = {
  id: '7', version: 4, status: 'pending_review',
  entity_type: 'company', entity_name: '示例主体', shop_name: '示例店铺', categories: ['3'],
  credit_code: '', legal_person: '', contact_name: '', contact_phone: '',
  license_images: ['first', 'second'],
}

beforeEach(() => {
  vi.mocked(api).mockReset()
})

it('只有当前版本每一张图片都在浏览器解码后才可通过', async () => {
  vi.mocked(api).mockResolvedValue({ content_type: 'image/png', base64: 'fixture' })
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const review = (version: number) => (
    <QueryClientProvider client={client}>
      <LicenseReview key={version} application={{ ...application, version }} refreshing={false} onDone={() => {}} />
    </QueryClientProvider>
  )
  const view = render(review(4))
  const buttonDisabled = () => screen.getByRole('button', { name: '通过' }).hasAttribute('disabled')
  const imgs = await screen.findAllByRole('img', { name: '营业执照' })
  expect(imgs).toHaveLength(2)
  expect(buttonDisabled()).toBe(true)
  fireEvent.load(imgs[0])
  expect(buttonDisabled()).toBe(true)
  fireEvent.error(imgs[1])
  expect(buttonDisabled()).toBe(true)
  expect(screen.getByRole('alert').textContent).toContain('重新上传')
  fireEvent.load(imgs[1])
  expect(buttonDisabled()).toBe(false)
  view.rerender(review(5))
  expect(buttonDisabled()).toBe(true)
  await waitFor(() => expect(api).toHaveBeenCalledWith('/merchants/applications/7/licenses/first', { query: { version: 5 } }))
})

it('历史执照没有授权预览时保留驳回重提入口', () => {
  render(<QueryClientProvider client={new QueryClient()}>
    <LicenseReview application={{ ...application, license_images: [] }} refreshing={false} onDone={() => {}} />
  </QueryClientProvider>)
  expect(screen.getByRole('button', { name: '通过' }).hasAttribute('disabled')).toBe(true)
  expect(screen.getByRole('button', { name: '驳回' }).hasAttribute('disabled')).toBe(false)
  expect(screen.getByRole('alert').textContent).toContain('重新提交')
  expect(api).not.toHaveBeenCalled()
})
