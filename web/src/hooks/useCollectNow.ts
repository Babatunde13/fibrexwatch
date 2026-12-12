import { useEffect, useRef, useState } from 'react'
import { notifications } from '@mantine/notifications'
import { getDailyUsage, getMonthUsage, getSystemStatus, getTodayUsage, runCollection } from '../api'
import type { SystemStatus, UsageHistory, UsageSummary } from '../types'

type CollectedData = {
  usage: UsageSummary
  month: UsageSummary
  history: UsageHistory
  status: SystemStatus
}

/** Asks the worker for a collection and reloads the figures once it has had time to run. */
export function useCollectNow(onCollected: (data: CollectedData) => void) {
  const [collecting, setCollecting] = useState(false)
  const reloadTimer = useRef<number | undefined>(undefined)

  useEffect(() => () => window.clearTimeout(reloadTimer.current), [])

  const collectNow = async (month: string, range: { from: string; to: string }) => {
    setCollecting(true)
    try {
      await runCollection()
      notifications.show({
        title: 'Collection requested',
        message: 'The worker is fetching a fresh router snapshot.',
        color: 'mtn',
      })
      reloadTimer.current = window.setTimeout(() => {
        void (async () => {
          try {
            const [usage, monthUsage, history, status] = await Promise.all([
              getTodayUsage(),
              getMonthUsage(month),
              getDailyUsage(range.from, range.to),
              getSystemStatus(),
            ])
            onCollected({ usage, month: monthUsage, history, status })
          } catch (error) {
            notifications.show({
              title: 'Could not reload the figures',
              message: error instanceof Error ? error.message : 'Could not reach the API.',
              color: 'red',
            })
          } finally {
            setCollecting(false)
          }
        })()
      }, 2500)
    } catch (error) {
      notifications.show({
        title: 'Collection failed',
        message: error instanceof Error ? error.message : 'Could not reach the collection worker.',
        color: 'red',
      })
      setCollecting(false)
    }
  }

  return { collecting, collectNow }
}
