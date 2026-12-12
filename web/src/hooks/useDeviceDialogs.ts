import { useRef, useState } from 'react'
import { getDevice, getDeviceHistory } from '../api'
import type { DeviceDialogState } from '../components/DeviceDialog'
import type { DeviceLifecycleAction } from '../components/DeviceLifecycleDialog'
import type { Device } from '../types'
import { initialMonthRange } from '../utils/dates'

/** Tracks which device dialog is open. */
export function useDeviceDialogs() {
  const [history, setHistory] = useState<DeviceDialogState | null>(null)
  const [editing, setEditing] = useState<Device | null>(null)
  const [lifecycle, setLifecycle] = useState<{
    device: Device
    action: DeviceLifecycleAction
  } | null>(null)

  // Closing the dialog or opening another device must discard a response still on its way.
  const lastHistoryRequest = useRef(0)

  const showHistory = async (device: Device) => {
    const request = ++lastHistoryRequest.current
    const name = device.displayName || device.hostname || device.macAddress
    setHistory({ kind: 'loading', name })
    try {
      const [detail, deviceHistory] = await Promise.all([
        getDevice(device.id),
        getDeviceHistory(device.id, initialMonthRange.from, initialMonthRange.to),
      ])
      if (request !== lastHistoryRequest.current) return
      setHistory({ kind: 'ready', detail, history: deviceHistory })
    } catch (error) {
      if (request !== lastHistoryRequest.current) return
      setHistory({
        kind: 'error',
        name,
        message: error instanceof Error ? error.message : 'Could not load device history',
      })
    }
  }

  const closeHistory = () => {
    lastHistoryRequest.current++
    setHistory(null)
  }

  return {
    history,
    editing,
    lifecycle,
    showHistory,
    closeHistory,
    setEditing,
    setLifecycle,
  }
}
