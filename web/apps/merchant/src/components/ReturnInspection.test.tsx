import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { ReturnInspection } from './ReturnInspection'

afterEach(cleanup)
it.each([[true, /商品可再次销售/], [false, /破损/]] as const)('商家主动选择库存处理 %s', (value, label) => {
  const submit = vi.fn()
  render(<ReturnInspection amount={1000} state={{ status: 'idle' }} onConfirm={submit} onCancel={vi.fn()} retry={vi.fn()} />)
  const ok = screen.getByRole('button', { name: /确认收货并退款/ }) as HTMLButtonElement
  expect(ok.disabled).toBe(true)
  fireEvent.click(screen.getByRole('radio', { name: label }))
  expect(ok.disabled).toBe(false)
  fireEvent.click(ok)
  expect(submit).toHaveBeenCalledWith(value)
})

it('结果未知后重开验货只允许按原请求重试', () => {
  const retry = vi.fn()
  const submit = vi.fn()
  render(<ReturnInspection amount={1000} state={{ status: 'unknown', error: new Error('连接中断') }} onConfirm={submit} onCancel={vi.fn()} retry={retry} />)
  for (const radio of screen.getAllByRole('radio')) expect((radio as HTMLInputElement).disabled).toBe(true)
  expect((screen.getByRole('button', {name: /确认收货并退款/}) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.click(screen.getByRole('button', {name: '再次确认'}))
  expect(retry).toHaveBeenCalledOnce()
  expect(submit).not.toHaveBeenCalled()
})
