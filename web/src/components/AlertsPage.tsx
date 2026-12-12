import { useState, type Dispatch, type SetStateAction } from 'react'
import { Alert, Badge, Button, SegmentedControl, Switch } from '@mantine/core'
import {
  IconAlertTriangle,
  IconBell,
  IconCalendarStats,
  IconCheck,
  IconDeviceMobile,
  IconReportAnalytics,
  IconWifiOff,
} from '@tabler/icons-react'
import { markAllAlertsRead, saveNotificationPreferences, setAlertsRead } from '../api'
import type { AlertReadState, NotificationPreferences, ServerAlert, SystemStatus } from '../types'
import {
  alertCategory,
  alertKey,
  isServerAlertRead,
  withAlertsMarked,
  type AlertCategory,
} from '../utils/alerts'

type AlertTone = ServerAlert['severity'] | 'resolved'
type AlertFilter = 'all' | 'unread' | AlertTone

const categoryIcons: Record<AlertCategory, typeof IconBell> = {
  Collector: IconAlertTriangle,
  Network: IconWifiOff,
  'Data plan': IconCalendarStats,
  Devices: IconDeviceMobile,
  Reports: IconReportAnalytics,
}

export function AlertsPage({
  alerts,
  hasMore,
  readState,
  onReadStateChange,
  status,
  preferences,
  onPreferencesChange,
}: {
  alerts: ServerAlert[]
  hasMore: boolean
  readState: AlertReadState
  onReadStateChange: Dispatch<SetStateAction<AlertReadState>>
  status: SystemStatus
  preferences: NotificationPreferences
  onPreferencesChange: (preferences: NotificationPreferences) => void
}) {
  const [filter, setFilter] = useState<AlertFilter>('all')
  const [stateError, setStateError] = useState('')
  const [saving, setSaving] = useState(false)
  const unreadCount = alerts.filter((alert) => !isServerAlertRead(alert, readState)).length
  const visibleAlerts = alerts.filter((alert) => {
    if (filter === 'all') return true
    if (filter === 'unread') return !isServerAlertRead(alert, readState)
    return alertTone(alert) === filter
  })

  const toggleRead = async (alert: ServerAlert) => {
    const key = alertKey(alert)
    const read = !isServerAlertRead(alert, readState)
    onReadStateChange((current) => withAlertsMarked(current, [key], read))
    setStateError('')
    try {
      await setAlertsRead([key], read)
    } catch (error) {
      onReadStateChange((current) => withAlertsMarked(current, [key], !read))
      setStateError(error instanceof Error ? error.message : 'Could not save alert state')
    }
  }

  const markAllRead = async () => {
    const newest = alerts.reduce((latest, alert) =>
      Date.parse(alert.firstSeenAt) > Date.parse(latest.firstSeenAt) ? alert : latest,
    )
    setStateError('')
    try {
      const { readUpTo } = await markAllAlertsRead(newest.firstSeenAt)
      onReadStateChange((current) => ({ ...current, readUpTo, unreadIds: [] }))
    } catch (error) {
      setStateError(error instanceof Error ? error.message : 'Could not save alert state')
    }
  }

  const updatePreference = async (
    key: 'collectorEnabled' | 'dataPlanEnabled' | 'deviceEnabled' | 'reportEnabled',
    enabled: boolean,
  ) => {
    const previous = preferences
    const next = { ...preferences, [key]: enabled }
    onPreferencesChange(next)
    setSaving(true)
    setStateError('')
    try {
      onPreferencesChange(
        await saveNotificationPreferences({
          collectorEnabled: next.collectorEnabled,
          dataPlanEnabled: next.dataPlanEnabled,
          deviceEnabled: next.deviceEnabled,
          reportEnabled: next.reportEnabled,
        }),
      )
    } catch (error) {
      onPreferencesChange(previous)
      setStateError(error instanceof Error ? error.message : 'Could not save preferences')
    } finally {
      setSaving(false)
    }
  }

  return (
    <section className="alerts-page">
      <div className="alerts-summary">
        <div className="alert-summary-icon">
          <IconBell size={24} />
        </div>
        <div>
          <p className="panel-label">Notification centre</p>
          <strong>
            {unreadCount
              ? `${unreadCount} unread alert${unreadCount === 1 ? '' : 's'}`
              : 'You’re all caught up'}
          </strong>
          <span>
            The collector checks for incidents every minute, even when no dashboard is open.
          </span>
        </div>
        <Button
          ml="auto"
          variant="default"
          size="sm"
          disabled={!unreadCount}
          leftSection={<IconCheck size={16} />}
          onClick={() => void markAllRead()}
        >
          Mark all read
        </Button>
      </div>

      {stateError && (
        <Alert
          color="red"
          title="Notification state unavailable"
          icon={<IconAlertTriangle size={18} />}
        >
          {stateError}
        </Alert>
      )}

      {status.collectorState === 'worker-offline' && (
        <Alert
          color="red"
          title="Collector is offline"
          icon={<IconAlertTriangle size={18} />}
        >
          Nothing is being collected and no new alerts can be raised until the collector is running
          again.
          {status.worker &&
            ` Last contact: ${new Date(status.worker.heartbeatAt).toLocaleString()}.`}
        </Alert>
      )}

      <div className="notification-preferences">
        <div>
          <strong>Delivery preferences</strong>
          <span>Alert history remains available when delivery is disabled.</span>
        </div>
        <Switch
          label="Collector"
          checked={preferences.collectorEnabled}
          disabled={saving}
          onChange={(event) =>
            void updatePreference('collectorEnabled', event.currentTarget.checked)
          }
        />
        <Switch
          label="Data plan"
          checked={preferences.dataPlanEnabled}
          disabled={saving}
          onChange={(event) =>
            void updatePreference('dataPlanEnabled', event.currentTarget.checked)
          }
        />
        <Switch
          label="Devices"
          checked={preferences.deviceEnabled}
          disabled={saving}
          onChange={(event) => void updatePreference('deviceEnabled', event.currentTarget.checked)}
        />
        <Switch
          label="Reports"
          checked={preferences.reportEnabled}
          disabled={saving}
          onChange={(event) => void updatePreference('reportEnabled', event.currentTarget.checked)}
        />
      </div>

      <div className="alerts-toolbar">
        <SegmentedControl
          value={filter}
          onChange={(value) => setFilter(value)}
          data={[
            { value: 'all', label: `All ${alerts.length}` },
            { value: 'unread', label: `Unread ${unreadCount}` },
            { value: 'critical', label: 'Critical' },
            { value: 'warning', label: 'Warning' },
            { value: 'resolved', label: 'Resolved' },
          ]}
        />
      </div>

      {status.maintenance && (
        <div className="maintenance-alert-note">
          <IconCalendarStats size={18} />
          <span>
            <strong>Maintenance mode is active.</strong> Alerts raised now are recorded below but
            not delivered.
          </span>
        </div>
      )}

      {visibleAlerts.length ? (
        <div className="alerts-list">
          {visibleAlerts.map((alert) => {
            const tone = alertTone(alert)
            const AlertIcon = tone === 'resolved' ? IconCheck : categoryIcons[alertCategory(alert)]
            const isRead = isServerAlertRead(alert, readState)
            return (
              <article
                className={`alert-row ${isRead ? 'read' : 'unread'}`}
                key={alert.id}
              >
                <span className={`alert-row-icon ${alert.suppressed ? 'muted' : tone}`}>
                  <AlertIcon size={19} />
                </span>
                <div className="alert-row-content">
                  <div>
                    <strong>{alert.title}</strong>
                    <Badge
                      size="xs"
                      variant="light"
                      color={alert.suppressed ? 'gray' : severityColor(tone)}
                    >
                      {tone}
                    </Badge>
                    {alert.suppressed && (
                      <Badge
                        size="xs"
                        variant="outline"
                        color="gray"
                      >
                        During maintenance
                      </Badge>
                    )}
                  </div>
                  <p>{alert.message}</p>
                  <small>
                    {alertCategory(alert)} · {new Date(alert.firstSeenAt).toLocaleString()}
                    {alert.resolvedAt && ` · Closed ${new Date(alert.resolvedAt).toLocaleString()}`}
                  </small>
                </div>
                <Button
                  variant="subtle"
                  size="compact-sm"
                  color="gray"
                  onClick={() => void toggleRead(alert)}
                >
                  {isRead ? 'Mark unread' : 'Mark read'}
                </Button>
              </article>
            )
          })}
        </div>
      ) : (
        <div className="panel alerts-empty-state">
          <IconCheck size={30} />
          <strong>No alerts match this view</strong>
          <span>Try another filter or return after more network activity is recorded.</span>
        </div>
      )}
      {hasMore && (
        <small>Showing {alerts.length} alerts. Open alerts are listed before older ones.</small>
      )}
    </section>
  )
}

function alertTone(alert: ServerAlert): AlertTone {
  return alert.resolvedAt ? 'resolved' : alert.severity
}

function severityColor(severity: AlertTone) {
  if (severity === 'critical') return 'red'
  if (severity === 'warning') return 'orange'
  if (severity === 'resolved') return 'teal'
  return 'blue'
}
