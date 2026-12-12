import { act, renderHook } from '@testing-library/react'
import { expect, it } from 'vitest'
import { makeDevice } from '../test/fixtures'
import { mockApi } from '../test/mockApi'
import type { Device } from '../types'
import { useDevices } from './useDevices'

it('ignores a device list that arrives after a newer one', async () => {
  const answers: Array<(name: string) => void> = []
  mockApi({
    'GET /api/v1/devices': () =>
      new Promise((resolve) => {
        answers.push((displayName) => resolve({ devices: [makeDevice({ displayName })] }))
      }),
  })
  const { result } = renderHook(() => useDevices(false))
  await act(async () => {
    const older = result.current.loadDevices(false)
    const newer = result.current.loadDevices(true)
    answers[1]('newer')
    await newer
    answers[0]('older')
    await older
  })
  expect(result.current.devices.map((device) => device.displayName)).toEqual(['newer'])
})

it('keeps the hidden devices of an older list without undoing a newer one', async () => {
  const answers: Array<(devices: Device[]) => void> = []
  mockApi({
    'GET /api/v1/devices': () =>
      new Promise((resolve) => {
        answers.push((devices) => resolve({ devices }))
      }),
  })
  const archivedAt = '2020-01-02T00:00:00Z'
  const { result } = renderHook(() => useDevices(false))
  await act(async () => {
    const withHidden = result.current.loadDevices(true)
    const poll = result.current.loadDevices(false)
    answers[1]([makeDevice({ id: 1, displayName: 'newer' }), makeDevice({ id: 2 })])
    await poll
    answers[0]([
      makeDevice({ id: 1, displayName: 'older' }),
      makeDevice({ id: 2, archivedAt }),
      makeDevice({ id: 3, archivedAt }),
    ])
    await withHidden
  })
  expect(result.current.hiddenLoaded).toBe(true)
  expect(
    result.current.devices.map((device) => [device.id, device.displayName, device.archivedAt]),
  ).toEqual([
    [1, 'newer', null],
    [2, 'Example laptop', null],
    [3, 'Example laptop', archivedAt],
  ])
})
