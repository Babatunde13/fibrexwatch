import type { DeviceDetail, DeviceHistory } from '../types'
import { formatBytes } from '../utils/format'

export function DeviceAnalytics({
  detail,
  history,
}: {
  detail: DeviceDetail
  history: DeviceHistory
}) {
  const totalOnlineSeconds = history.days.reduce(
    (total, day) => total + day.estimatedOnlineSeconds,
    0,
  )
  const onlineSamples = history.days.reduce((total, day) => total + day.onlineSamples, 0)
  const totalSamples = history.days.reduce((total, day) => total + day.totalSamples, 0)
  const sessions = history.days.reduce((total, day) => total + day.onlineSessions, 0)
  const coverage = totalSamples ? (onlineSamples / totalSamples) * 100 : 0
  const maxSeconds = Math.max(...history.days.map((day) => day.estimatedOnlineSeconds), 1)
  const maxUsage = Math.max(...history.usage.days.map((day) => day.totalBytes), 1)

  return (
    <>
      <div className="device-analytics-grid">
        <AnalyticsMetric
          label="Approx. online"
          value={formatDuration(totalOnlineSeconds)}
        />
        <AnalyticsMetric
          label="Active days"
          value={history.days.length.toString()}
        />
        <AnalyticsMetric
          label="Connections"
          value={sessions.toString()}
        />
        <AnalyticsMetric
          label="Online samples"
          value={`${coverage.toFixed(0)}%`}
        />
        <AnalyticsMetric
          label="Known IPs"
          value={detail.addresses.length.toString()}
        />
        <AnalyticsMetric
          label="Data used"
          value={history.usage.available ? formatBytes(history.usage.totalBytes) : 'Unavailable'}
          muted={!history.usage.available}
          tooltip={!history.usage.available ? history.usage.reason : undefined}
        />
      </div>

      {history.usage.available && (
        <div className="device-usage-panel">
          <div className="device-usage-heading">
            <div>
              <span>Per-device traffic</span>
              <h3>Data usage</h3>
            </div>
            <div className="device-usage-totals">
              <span>↓ {formatBytes(history.usage.downloadBytes)}</span>
              <span>↑ {formatBytes(history.usage.uploadBytes)}</span>
            </div>
          </div>
          <div className="device-usage-chart">
            {history.usage.days.map((day) => (
              <div
                className="device-activity-row"
                key={day.date}
              >
                <time>{shortDate(day.date)}</time>
                <div className="bar-track usage-bar">
                  <span style={{ width: `${(day.totalBytes / maxUsage) * 100}%` }} />
                </div>
                <strong>{formatBytes(day.totalBytes)}</strong>
                <small>{day.readingCount} readings</small>
              </div>
            ))}
          </div>
        </div>
      )}

      {history.days.length ? (
        <div className="device-activity-chart">
          <h3>Daily online activity</h3>
          {history.days.map((day) => (
            <div
              className="device-activity-row"
              key={day.date}
            >
              <time>{shortDate(day.date)}</time>
              <div className="bar-track">
                <span style={{ width: `${(day.estimatedOnlineSeconds / maxSeconds) * 100}%` }} />
              </div>
              <strong>{formatDuration(day.estimatedOnlineSeconds)}</strong>
              <small>{day.onlineSessions} connections</small>
            </div>
          ))}
        </div>
      ) : (
        <div className="dialog-state">No device snapshots recorded for this month.</div>
      )}

      <div className="device-presence-timeline">
        <h3>Presence timeline</h3>
        {history.events?.length ? (
          <ol>
            {history.events
              .slice()
              .reverse()
              .map((event) => (
                <li key={`${event.occurredAt}-${event.eventType}`}>
                  <span className={`presence-marker ${event.eventType}`} />
                  <div>
                    <strong>{presenceLabel(event.eventType)}</strong>
                    <time dateTime={event.occurredAt}>
                      {new Date(event.occurredAt).toLocaleString()}
                    </time>
                  </div>
                </li>
              ))}
          </ol>
        ) : (
          <p>No stable join or disconnect transitions were recorded for this period.</p>
        )}
        <small>Single-sample changes are suppressed to avoid brief polling noise.</small>
      </div>
    </>
  )
}

function presenceLabel(eventType: DeviceHistory['events'][number]['eventType']) {
  if (eventType === 'joined') return 'First joined'
  if (eventType === 'returned') return 'Returned online'
  return 'Disconnected'
}

function AnalyticsMetric({
  label,
  value,
  muted = false,
  tooltip,
}: {
  label: string
  value: string
  muted?: boolean
  tooltip?: string
}) {
  return (
    <div
      className={`${muted ? 'muted' : ''}${tooltip ? ' has-tooltip' : ''}`}
      title={tooltip}
      tabIndex={tooltip ? 0 : undefined}
      aria-label={tooltip ? `${label}: ${value}. ${tooltip}` : undefined}
    >
      <span>{label}</span>
      <strong>{value}</strong>
    </div>
  )
}

function formatDuration(seconds: number) {
  if (seconds < 3600) return `${Math.round(seconds / 60)}m`
  const hours = seconds / 3600
  return hours < 10 ? `${hours.toFixed(1)}h` : `${Math.round(hours)}h`
}

function shortDate(value: string) {
  return new Date(`${value}T00:00:00`).toLocaleDateString(undefined, {
    month: 'short',
    day: 'numeric',
  })
}
