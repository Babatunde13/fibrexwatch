import { lazy, Suspense } from 'react'
import type { useDeviceDialogs } from '../hooks/useDeviceDialogs'
import type { Device } from '../types'
import type { DeviceLifecycleAction } from './DeviceLifecycleDialog'

const DeviceDialog = lazy(() =>
  import('./DeviceDialog').then((module) => ({ default: module.DeviceDialog })),
)
const EditDeviceDialog = lazy(() =>
  import('./EditDeviceDialog').then((module) => ({ default: module.EditDeviceDialog })),
)
const DeviceLifecycleDialog = lazy(() =>
  import('./DeviceLifecycleDialog').then((module) => ({
    default: module.DeviceLifecycleDialog,
  })),
)

export function DeviceDialogs({
  dialogs,
  onSave,
  onLifecycle,
}: {
  dialogs: ReturnType<typeof useDeviceDialogs>
  onSave: (
    device: Device,
    metadata: Pick<Device, 'displayName' | 'ownerName' | 'category'>,
  ) => Promise<void>
  onLifecycle: (device: Device, action: DeviceLifecycleAction) => Promise<void>
}) {
  const { history, editing, lifecycle, closeHistory, setEditing, setLifecycle } = dialogs
  return (
    <Suspense fallback={null}>
      {history && (
        <DeviceDialog
          state={history}
          onClose={closeHistory}
        />
      )}
      {editing && (
        <EditDeviceDialog
          device={editing}
          onClose={() => setEditing(null)}
          onSave={(metadata) => onSave(editing, metadata)}
        />
      )}
      {lifecycle && (
        <DeviceLifecycleDialog
          device={lifecycle.device}
          action={lifecycle.action}
          onClose={() => setLifecycle(null)}
          onConfirm={() => onLifecycle(lifecycle.device, lifecycle.action)}
        />
      )}
    </Suspense>
  )
}
