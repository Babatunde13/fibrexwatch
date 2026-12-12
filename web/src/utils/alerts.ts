import { isAlertRead } from '../alertReadState'
import type { AlertKind, AlertReadState, NotificationPreferences, ServerAlert } from '../types'

export type AlertCategory = 'Collector' | 'Data plan' | 'Devices' | 'Network' | 'Reports'

const categories: Record<AlertKind, AlertCategory> = {
  collector_failed: 'Collector',
  collection_gap: 'Collector',
  counter_reset: 'Collector',
  device_collection_failed: 'Collector',
  network_degraded: 'Network',
  plan_threshold: 'Data plan',
  plan_projection: 'Data plan',
  device_new: 'Devices',
  report_ready: 'Reports',
}

// The worker may be newer than this page, so an unknown kind still needs a category.
export const alertCategory = (alert: ServerAlert): AlertCategory =>
  categories[alert.kind] ?? 'Collector'

/** Read-state key of a server alert. The API's acknowledgement pruning matches this format. */
export const alertKey = (alert: ServerAlert) => `alert:${alert.id}`

// first_seen_at never changes, so refreshing an open alert cannot make it unread again.
export const isServerAlertRead = (alert: ServerAlert, state: AlertReadState) =>
  isAlertRead(alertKey(alert), alert.firstSeenAt, state)

/** Reports whether the user's delivery preferences allow a browser notification for an alert. */
export function alertDeliveryEnabled(alert: ServerAlert, preferences: NotificationPreferences) {
  switch (alertCategory(alert)) {
    case 'Data plan':
      return preferences.dataPlanEnabled
    case 'Devices':
      return preferences.deviceEnabled
    case 'Reports':
      return preferences.reportEnabled
    default:
      return preferences.collectorEnabled
  }
}

/** Returns the read state after marking the given alerts read or unread one by one. */
export function withAlertsMarked(
  state: AlertReadState,
  keys: string[],
  read: boolean,
): AlertReadState {
  const readIds = state.readIds.filter((key) => !keys.includes(key))
  const unreadIds = state.unreadIds.filter((key) => !keys.includes(key))
  return read
    ? { ...state, readIds: [...readIds, ...keys], unreadIds }
    : { ...state, readIds, unreadIds: [...unreadIds, ...keys] }
}
