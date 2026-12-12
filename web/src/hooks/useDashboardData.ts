import { useCallback, useEffect, useRef, useState } from 'react'
import { getDataPlan, getMonthUsage, getPlanUsage, getSystemStatus, getTodayUsage } from '../api'
import type { PageRoute } from '../routes'
import type { DataPlan, PlanUsage, SystemStatus, UsageSummary } from '../types'

const REFRESH_INTERVAL_MS = 30_000

type ReadyData = { usage: UsageSummary; month: UsageSummary; status: SystemStatus }

export type LoadState =
  { kind: 'loading' } | { kind: 'error'; message: string } | ({ kind: 'ready' } & ReadyData)

type Resource = 'usage' | 'status' | 'month' | 'plan' | 'devices' | 'hiddenDevices' | 'events'

// Today's usage and the collector status feed the sidebar and the notices on every page.
// Reports and the Router Inspector load their own data.
const pageResources: Record<PageRoute, Resource[]> = {
  overview: ['usage', 'status', 'month', 'plan', 'devices'],
  analytics: ['usage', 'status'],
  devices: ['usage', 'status', 'devices'],
  insights: ['usage', 'status', 'plan', 'devices'],
  reports: ['usage', 'status'],
  alerts: ['usage', 'status'],
  inspector: ['usage', 'status'],
  health: ['usage', 'status', 'events'],
  settings: ['usage', 'status', 'plan'],
}

/**
 * Loads the dashboard once, then refreshes what the open page shows every 30 seconds. Opening a
 * page also refreshes whatever it needs that was last loaded more than one interval ago.
 *
 * The loaders must keep their identity between renders. `loadDevices(true)` includes hidden
 * devices; `loadAlertState` must not reject, because the dashboard works without it.
 */
export function useDashboardData({
  page,
  hiddenDevicesVisible,
  loadDevices,
  loadAlertState,
  refreshEvents,
}: {
  page: PageRoute
  hiddenDevicesVisible: boolean
  loadDevices: (includeHidden: boolean) => Promise<void>
  loadAlertState: () => Promise<void>
  refreshEvents: () => Promise<void>
}) {
  const [state, setState] = useState<LoadState>({ kind: 'loading' })
  const [dataPlan, setDataPlan] = useState<DataPlan | null>(null)
  const [planUsage, setPlanUsage] = useState<PlanUsage | null>(null)
  const [lastUpdatedAt, setLastUpdatedAt] = useState<Date | null>(null)
  const [refreshError, setRefreshError] = useState('')
  const [openedOnDevices] = useState(page === 'devices')
  const loadedAt = useRef(new Map<Resource, number>())
  const ready = state.kind === 'ready'

  const updateData = useCallback((data: Partial<ReadyData>) => {
    setState((current) => (current.kind === 'ready' ? { ...current, ...data } : current))
  }, [])

  const markLoaded = useCallback((resources: Resource[]) => {
    const time = Date.now()
    for (const resource of resources) loadedAt.current.set(resource, time)
    setLastUpdatedAt(new Date(time))
  }, [])

  useEffect(() => {
    let active = true
    Promise.all([
      getTodayUsage(),
      getMonthUsage(),
      getSystemStatus(),
      getDataPlan(),
      getPlanUsage(),
      loadDevices(openedOnDevices),
      loadAlertState(),
    ])
      .then(([usage, month, status, plan, currentPlanUsage]) => {
        if (!active) return
        setDataPlan(plan)
        setPlanUsage(currentPlanUsage)
        setState({ kind: 'ready', usage, month, status })
        markLoaded(['usage', 'status', 'month', 'plan', 'devices'])
        if (openedOnDevices) markLoaded(['hiddenDevices'])
      })
      .catch((error: unknown) => {
        if (!active) return
        setState({
          kind: 'error',
          message: error instanceof Error ? error.message : 'Unknown error',
        })
      })
    return () => {
      active = false
    }
  }, [loadAlertState, loadDevices, markLoaded, openedOnDevices])

  useEffect(() => {
    if (!ready) return
    // Cleared when the page changes, so a slow response cannot overwrite the next page's refresh.
    let active = true
    const refresh = async (resources: Resource[]) => {
      const wanted = new Set(resources)
      const includeHidden = wanted.has('hiddenDevices')
      try {
        const [usage, status, month, plan] = await Promise.all([
          wanted.has('usage') ? getTodayUsage() : null,
          wanted.has('status') ? getSystemStatus() : null,
          wanted.has('month') ? getMonthUsage() : null,
          wanted.has('plan') ? getPlanUsage() : null,
          includeHidden || wanted.has('devices') ? loadDevices(includeHidden) : null,
          wanted.has('events') ? refreshEvents() : null,
        ])
        if (!active) return
        updateData({
          ...(usage && { usage }),
          ...(status && { status }),
          ...(month && { month }),
        })
        if (plan) setPlanUsage(plan)
        markLoaded(includeHidden ? [...resources, 'devices'] : resources)
        setRefreshError('')
      } catch (error) {
        if (active) {
          setRefreshError(error instanceof Error ? error.message : 'Automatic refresh failed')
        }
      }
    }

    const shown = pageResources[page]
    // Opening Devices loads the hidden ones once, for the count on their tab. After that they are
    // polled only while that tab is open. useCollectorEvents loads the events when Health opens.
    const onOpen: Resource[] = page === 'devices' ? [...shown, 'hiddenDevices'] : shown
    const oldest = Date.now() - REFRESH_INTERVAL_MS
    const due = onOpen.filter(
      (resource) => resource !== 'events' && (loadedAt.current.get(resource) ?? 0) <= oldest,
    )
    if (due.length) void refresh(due)

    const polled: Resource[] = hiddenDevicesVisible ? [...shown, 'hiddenDevices'] : shown
    const timer = window.setInterval(() => void refresh(polled), REFRESH_INTERVAL_MS)
    return () => {
      active = false
      window.clearInterval(timer)
    }
  }, [hiddenDevicesVisible, loadDevices, markLoaded, page, ready, refreshEvents, updateData])

  return {
    state,
    updateData,
    dataPlan,
    setDataPlan,
    planUsage,
    setPlanUsage,
    lastUpdatedAt,
    refreshError,
    clearRefreshError: () => setRefreshError(''),
  }
}
