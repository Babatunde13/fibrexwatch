import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { App } from './App'
import { makeAlert, makeDevice, makeUsage } from './test/fixtures'
import { dashboardRoutes, mockApi } from './test/mockApi'
import { renderWithProviders } from './test/render'

const active = makeDevice({ displayName: 'Example laptop' })
const hidden = makeDevice({
  id: 2,
  macAddress: '00:00:5E:00:53:02',
  displayName: 'Old tablet',
  archivedAt: '2020-01-02T00:00:00Z',
})
const wantsHidden = (url: URL) => url.searchParams.get('includeArchived') === 'true'

const alertRoutes = ['GET /api/v1/alerts', 'GET /api/v1/alerts/state']
const everyPage = [...alertRoutes, 'GET /api/v1/status', 'GET /api/v1/usage/today']
const deviceRequests = (search: string[]) =>
  search.map((value) => (value.includes('includeArchived=true') ? 'all' : 'active'))

const renderApp = (path: string, routes: ReturnType<typeof dashboardRoutes> = {}) => {
  window.history.replaceState({}, '', path)
  const api = mockApi({
    ...dashboardRoutes(),
    'GET /api/v1/devices': (url) => ({ devices: wantsHidden(url) ? [active, hidden] : [active] }),
    ...routes,
  })
  const view = renderWithProviders(<App onLogout={() => Promise.resolve()} />)
  const devices = () => deviceRequests(api.to('GET /api/v1/devices').map((call) => call.search))
  return { api, devices, ...view }
}

const ready = () =>
  waitFor(() => expect(screen.queryByLabelText('Loading dashboard')).not.toBeInTheDocument())
const advance = (milliseconds: number) =>
  act(async () => {
    await vi.advanceTimersByTimeAsync(milliseconds)
  })
const open = (name: string) =>
  userEvent.setup({ advanceTimers: vi.advanceTimersByTime }).click(
    within(screen.getByRole('navigation', { name: 'Dashboard sections' })).getByRole('link', {
      name,
    }),
  )

