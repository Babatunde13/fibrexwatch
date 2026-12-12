import { describe, expect, it } from 'vitest'
import { isAlertRead } from './alertReadState'

const at = '2020-01-01T10:00:00Z'

describe('isAlertRead', () => {
  it.each([
    ['unread without any state', [], [], null, false],
    ['read when marked', ['a'], [], null, true],
    ['unread when marked unread after the watermark', [], ['a'], '2020-01-02T00:00:00Z', false],
    ['unread when listed both ways', ['a'], ['a'], null, false],
    ['read before the watermark', [], [], '2020-01-01T10:00:01Z', true],
    ['read exactly at the watermark', [], [], '2020-01-01T10:00:00.000Z', true],
    ['unread after the watermark', [], [], '2020-01-01T09:59:59Z', false],
    ['read when marked, even after the watermark', ['a'], [], '2020-01-01T09:00:00Z', true],
    ['compared as instants, not text', [], [], '2020-01-01T12:00:00+02:00', true],
    ['unaffected by other alerts', ['b'], ['c'], null, false],
  ])('is %s', (_name, readIds, unreadIds, readUpTo, expected) => {
    expect(isAlertRead('a', at, { readIds, unreadIds, readUpTo })).toBe(expected)
  })
})
