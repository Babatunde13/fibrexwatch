import { vi } from 'vitest'
import {
  emptySeries,
  makeAlertState,
  makeCapabilities,
  makePlanUsage,
  makeStatus,
  makeUsage,
} from './fixtures'

type Handler = (url: URL, init: RequestInit | undefined) => unknown
type Routes = Record<string, Handler>

export type ApiCall = { route: string; search: string; body: unknown }

export const jsonResponse = (body: unknown, status = 200, headers: HeadersInit = {}) =>
  new Response(JSON.stringify(body), { status, headers })

/**
 * Replaces fetch with the given handlers, keyed by "METHOD /path". A handler returns a JSON body
 * or a Response. The map can be changed while a test runs; an unknown route fails the request.
 */
export function mockApi(routes: Routes) {
  const calls: ApiCall[] = []
  vi.stubGlobal('fetch', async (input: string, init?: RequestInit) => {
    const url = new URL(input, 'http://localhost')
    const route = `${init?.method ?? 'GET'} ${url.pathname}`
    const body: unknown = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined
    calls.push({ route, search: url.search, body })
    const handler = routes[route]
    if (!handler) throw new Error(`Unexpected request: ${route}`)
    const result = await handler(url, init)
    return result instanceof Response ? result : jsonResponse(result)
  })
  return {
    routes,
    calls,
    to: (route: string) => calls.filter((call) => call.route === route),
    clear: () => calls.splice(0),
  }
}

/** Handlers for a healthy, configured dashboard. */
export const dashboardRoutes = (): Routes => ({
  'GET /api/v1/usage/today': () => makeUsage({ period: '2020-01-31' }),
  'GET /api/v1/usage/month': () => makeUsage(),
  'GET /api/v1/status': () => makeStatus(),
  'GET /api/v1/devices': () => ({ devices: [] }),
  'GET /api/v1/settings/data-plan': () => ({
    allowanceBytes: 500 * 1024 ** 3,
    billingDay: 1,
    alertThresholds: [50, 75, 90, 100],
    updatedAt: '2020-01-01T00:00:00Z',
  }),
  'GET /api/v1/usage/plan': () => makePlanUsage(),
  'GET /api/v1/alerts': () => ({ alerts: [], hasMore: false }),
  'GET /api/v1/alerts/state': () => makeAlertState(),
  'GET /api/v1/usage/daily': () => ({
    from: '2020-01-01',
    to: '2020-01-31',
    available: true,
    downloadBytes: 0,
    uploadBytes: 0,
    totalBytes: 0,
    days: [],
  }),
  'GET /api/v1/usage/history': () => emptySeries,
  'GET /api/v1/collector/events': () => ({ events: [] }),
  'GET /api/v1/network-quality': () => ({ hours: 24, readings: [] }),
  'GET /api/v1/settings/maintenance': () => ({ active: null, windows: [] }),
  'GET /api/v1/router': () => makeCapabilities(),
})
