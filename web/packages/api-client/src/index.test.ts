import { describe, expect, it } from 'vitest'
import { countdown, formatCents } from './index'

describe('formatCents', () => {
  it('formats cents as yuan with two decimals', () => {
    expect(formatCents(129900)).toBe('¥1,299.00')
    expect(formatCents(-500)).toBe('-¥5.00')
    expect(formatCents(500, { sign: true })).toBe('+¥5.00')
  })
})

describe('countdown', () => {
  it('pads minutes and seconds and never goes negative', () => {
    const now = Date.parse('2026-11-13T00:00:00.000Z')
    expect(countdown('2026-11-13T00:01:05.000Z', now).text).toBe('01:05')
    expect(countdown('2026-11-12T00:00:00.000Z', now).total).toBe(0)
  })
})
