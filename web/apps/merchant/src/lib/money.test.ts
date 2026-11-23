import { describe, expect, it } from 'vitest'
import { toCents, toYuanInput } from './money'

const sources = import.meta.glob(['../**/*.tsx', '../**/*.ts', '!../**/*.test.*', '!../routeTree.gen.ts', '!./money.ts'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>

describe('金额只来自服务端', () => {
  it('只在输入框与接口之间换算单位', () => {
    expect(toCents(19.99)).toBe(1999)
    expect(toCents(0.1 + 0.2)).toBe(30)
    expect(toYuanInput(1999)).toBe(19.99)
  })

  it('页面与组件不对 *_cents 做加减乘除', () => {
    const arithmetic = /_cents\b\s*[-+*/%](?!=)|[-+*/%]\s*[\w.!(]*_cents\b/
    const offenders = Object.entries(sources).flatMap(([file, text]) =>
      text
        .replaceAll('formatCents(-', 'formatCents(')
        .split('\n')
        .filter((line) => arithmetic.test(line))
        .map((line) => `${file}: ${line.trim()}`),
    )
    expect(Object.keys(sources).length).toBeGreaterThan(20)
    expect(offenders).toEqual([])
  })
})
