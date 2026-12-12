import { describe, expect, it } from 'vitest'
import { makeAlert, preferences, unreadState } from '../test/fixtures'
import type { AlertKind } from '../types'
import {
  alertCategory,
  alertDeliveryEnabled,
  alertKey,
  isServerAlertRead,
  withAlertsMarked,
} from './alerts'

describe('alertCategory', () => {
  it.each<[AlertKind, string]>([
    ['collector_failed', 'Collector'],
    ['collection_gap', 'Collector'],
    ['counter_reset', 'Collector'],
    ['device_collection_failed', 'Collector'],
    ['network_degraded', 'Network'],
    ['plan_threshold', 'Data plan'],
    ['plan_projection', 'Data plan'],
    ['device_new', 'Devices'],
    ['report_ready', 'Reports'],
    ['added_by_a_newer_worker' as AlertKind, 'Collector'],
  ])('puts %s in %s', (kind, category) => {
    expect(alertCategory(makeAlert({ kind }))).toBe(category)
  })
})

describe('alertDeliveryEnabled', () => {
  it.each<[AlertKind, keyof typeof preferences]>([
    ['collector_failed', 'collectorEnabled'],
    ['network_degraded', 'collectorEnabled'],
    ['plan_threshold', 'dataPlanEnabled'],
    ['device_new', 'deviceEnabled'],
    ['report_ready', 'reportEnabled'],
  ])('%s follows %s', (kind, key) => {
    const alert = makeAlert({ kind })
    expect(alertDeliveryEnabled(alert, preferences)).toBe(true)
    expect(alertDeliveryEnabled(alert, { ...preferences, [key]: false })).toBe(false)
  })
})

describe('read state', () => {
  it('uses the first-seen time, so a refreshed alert stays read', () => {
    const alert = makeAlert({ id: 4, lastSeenAt: '2020-02-01T00:00:00Z' })
    expect(alertKey(alert)).toBe('alert:4')
    expect(isServerAlertRead(alert, { ...unreadState, readUpTo: alert.firstSeenAt })).toBe(true)
    expect(isServerAlertRead(alert, unreadState)).toBe(false)
  })

  it('moves keys between the read and unread lists without duplicates', () => {
    const start = { readIds: ['a'], unreadIds: ['b'], readUpTo: '2020-01-01T00:00:00Z' }
    expect(withAlertsMarked(start, ['a', 'b'], true)).toEqual({
      readIds: ['a', 'b'],
      unreadIds: [],
      readUpTo: start.readUpTo,
    })
    expect(withAlertsMarked(start, ['a'], false)).toEqual({
      readIds: [],
      unreadIds: ['b', 'a'],
      readUpTo: start.readUpTo,
    })
    expect(start.readIds).toEqual(['a'])
  })
})
