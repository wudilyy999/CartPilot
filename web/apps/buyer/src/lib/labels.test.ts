import { expect, it } from 'vitest'
import { couponFace } from './labels'

it('折扣券面额保留两位折数，不露出浮点尾数', () => {
  expect(couponFace('discount', 99.9)).toEqual({ big: '9.99', unit: '折' })
  expect(couponFace('discount', 80.4)).toEqual({ big: '8.04', unit: '折' })
  expect(couponFace('discount', 85)).toEqual({ big: '8.5', unit: '折' })
})
