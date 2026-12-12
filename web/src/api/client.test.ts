import { afterEach, describe, expect, it, vi } from 'vitest'
import { jsonResponse } from '../test/mockApi'
import { get, patch, post } from './client'

const respondWith = (response: Response) => {
  const fetchMock = vi.fn<typeof fetch>(() => Promise.resolve(response))
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

describe('request', () => {
  afterEach(() => {
    document.cookie = 'fibrexwatch_csrf=; max-age=0'
  })

  it('returns the JSON body and sends cookies', async () => {
    const fetchMock = respondWith(jsonResponse({ ok: true }))
    await expect(get('/api/v1/status')).resolves.toEqual({ ok: true })
    expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/status')
    expect(fetchMock.mock.calls[0][1]?.credentials).toBe('include')
  })

  it('sends the CSRF cookie only with writes', async () => {
    document.cookie = 'fibrexwatch_csrf=a%2Fb'
    const header = (call: Parameters<typeof fetch>) =>
      new Headers(call[1]?.headers).get('X-CSRF-Token')

    const read = respondWith(jsonResponse({}))
    await get('/x')
    expect(header(read.mock.calls[0])).toBeNull()

    const write = respondWith(jsonResponse({}))
    await patch('/x', { a: 1 })
    expect(header(write.mock.calls[0])).toBe('a/b')
    expect(write.mock.calls[0][1]?.body).toBe('{"a":1}')
  })

  it('announces a 401 and rejects', async () => {
    const listener = vi.fn()
    window.addEventListener('fibrexwatch-auth-required', listener)
    respondWith(jsonResponse({}, 401))
    await expect(get('/x')).rejects.toThrow('API request failed (401)')
    expect(listener).toHaveBeenCalledOnce()
    window.removeEventListener('fibrexwatch-auth-required', listener)
  })

  it('does not announce other failures', async () => {
    const listener = vi.fn()
    window.addEventListener('fibrexwatch-auth-required', listener)
    respondWith(jsonResponse({}, 500))
    await expect(get('/x')).rejects.toThrow('API request failed (500)')
    expect(listener).not.toHaveBeenCalled()
    window.removeEventListener('fibrexwatch-auth-required', listener)
  })

  it.each([
    ['the header', { 'Retry-After': '30' }, { retryAfterSeconds: 99 }, '30 seconds'],
    ['the header, singular', { 'Retry-After': '1' }, {}, '1 second'],
    ['the header, in minutes', { 'Retry-After': '121' }, {}, '3 minutes'],
    ['the body when the header is missing', {}, { retryAfterSeconds: 45 }, '45 seconds'],
    [
      'the body when the header is a date',
      { 'Retry-After': 'Wed, 01 Jan 2020 00:00:00 GMT' },
      { retryAfterSeconds: 45 },
      '45 seconds',
    ],
    ['neither', {}, {}, 'a moment'],
  ])('reads the 429 wait from %s', async (_name, headers, body, wait) => {
    respondWith(jsonResponse(body, 429, headers as HeadersInit))
    await expect(post('/x')).rejects.toThrow(`Too many requests. Please try again in ${wait}.`)
  })

  it('survives a 429 whose body is not JSON', async () => {
    respondWith(new Response('slow down', { status: 429 }))
    await expect(post('/x')).rejects.toThrow('Please try again in a moment.')
  })
})
