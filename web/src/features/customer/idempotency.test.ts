import { describe, expect, it } from 'vitest'
import { ApiError } from '../../lib/api'
import { IntentKey, isDefinitiveRefusal, newIdempotencyKey } from './idempotency'

describe('IntentKey', () => {
  it('keeps one key for the same intent until it is settled', () => {
    const k = new IntentKey()
    const a = k.get('x')
    expect(k.get('x')).toBe(a)
    k.settle()
    expect(k.get('x')).not.toBe(a)
  })

  it('a different request gets a different key', () => {
    const k = new IntentKey()
    const a = k.get('5000|mtn')
    expect(k.get('6000|mtn')).not.toBe(a)
  })

  it('keys are long, random and unique', () => {
    const keys = new Set(Array.from({ length: 50 }, newIdempotencyKey))
    expect(keys.size).toBe(50)
    for (const k of keys) expect(k).toMatch(/^[\w-]{16,128}$/)
  })
})

describe('isDefinitiveRefusal', () => {
  it.each([
    [new ApiError(422, 'amount_too_low', ''), true],
    [new ApiError(401, 'wrong_pin', ''), true],
    [new ApiError(409, 'idempotency_conflict', ''), true],
    [new ApiError(0, 'network_error', ''), false],
    [new ApiError(503, 'charging_unavailable', ''), false],
    [new ApiError(500, 'internal_error', ''), false],
    [new Error('boom'), false],
  ])('%s', (err, expected) => {
    expect(isDefinitiveRefusal(err)).toBe(expected)
  })
})
