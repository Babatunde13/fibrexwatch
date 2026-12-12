import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { App } from './App'
import type { Role } from './role'
import {
  makeAlert,
  makeAlertState,
  makeDevice,
  makePlanUsage,
  makeStatus,
  makeUsage,
} from './test/fixtures'
import { dashboardRoutes, jsonResponse, mockApi } from './test/mockApi'
import { renderWithProviders } from './test/render'

const renderApp = (routes: ReturnType<typeof dashboardRoutes> = {}, path = '/', role?: Role) => {
  window.history.replaceState({}, '', path)
  const api = mockApi({ ...dashboardRoutes(), ...routes })
  const onLogout = vi.fn(() => Promise.resolve())
  const view = renderWithProviders(<App onLogout={onLogout} />, role)
  return { api, onLogout, ...view }
}

const desktopNav = () => within(screen.getByRole('navigation', { name: 'Dashboard sections' }))

describe('App', () => {
  it('shows a loading state, then the overview', async () => {
    renderApp()
    expect(screen.getByLabelText('Loading dashboard')).toBeInTheDocument()
    expect(await screen.findByText('Used today')).toBeInTheDocument()
    expect(screen.queryByLabelText('Loading dashboard')).not.toBeInTheDocument()
    expect(screen.getByText('Used in 2020-01')).toBeInTheDocument()
    expect(screen.getByText('Current allowance')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'System status' })).toBeInTheDocument()
    expect(document.title).toBe('Network overview · FibreX')
  })

  it('shows an error when the first load fails', async () => {
    renderApp({ 'GET /api/v1/status': () => jsonResponse({}, 500) })
    expect(await screen.findByText('Something went wrong')).toBeInTheDocument()
    expect(screen.getByText(/API request failed \(500\)/)).toBeInTheDocument()
  })

  it('still loads when only the alert state fails', async () => {
    renderApp({ 'GET /api/v1/alerts/state': () => jsonResponse({}, 500) })
    expect(await screen.findByText('Used today')).toBeInTheDocument()
  })

  it('explains unavailable usage on every page', async () => {
    renderApp(
      {
        'GET /api/v1/usage/today': () =>
          makeUsage({ available: false, unavailableReason: 'No readings yet.', totalBytes: null }),
      },
      '/settings',
    )
    expect(await screen.findByText('No readings yet.')).toBeInTheDocument()
  })

  it('warns about maintenance and the data plan', async () => {
    renderApp({
      'GET /api/v1/status': () =>
        makeStatus({
          maintenance: {
            id: 1,
            source: 'test',
            kind: 'one-off',
            label: 'Planned work',
            startsAt: null,
            endsAt: null,
            weekdays: [],
            startMinute: null,
            durationMinutes: null,
            timezone: 'UTC',
            createdBy: 'tester',
            createdAt: '2020-01-01T00:00:00Z',
            cancelledBy: '',
            cancelledAt: null,
          },
        }),
      'GET /api/v1/usage/plan': () =>
        makePlanUsage({ usedPercentage: 80, projectedExhaustionDate: '2020-01-25' }),
    })
    expect(await screen.findByText('Maintenance mode active')).toBeInTheDocument()
    expect(screen.getByText('Data-plan threshold reached')).toBeInTheDocument()
    expect(screen.getByText('Allowance may run out early')).toBeInTheDocument()
  })

  it.each([
    ['/', 'Network overview', 'System status'],
    ['/analytics', 'Usage analytics', 'Daily usage'],
    ['/devices', 'Connected devices', /^Devices/],
    ['/network-health', 'Network health', 'Collector events'],
    ['/settings', 'Settings', 'Data plan'],
  ])('opens %s directly', async (path, title, heading) => {
    renderApp({}, path)
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(title)
    expect(
      await screen.findByRole('heading', { name: heading }, { timeout: 5000 }),
    ).toBeInTheDocument()
  })

  it('opens insights and alerts directly', async () => {
    const { unmount } = renderApp({}, '/insights')
    expect(await screen.findByText('Current assessment')).toBeInTheDocument()
    unmount()
    renderApp({}, '/alerts')
    expect(await screen.findByText('Notification centre')).toBeInTheDocument()
  })

  it('treats an unknown path as the overview', async () => {
    renderApp({}, '/nowhere')
    expect(await screen.findByText('Used today')).toBeVisible()
  })

  it('navigates without a page load and follows the back button', async () => {
    renderApp()
    await screen.findByText('Used today')
    await userEvent.click(desktopNav().getByRole('link', { name: 'Settings' }))
    expect(window.location.pathname).toBe('/settings')
    expect(screen.getByLabelText('Allowance')).toBeVisible()
    expect(screen.queryByRole('heading', { name: 'System status' })).not.toBeInTheDocument()
    window.history.back()
    expect(await screen.findByRole('heading', { name: 'System status' })).toBeInTheDocument()
  })

  it('keeps unsaved plan edits while visiting another page', async () => {
    renderApp({}, '/settings')
    const allowance = await screen.findByLabelText('Allowance')
    await userEvent.clear(allowance)
    await userEvent.type(allowance, '250')
    await userEvent.click(desktopNav().getByRole('link', { name: 'Overview' }))
    await userEvent.click(desktopNav().getByRole('link', { name: 'Settings' }))
    expect(screen.getByLabelText('Allowance')).toHaveValue('250 GB')
  })

  it('saves the data plan', async () => {
    const { api } = renderApp(
      {
        'PATCH /api/v1/settings/data-plan': () => ({
          allowanceBytes: 1,
          billingDay: 1,
          alertThresholds: [],
          updatedAt: '',
        }),
      },
      '/settings',
    )
    await userEvent.click(await screen.findByRole('button', { name: 'Save plan' }))
    await waitFor(() => expect(api.to('GET /api/v1/usage/plan')).toHaveLength(2))
    expect(api.to('PATCH /api/v1/settings/data-plan')[0].body).toEqual({
      allowanceBytes: 500 * 1024 ** 3,
      billingDay: 1,
      alertThresholds: [50, 75, 90, 100],
    })
  })

  it('reports a plan that could not be saved', async () => {
    const { api } = renderApp(
      { 'PATCH /api/v1/settings/data-plan': () => jsonResponse({}, 500) },
      '/settings',
    )
    await userEvent.click(await screen.findByRole('button', { name: 'Save plan' }))
    expect(await screen.findByText('Could not save plan')).toBeInTheDocument()
    expect(api.to('GET /api/v1/usage/plan')).toHaveLength(1)
  })

  it('says the plan was saved when only its usage fails to reload', async () => {
    const { api } = renderApp(
      {
        'PATCH /api/v1/settings/data-plan': () => ({
          allowanceBytes: 1,
          billingDay: 1,
          alertThresholds: [],
          updatedAt: '',
        }),
      },
      '/settings',
    )
    const save = await screen.findByRole('button', { name: 'Save plan' })
    api.routes['GET /api/v1/usage/plan'] = () => jsonResponse({}, 500)
    await userEvent.click(save)
    expect(
      await screen.findByText('Plan saved, but its usage could not be reloaded'),
    ).toBeInTheDocument()
  })

  it('disables admin actions for a viewer', async () => {
    renderApp({}, '/', 'viewer')
    expect(await screen.findByRole('button', { name: 'Collect now' })).toBeDisabled()
    await userEvent.click(desktopNav().getByRole('link', { name: 'Settings' }))
    expect(screen.getByRole('button', { name: 'Save plan' })).toBeDisabled()
  })

  it('requests a collection and reloads the data', async () => {
    const { api } = renderApp({
      'POST /api/v1/collector/run': () => ({ requestId: 1, status: 'queued' }),
    })
    await userEvent.click(await screen.findByRole('button', { name: 'Collect now' }))
    expect(api.to('POST /api/v1/collector/run')).toHaveLength(1)
    expect(screen.getByRole('button', { name: 'Collecting…' })).toBeDisabled()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Collect now' })).toBeEnabled(), {
      timeout: 4000,
    })
    expect(api.to('GET /api/v1/usage/daily')).toHaveLength(1)
    expect(api.to('GET /api/v1/usage/month').at(-1)?.search).toBe('?month=2020-01')
  })

  it('reports a failed reload after a collection', async () => {
    const { api } = renderApp({
      'POST /api/v1/collector/run': () => ({ requestId: 1, status: 'queued' }),
    })
    const collect = await screen.findByRole('button', { name: 'Collect now' })
    api.routes['GET /api/v1/usage/daily'] = () => jsonResponse({}, 500)
    await userEvent.click(collect)
    expect(
      await screen.findByText('Could not reload the figures', undefined, { timeout: 4000 }),
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Collect now' })).toBeEnabled()
  })

  it('reports a granularity that could not be loaded', async () => {
    const { api } = renderApp({}, '/analytics')
    await screen.findByText(/No stored readings exist/)
    api.routes['GET /api/v1/usage/history'] = () => jsonResponse({}, 500)
    await userEvent.click(screen.getByRole('radio', { name: 'Hour' }))
    expect(await screen.findByText('Could not change the chart')).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Day' })).toBeChecked()
  })

  it('loads usage history once and reloads it for another granularity', async () => {
    const { api } = renderApp({}, '/analytics')
    expect(await screen.findByText(/No stored readings exist/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('radio', { name: 'Hour' }))
    await waitFor(() =>
      expect(api.to('GET /api/v1/usage/history').at(-1)?.search).toContain('granularity=hour'),
    )
    expect(api.to('GET /api/v1/usage/daily')).toHaveLength(1)
  })

  it('shows a history error', async () => {
    renderApp({ 'GET /api/v1/usage/daily': () => jsonResponse({}, 500) }, '/analytics')
    expect(await screen.findByText('Could not load usage history')).toBeInTheDocument()
  })

  it('counts unread reports and marks them read when Reports opens', async () => {
    const { api } = renderApp({
      'GET /api/v1/alerts': () => ({
        alerts: [makeAlert({ id: 5, kind: 'report_ready', title: 'Report ready' })],
        hasMore: false,
      }),
      'GET /api/v1/settings/report-schedule': () => jsonResponse({}, 500),
      'GET /api/v1/reports': () => jsonResponse({}, 500),
      'PATCH /api/v1/alerts/read': () => ({ updated: 1, read: true, readUpTo: null }),
    })
    const link = await desktopNav().findByRole('link', { name: 'Reports, 1 new report' })
    await userEvent.click(link)
    expect(desktopNav().getByRole('link', { name: 'Reports' })).toBeInTheDocument()
    expect(api.to('PATCH /api/v1/alerts/read')[0].body).toEqual({
      alertKeys: ['alert:5'],
      read: true,
    })
  })

  it('keeps showing known alerts while reporting a failed alert load', async () => {
    renderApp({ 'GET /api/v1/alerts': () => jsonResponse({}, 500) }, '/alerts')
    expect(await screen.findByText('Could not load alerts')).toBeInTheDocument()
  })

  it('separates hidden devices and reloads the list after a change', async () => {
    const hidden = makeDevice({
      id: 2,
      macAddress: '00:00:5E:00:53:02',
      displayName: 'Old tablet',
      archivedAt: '2020-01-02T00:00:00Z',
    })
    let devices = [makeDevice(), hidden]
    renderApp(
      {
        'GET /api/v1/devices': () => ({ devices }),
        'POST /api/v1/devices/2/restore': () => {
          devices = [makeDevice(), { ...hidden, archivedAt: null }]
          return { id: 2, status: 'restored' }
        },
      },
      '/devices',
    )
    const hiddenTab = await screen.findByRole('tab', { name: /Hidden/ })
    expect(hiddenTab).toHaveTextContent('1')
    expect(screen.queryByText('Old tablet')).not.toBeInTheDocument()
    await userEvent.click(hiddenTab)
    const row = (await screen.findByRole('cell', { name: /Old tablet/ })).closest('tr')!
    await userEvent.click(within(row).getByRole('button', { name: 'Device actions' }))
    await userEvent.click(await screen.findByText('Restore'))
    await userEvent.click(await screen.findByRole('button', { name: 'Restore device' }))
    await waitFor(() => expect(hiddenTab).toHaveTextContent('0'))
    expect(screen.getByRole('tab', { name: /Network/ })).toHaveTextContent('2')
  })

  it('keeps a device history closed when its data arrives later', async () => {
    let answer = () => {}
    const pending = new Promise<void>((resolve) => {
      answer = resolve
    })
    const finished = vi.fn()
    renderApp(
      {
        'GET /api/v1/devices': () => ({ devices: [makeDevice()] }),
        'GET /api/v1/devices/1': async () => {
          await pending
          return { device: makeDevice(), addresses: [] }
        },
        'GET /api/v1/devices/1/history': async () => {
          await pending
          finished()
          return { available: false, days: [], sessions: [] }
        },
      },
      '/devices',
    )
    const row = (await screen.findByRole('cell', { name: /Example laptop/ })).closest('tr')!
    await userEvent.click(within(row).getByRole('button', { name: 'View device history' }))
    expect(await screen.findByText('Loading device history…')).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    await act(async () => {
      answer()
      await new Promise((resolve) => setTimeout(resolve, 20))
    })
    expect(finished).toHaveBeenCalledOnce()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('switches and stores the theme', async () => {
    renderApp()
    await userEvent.click(screen.getByRole('button', { name: 'Switch to dark theme' }))
    expect(document.documentElement.dataset.theme).toBe('dark')
    expect(localStorage.getItem('fibrex-theme')).toBe('dark')
  })

  it('signs out', async () => {
    const { onLogout } = renderApp()
    await userEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    expect(onLogout).toHaveBeenCalledOnce()
  })

  describe('over time', () => {
    const useClock = () => vi.useFakeTimers({ shouldAdvanceTime: true })

    it('refreshes the visible figures every 30 seconds', async () => {
      useClock()
      let total = 4
      renderApp({
        'GET /api/v1/usage/today': () => makeUsage({ totalBytes: total * 1024 ** 3 }),
        'GET /api/v1/usage/month': () => makeUsage({ totalBytes: 0 }),
      })
      expect(await screen.findByText('4.0 GB')).toBeInTheDocument()
      total = 5
      await vi.advanceTimersByTimeAsync(30_000)
      expect(await screen.findByText('5.0 GB')).toBeInTheDocument()
    })

    it('reports a failed refresh and recovers', async () => {
      useClock()
      const { api } = renderApp()
      await screen.findByText('Used today')
      api.routes['GET /api/v1/status'] = () => jsonResponse({}, 503)
      await vi.advanceTimersByTimeAsync(30_000)
      expect(await screen.findByText('Live refresh failed')).toBeInTheDocument()
      api.routes['GET /api/v1/status'] = () => makeStatus()
      await vi.advanceTimersByTimeAsync(30_000)
      await waitFor(() => expect(screen.queryByText('Live refresh failed')).not.toBeInTheDocument())
    })

    it('warns when data is stale', async () => {
      useClock()
      const { api } = renderApp()
      await screen.findByText('Used today')
      api.routes['GET /api/v1/status'] = () => jsonResponse({}, 503)
      await vi.advanceTimersByTimeAsync(120_000)
      expect(await screen.findByText('Dashboard data may be stale')).toBeInTheDocument()
    })

    it('notifies once of a new alert, on any page', async () => {
      useClock()
      const shown: string[] = []
      class NotificationStub {
        static permission = 'granted'
        constructor(title: string) {
          shown.push(title)
        }
      }
      vi.stubGlobal('Notification', NotificationStub)
      let alerts = [makeAlert({ id: 1, title: 'Old alert' })]
      renderApp(
        {
          'GET /api/v1/alerts': () => ({ alerts, hasMore: false }),
          'GET /api/v1/alerts/state': () =>
            makeAlertState({
              preferences: {
                collectorEnabled: true,
                dataPlanEnabled: true,
                deviceEnabled: false,
                reportEnabled: true,
                updatedAt: '2020-01-01T00:00:00Z',
              },
            }),
        },
        '/settings',
      )
      await screen.findByRole('heading', { name: 'Data plan' })
      await vi.advanceTimersByTimeAsync(30_000)
      expect(shown).toEqual([])
      alerts = [
        ...alerts,
        makeAlert({ id: 2, title: 'New alert' }),
        makeAlert({ id: 3, title: 'Quiet alert', suppressed: true }),
        makeAlert({ id: 4, title: 'Disabled alert', kind: 'device_new' }),
        makeAlert({ id: 5, title: 'New report', kind: 'report_ready' }),
      ]
      await vi.advanceTimersByTimeAsync(60_000)
      expect(shown).toEqual(['New alert', 'New report'])
      expect(desktopNav().getByRole('link', { name: 'Reports, 1 new report' })).toBeVisible()
    })
  })
})
