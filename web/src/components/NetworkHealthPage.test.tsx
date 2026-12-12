import { screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { makeReading, makeStatus } from '../test/fixtures'
import { jsonResponse, mockApi } from '../test/mockApi'
import { renderWithProviders } from '../test/render'
import type { CollectorEvent, SystemStatus } from '../types'
import { NetworkHealthPage } from './NetworkHealthPage'

const now = Date.parse('2020-01-01T10:01:00Z')

const renderPage = (
  quality: () => unknown,
  events: CollectorEvent[] = [],
  status: SystemStatus = makeStatus(),
) => {
  mockApi({
    'GET /api/v1/network-quality': quality,
    'GET /api/v1/settings/maintenance': () => ({ active: null, windows: [] }),
  })
  return renderWithProviders(
    <NetworkHealthPage
      status={status}
      events={events}
      now={now}
    />,
  )
}

const metric = (label: string) => within(screen.getByText(label).closest('article')!)

describe('NetworkHealthPage', () => {
  it('shows a loading state, then that no check ran yet', async () => {
    renderPage(() => ({ hours: 24, readings: [] }))
    expect(screen.getByText('Loading quality measurements…')).toBeInTheDocument()
    expect(await screen.findByText('Waiting for the first quality check')).toBeInTheDocument()
    expect(screen.getByText('No collector incidents recorded')).toBeInTheDocument()
  })

  it('shows that quality is unavailable', async () => {
    renderPage(() => jsonResponse({}, 500))
    expect(await screen.findByText('Network quality unavailable')).toBeInTheDocument()
    expect(screen.queryByText('Waiting for the first quality check')).not.toBeInTheDocument()
  })

  it('shows the latest measurements and events', async () => {
    renderPage(
      () => ({
        hours: 24,
        readings: [
          makeReading({ id: 1, internetReachable: false, internetLatencyMs: null }),
          makeReading({ id: 2 }),
        ],
      }),
      [
        {
          id: 1,
          occurredAt: '2020-01-01T09:00:00Z',
          eventType: 'gateway_unreachable',
          message: '',
        },
      ],
    )
    expect(await screen.findByText('50% internet availability')).toBeInTheDocument()
    expect(metric('Internet TCP connect time').getByText('25 ms')).toBeInTheDocument()
    expect(screen.getByText('Router web server unreachable')).toBeInTheDocument()
    expect(metric('Reading freshness').getByText('Fresh')).toBeInTheDocument()
  })

  it('separates "Not measured" from a failed probe', async () => {
    renderPage(() => ({
      hours: 24,
      readings: [makeReading({ gatewayLatencyMs: null, dnsReachable: false, dnsLatencyMs: null })],
    }))
    await screen.findByText('100% internet availability')
    const gateway = metric('Router web response (TCP connect)')
    expect(gateway.getByText('Not measured')).toBeInTheDocument()
    expect(gateway.getByText('No target configured')).toBeInTheDocument()
    const dns = metric('DNS response time')
    expect(dns.getByText('Unavailable')).toBeInTheDocument()
    expect(dns.getByText('Probe failed')).toBeInTheDocument()
  })

  it('copes with no worker and no reading', async () => {
    renderPage(
      () => ({ hours: 24, readings: [] }),
      [],
      makeStatus({ worker: null, lastCollectedAt: null }),
    )
    expect(screen.getByText('No readings yet')).toBeInTheDocument()
    expect(metric('Worker uptime').getByText('Unavailable')).toBeInTheDocument()
    await screen.findByText('Waiting for the first quality check')
  })
})
