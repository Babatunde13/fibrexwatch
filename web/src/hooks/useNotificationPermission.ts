import { useState } from 'react'
import type { AlertStatus } from '../components/DeviceListPanel'

/** Tracks whether this browser may show notifications, and asks for permission. */
export function useNotificationPermission() {
  const [alertStatus, setAlertStatus] = useState<AlertStatus>(() => {
    if (typeof Notification === 'undefined') return 'unsupported'
    return Notification.permission
  })

  const enableAlerts = async () => {
    if (typeof Notification === 'undefined') {
      setAlertStatus('unsupported')
      return
    }
    const permission = await Notification.requestPermission()
    setAlertStatus(permission)
    if (permission === 'granted') {
      new Notification('FibreXWatch alerts enabled', {
        body: 'You will be notified of new alerts while the dashboard is open.',
      })
    }
  }

  return { alertStatus, enableAlerts }
}
