import { useEffect } from 'react'
import { DeviceListPanel } from '../components/DeviceListPanel'
import type { useDeviceDialogs } from '../hooks/useDeviceDialogs'
import type { useDevices } from '../hooks/useDevices'
import { useNotificationPermission } from '../hooks/useNotificationPermission'

export function DevicesPage({
  deviceState,
  dialogs,
}: {
  deviceState: ReturnType<typeof useDevices>
  dialogs: ReturnType<typeof useDeviceDialogs>
}) {
  const { alertStatus, enableAlerts } = useNotificationPermission()
  const { setView } = deviceState
  const { setLifecycle } = dialogs

  // The page always opens on the network tab.
  useEffect(() => () => setView('network'), [setView])

  return (
    <DeviceListPanel
      devices={deviceState.devices}
      hiddenLoaded={deviceState.hiddenLoaded}
      view={deviceState.view}
      search={deviceState.search}
      alertStatus={alertStatus}
      capabilities={deviceState.capabilities}
      onViewChange={setView}
      onSearch={deviceState.setSearch}
      onEnableAlerts={() => void enableAlerts()}
      onHistory={(device) => void dialogs.showHistory(device)}
      onEdit={dialogs.setEditing}
      onArchive={(device) => setLifecycle({ device, action: 'archive' })}
      onRestore={(device) => setLifecycle({ device, action: 'restore' })}
      onDelete={(device) => setLifecycle({ device, action: 'delete' })}
      onBlock={(device) => setLifecycle({ device, action: 'block' })}
    />
  )
}
