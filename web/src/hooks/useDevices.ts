import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  archiveDevice,
  blockDevice,
  deleteDevice,
  getDevices,
  getRouterCapabilities,
  restoreDevice,
  updateDevice,
} from '../api'
import type { DeviceLifecycleAction } from '../components/DeviceLifecycleDialog'
import type { DeviceView } from '../components/DeviceListPanel'
import type { Device, RouterCapabilities } from '../types'
import { recentDeviceCount } from '../utils/devices'

/** Holds the device list, the router capabilities and the device changes a user can make. */
export function useDevices(visible: boolean) {
  const [networkDevices, setNetworkDevices] = useState<Device[]>([])
  // Null until they were requested.
  const [hiddenDevices, setHiddenDevices] = useState<Device[] | null>(null)
  const [newDeviceCount, setNewDeviceCount] = useState(0)
  const [capabilities, setCapabilities] = useState<RouterCapabilities | null>(null)
  const [search, setSearch] = useState('')
  const [view, setView] = useState<DeviceView>('network')
  // Polls and device changes both reload the list, so an older response must not win. Each part
  // has its own marker: a newer list without hidden devices says nothing about the hidden ones.
  const lastRequest = useRef(0)
  const lastNetwork = useRef(0)
  const lastHidden = useRef(0)

  /** Reloads the list. Without hidden devices, the hidden ones loaded earlier are kept. */
  const loadDevices = useCallback(async (includeHidden: boolean) => {
    const request = ++lastRequest.current
    const { devices: loaded } = await getDevices(includeHidden)
    if (request > lastNetwork.current) {
      lastNetwork.current = request
      const network = loaded.filter((device) => !device.archivedAt)
      setNetworkDevices(network)
      setNewDeviceCount(recentDeviceCount(network))
    }
    if (includeHidden && request > lastHidden.current) {
      lastHidden.current = request
      setHiddenDevices(loaded.filter((device) => device.archivedAt))
    }
  }, [])

  const devices = useMemo(() => {
    // A hidden device that reconnected is in the network list, so its old hidden entry is dropped.
    const ids = new Set(networkDevices.map((device) => device.id))
    return [...networkDevices, ...(hiddenDevices ?? []).filter((device) => !ids.has(device.id))]
  }, [hiddenDevices, networkDevices])

  useEffect(() => {
    if (!visible || capabilities) return
    void getRouterCapabilities()
      .then(setCapabilities)
      .catch(() => undefined)
  }, [capabilities, visible])

  const saveDevice = async (
    device: Device,
    metadata: Pick<Device, 'displayName' | 'ownerName' | 'category'>,
  ) => {
    await updateDevice(device.id, metadata)
    const update = (item: Device) => (item.id === device.id ? { ...item, ...metadata } : item)
    setNetworkDevices((current) => current.map(update))
    setHiddenDevices((current) => current?.map(update) ?? null)
  }

  const changeLifecycle = async (device: Device, action: DeviceLifecycleAction) => {
    if (action === 'archive') await archiveDevice(device.id)
    else if (action === 'restore') await restoreDevice(device.id)
    else if (action === 'block') await blockDevice(device.id)
    else await deleteDevice(device.id)
    await loadDevices(true)
  }

  return {
    devices,
    hiddenLoaded: hiddenDevices !== null,
    newDeviceCount,
    capabilities,
    search,
    setSearch,
    view,
    setView,
    loadDevices,
    saveDevice,
    changeLifecycle,
  }
}
