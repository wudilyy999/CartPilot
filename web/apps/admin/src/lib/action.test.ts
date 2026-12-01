import { ApiError } from '@cartpilot/api-client'
import { describe, expect, it } from 'vitest'
import { IdempotencyKeys, retryWrite } from './action'

const apiError = (status: number, code: string) => new ApiError(status, { code, message: code, request_id: 'req_test', retryable: false })

describe('IdempotencyKeys', () => {
  it('内容不变的重试复用同一个键', () => {
    const keys = new IdempotencyKeys()
    const first = keys.keyFor({ id: 'DL-1', reason: '已修复' })
    expect(keys.keyFor({ id: 'DL-1', reason: '已修复' })).toBe(first)
  })

  it('内容被修改后换新键', () => {
    const keys = new IdempotencyKeys()
    const first = keys.keyFor({ reason: 'a' })
    expect(keys.keyFor({ reason: 'b' })).not.toBe(first)
  })

  it('成功（settle）后同样内容的新操作换新键', () => {
    const keys = new IdempotencyKeys()
    const first = keys.keyFor({ reason: 'a' })
    keys.settle()
    expect(keys.keyFor({ reason: 'a' })).not.toBe(first)
  })
})

describe('retryWrite', () => {
  it('结果未知与网络失败最多自动重试 2 次', () => {
    expect(retryWrite(0, apiError(504, 'OUTCOME_UNKNOWN'))).toBe(true)
    expect(retryWrite(1, new TypeError('Failed to fetch'))).toBe(true)
    expect(retryWrite(2, apiError(504, 'OUTCOME_UNKNOWN'))).toBe(false)
  })

  it('业务错误不重试', () => {
    expect(retryWrite(0, apiError(409, 'CONFLICT'))).toBe(false)
    expect(retryWrite(0, apiError(400, 'INVALID_ARGUMENT'))).toBe(false)
    expect(retryWrite(0, apiError(504, 'GATEWAY_TIMEOUT'))).toBe(false)
  })
})
