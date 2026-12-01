import { cleanup, fireEvent, render } from '@testing-library/react'
import { ProductImage } from '@cartpilot/ui'
import { afterEach, expect, it } from 'vitest'

afterEach(cleanup)

it('switches between a placeholder and a real image without requesting a placeholder file', () => {
  const view = render(<ProductImage image="placeholder/mug" alt="杯具茶具" />)
  expect(view.container.querySelector('img')).toBeNull()

  view.rerender(<ProductImage image="tea-set" alt="杯具茶具" />)
  const image = view.container.querySelector('img')
  expect(image?.getAttribute('src')).toBe('/products/tea-set.webp')
  fireEvent.error(image!)
  expect(view.container.querySelector('img')).toBeNull()

  view.rerender(<ProductImage image="placeholder/mug" alt="杯具茶具" />)
  expect(view.container.querySelector('img')).toBeNull()
  view.rerender(<ProductImage image="tea-set" alt="杯具茶具" />)
  expect(view.container.querySelector('img')?.getAttribute('src')).toBe('/products/tea-set.webp')
})

it('does not carry a loaded image state over to a different file', () => {
  const view = render(<ProductImage image="tea-set" alt="杯具茶具" />)
  fireEvent.load(view.container.querySelector('img')!)
  view.rerender(<ProductImage image="mug" alt="杯具茶具" />)
  expect(view.container.querySelector('img')?.getAttribute('data-loaded')).toBe('false')
})
