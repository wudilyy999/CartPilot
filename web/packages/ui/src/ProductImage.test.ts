import { describe, expect, it } from 'vitest'
import { productImageUrl } from './ProductImage'

describe('三端商品图片地址', () => {
  it.each([
    ['camp-lamp-1', '/products/camp-lamp-1.webp'],
    ['/media/products/12/cover.webp', '/media/products/12/cover.webp'],
    ['https://catalog.example.invalid/image.webp', 'https://catalog.example.invalid/image.webp'],
  ])('从商品记录 %s 解析图片', (source, expected) => {
    expect(productImageUrl(source)).toBe(expected)
  })
})
