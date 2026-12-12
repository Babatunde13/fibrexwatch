import type { AlertReadState } from './types'

/**
 * Reports whether an alert is read. An explicit per-alert choice wins; otherwise the alert is
 * read when it happened at or before the "mark all read" watermark.
 */
export function isAlertRead(key: string, timestamp: string, state: AlertReadState): boolean {
  if (state.unreadIds.includes(key)) return false
  if (state.readIds.includes(key)) return true
  return state.readUpTo !== null && Date.parse(timestamp) <= Date.parse(state.readUpTo)
}
