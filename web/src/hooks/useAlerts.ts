import { useCallback, useEffect, useRef, useState } from 'react'
import { getAlerts, getAlertState, setAlertsRead } from '../api'
import type { AlertReadState, AlertState, NotificationPreferences, ServerAlert } from '../types'
import {
  alertDeliveryEnabled,
  alertKey,
  isServerAlertRead,
  withAlertsMarked,
} from '../utils/alerts'

const defaultNotificationPreferences: NotificationPreferences = {
  collectorEnabled: true,
  dataPlanEnabled: true,
  deviceEnabled: true,
  reportEnabled: true,
  updatedAt: '',
}

const emptyAlertReadState: AlertReadState = { readIds: [], unreadIds: [], readUpTo: null }

/**
 * Polls the server's alerts whatever page is open, because the unread badge and the browser
 * notifications must keep working everywhere.
 */
export function useAlerts() {
  const [preferences, setPreferences] = useState(defaultNotificationPreferences)
  const [alerts, setAlerts] = useState<{ alerts: ServerAlert[]; hasMore: boolean } | null>(null)
  const [error, setError] = useState('')
  const [readState, setReadState] = useState(emptyAlertReadState)
  // Alerts this tab already knows about; null until the first load sets the baseline.
  const knownAlertIds = useRef<Set<number> | null>(null)
  const newReportKeys = (alerts?.alerts ?? [])
    .filter((alert) => alert.kind === 'report_ready' && !isServerAlertRead(alert, readState))
    .map(alertKey)

  const applyState = useCallback((state: AlertState) => {
    setReadState(state)
    // Keep the same object when nothing changed: the polling effect restarts when it does.
    setPreferences((current) =>
      current.updatedAt === state.preferences.updatedAt ? current : state.preferences,
    )
  }, [])

  /** Loads the read state and preferences. A failure keeps the current ones. */
  const loadState = useCallback(
    () => getAlertState().then(applyState, () => undefined),
    [applyState],
  )

  useEffect(() => {
    let active = true
    const refreshAlerts = async () => {
      try {
        const [result, state] = await Promise.all([getAlerts(), getAlertState()])
        if (!active) return
        setAlerts(result)
        applyState(state)
        setError('')
        const deliverable = result.alerts.filter((alert) => !alert.suppressed)
        const known = knownAlertIds.current
        knownAlertIds.current = new Set(deliverable.map((alert) => alert.id))
        if (!known || typeof Notification === 'undefined') return
        if (Notification.permission !== 'granted') return
        for (const alert of deliverable) {
          if (known.has(alert.id) || alert.resolvedAt) continue
          if (!alertDeliveryEnabled(alert, preferences)) continue
          // The tag keeps several open tabs from showing the same alert more than once.
          new Notification(alert.title, { body: alert.message, tag: alertKey(alert) })
        }
      } catch (cause) {
        if (active) setError(cause instanceof Error ? cause.message : 'Could not load alerts')
      }
    }
    const initial = window.setTimeout(() => void refreshAlerts(), 0)
    const timer = window.setInterval(() => void refreshAlerts(), 30_000)
    return () => {
      active = false
      window.clearTimeout(initial)
      window.clearInterval(timer)
    }
  }, [applyState, preferences])

  const markReportsRead = () => {
    if (!newReportKeys.length) return
    setReadState((current) => withAlertsMarked(current, newReportKeys, true))
    // If saving fails, the next poll restores the badge.
    void setAlertsRead(newReportKeys, true).catch(() => undefined)
  }

  return {
    alerts,
    error,
    readState,
    setReadState,
    preferences,
    setPreferences,
    loadState,
    newReportCount: newReportKeys.length,
    markReportsRead,
  }
}