describe('App polling', () => {
  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
  })

  it.each([
    ['/', ['GET /api/v1/devices', 'GET /api/v1/usage/month', 'GET /api/v1/usage/plan']],
    ['/analytics', []],
    ['/devices', ['GET /api/v1/devices']],
    ['/insights', ['GET /api/v1/devices', 'GET /api/v1/usage/plan']],
    ['/alerts', []],
    ['/network-health', ['GET /api/v1/collector/events']],
    ['/settings', ['GET /api/v1/usage/plan']],
  ])('polls on %s only what it shows, and always the alerts', async (path, own) => {
    const { api } = renderApp(path)
    await ready()
    await advance(1_000)
    api.clear()
    // Network quality has its own 60-second timer inside the health page.
    await advance(30_000)
    expect(api.calls.map((call) => call.route).sort()).toEqual([...everyPage, ...own].sort())
  })

  it('does not request hidden devices outside the Devices page', async () => {
    const { devices } = renderApp('/')
    await ready()
    await advance(60_000)
    expect(devices()).toEqual(['active', 'active', 'active'])
  })

  it('loads hidden devices once for their count and polls them only on their tab', async () => {
    const { api, devices } = renderApp('/')
    await ready()
    api.clear()
    await open('Devices')
    const hiddenTab = await screen.findByRole('tab', { name: /Hidden/ })
    await waitFor(() => expect(hiddenTab).toHaveTextContent('1'))
    expect(devices()).toEqual(['all'])

    await advance(31_000)
    expect(devices()).toEqual(['all', 'active'])
    expect(hiddenTab).toHaveTextContent('1')

    await userEvent.setup({ advanceTimers: vi.advanceTimersByTime }).click(hiddenTab)
    expect(await screen.findByRole('cell', { name: /Old tablet/ })).toBeInTheDocument()
    await waitFor(() => expect(devices()).toEqual(['all', 'active', 'all']))
    await advance(30_000)
    expect(devices()).toEqual(['all', 'active', 'all', 'all'])

    await open('Overview')
    await advance(31_000)
    expect(devices().at(-1)).toBe('active')
  })

  it('shows an unknown hidden count until it is loaded', async () => {
    let answer = () => {}
    const pending = new Promise<void>((resolve) => {
      answer = resolve
    })
    renderApp('/', {
      'GET /api/v1/devices': async (url) => {
        if (!wantsHidden(url)) return { devices: [active] }
        await pending
        return { devices: [active, hidden] }
      },
    })
    await ready()
    await open('Devices')
    const hiddenTab = await screen.findByRole('tab', { name: /Hidden/ })
    expect(hiddenTab).toHaveTextContent('…')
    expect(screen.getByRole('cell', { name: /Example laptop/ })).toBeInTheDocument()
    answer()
    await waitFor(() => expect(hiddenTab).toHaveTextContent('1'))
  })

  it('moves a hidden device back when an active-only poll returns it', async () => {
    const { api } = renderApp('/devices')
    const hiddenTab = await screen.findByRole('tab', { name: /Hidden/ })
    expect(hiddenTab).toHaveTextContent('1')
    api.routes['GET /api/v1/devices'] = () => ({
      devices: [active, { ...hidden, archivedAt: null }],
    })
    await advance(30_000)
    await waitFor(() => expect(hiddenTab).toHaveTextContent('0'))
    expect(screen.getByRole('tab', { name: /Network/ })).toHaveTextContent('2')
  })

  it('refreshes old data when a page opens, and leaves recent data alone', async () => {
    const { api } = renderApp('/settings')
    await ready()
    await open('Overview')
    await advance(1_000)
    expect(api.to('GET /api/v1/usage/month')).toHaveLength(1)

    await open('Settings')
    await advance(35_000)
    expect(api.to('GET /api/v1/usage/month')).toHaveLength(1)
    await open('Overview')
    await waitFor(() => expect(api.to('GET /api/v1/usage/month')).toHaveLength(2))
  })

  it('reloads the collector events when Network health opens again', async () => {
    const { api } = renderApp('/network-health')
    expect(await screen.findByText('No collector incidents recorded')).toBeInTheDocument()
    await open('Settings')
    api.routes['GET /api/v1/collector/events'] = () => ({
      events: [
        {
          id: 1,
          occurredAt: '2020-01-01T09:00:00Z',
          eventType: 'gateway_unreachable',
          message: '',
        },
      ],
    })
    await open('Network health')
    expect(await screen.findByText('Router web server unreachable')).toBeInTheDocument()
  })

  it('ignores a refresh that answers after the page changed', async () => {
    const { api } = renderApp('/')
    await ready()
    let answerLate = () => {}
    api.routes['GET /api/v1/usage/today'] = () =>
      new Promise((resolve) => {
        answerLate = () => resolve(makeUsage({ available: false, unavailableReason: 'Old answer' }))
      })
    await advance(30_000)
    api.routes['GET /api/v1/usage/today'] = () => makeUsage()
    await open('Settings')
    await act(async () => {
      answerLate()
      await Promise.resolve()
    })
    await advance(100)
    expect(screen.queryByText('Old answer')).not.toBeInTheDocument()
  })

  it('updates the unread badge on a page that shows no alerts', async () => {
    const { api } = renderApp('/devices')
    await ready()
    api.routes['GET /api/v1/alerts'] = () => ({
      alerts: [makeAlert({ id: 9, kind: 'report_ready' })],
      hasMore: false,
    })
    await advance(30_000)
    expect(await screen.findByRole('link', { name: 'Reports, 1 new report' })).toBeInTheDocument()
  })

  it('stops polling after it unmounts', async () => {
    const { api, unmount } = renderApp('/')
    await ready()
    unmount()
    api.clear()
    await advance(120_000)
    expect(api.calls).toEqual([])
  })
})
