import { useState } from 'react'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { makeAlert, makeStatus, preferences, unreadState } from '../test/fixtures'
import { jsonResponse, mockApi } from '../test/mockApi'
import { renderWithProviders } from '../test/render'
import type { ServerAlert, SystemStatus } from '../types'
import { AlertsPage } from './AlertsPage'

function Harness({
  alerts,
  status,
  hasMore,
}: {
  alerts: ServerAlert[]
  status: SystemStatus
  hasMore: boolean
}) {
  const [readState, setReadState] = useState(unreadState)
  const [currentPreferences, setPreferences] = useState(preferences)
  return (
    <AlertsPage
      alerts={alerts}
      hasMore={hasMore}
      readState={readState}
      onReadStateChange={setReadState}
      status={status}
      preferences={currentPreferences}
      onPreferencesChange={setPreferences}
    />
  )
}

const renderPage = (alerts: ServerAlert[], status = makeStatus(), hasMore = false) =>
  renderWithProviders(
    <Harness
      alerts={alerts}
      status={status}
      hasMore={hasMore}
    />,
  )

describe('AlertsPage', () => {
  it('shows the empty state', () => {
    renderPage([])
    expect(screen.getByText('You’re all caught up')).toBeInTheDocument()
    expect(screen.getByText('No alerts match this view')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Mark all read' })).toBeDisabled()
  })

  it('says when the collector is offline', () => {
    renderPage([], makeStatus({ collectorState: 'worker-offline', worker: null }))
    expect(screen.getByText('Collector is offline')).toBeInTheDocument()
  })

  it('lists and filters alerts', async () => {
    renderPage(
      [
        makeAlert({ id: 1, title: 'Open alert' }),
        makeAlert({ id: 2, title: 'Closed alert', resolvedAt: '2020-01-01T11:00:00Z' }),
        makeAlert({ id: 3, title: 'Quiet alert', severity: 'warning', suppressed: true }),
      ],
      makeStatus(),
      true,
    )
    expect(screen.getByText('3 unread alerts')).toBeInTheDocument()
    expect(screen.getByText('During maintenance')).toBeInTheDocument()
    expect(screen.getByText(/^Showing 3 alerts/)).toBeInTheDocument()

    await userEvent.click(screen.getByRole('radio', { name: 'Resolved' }))
    expect(screen.getByText('Closed alert')).toBeInTheDocument()
    expect(screen.queryByText('Open alert')).not.toBeInTheDocument()
  })

  it('marks one alert read', async () => {
    const api = mockApi({ 'PATCH /api/v1/alerts/read': () => ({ updated: 1, read: true }) })
    renderPage([makeAlert({ id: 8 })])
    await userEvent.click(screen.getByRole('button', { name: 'Mark read' }))
    expect(screen.getByText('You’re all caught up')).toBeInTheDocument()
    expect(api.calls[0].body).toEqual({ alertKeys: ['alert:8'], read: true })
  })

  it('reverts when the read state cannot be saved', async () => {
    mockApi({ 'PATCH /api/v1/alerts/read': () => jsonResponse({}, 500) })
    renderPage([makeAlert()])
    await userEvent.click(screen.getByRole('button', { name: 'Mark read' }))
    expect(await screen.findByText('API request failed (500)')).toBeInTheDocument()
    expect(screen.getByText('1 unread alert')).toBeInTheDocument()
  })

  it('marks everything read up to the newest alert', async () => {
    const api = mockApi({
      'PATCH /api/v1/alerts/read': () => ({
        updated: 2,
        read: true,
        readUpTo: '2020-01-03T00:00:00Z',
      }),
    })
    renderPage([
      makeAlert({ id: 1, firstSeenAt: '2020-01-01T00:00:00Z' }),
      makeAlert({ id: 2, firstSeenAt: '2020-01-03T00:00:00Z' }),
    ])
    await userEvent.click(screen.getByRole('button', { name: 'Mark all read' }))
    expect(await screen.findByText('You’re all caught up')).toBeInTheDocument()
    expect(api.calls[0].body).toEqual({ read: true, readUpTo: '2020-01-03T00:00:00Z' })
  })

  it('restores a preference that cannot be saved', async () => {
    mockApi({ 'PATCH /api/v1/settings/notifications': () => jsonResponse({}, 500) })
    const { container } = renderPage([])
    const panel = within(container.querySelector<HTMLElement>('.notification-preferences')!)
    await userEvent.click(panel.getByLabelText('Devices'))
    expect(await screen.findByText('API request failed (500)')).toBeInTheDocument()
    expect(panel.getByLabelText('Devices')).toBeChecked()
  })
})
