import { useCallback, useEffect, useState } from 'react'
import { getCollectorEvents } from '../api'
import type { CollectorEvent } from '../types'

/** Loads the collector events each time their page opens; `refresh` reloads them. */
export function useCollectorEvents(visible: boolean) {
  const [events, setEvents] = useState<CollectorEvent[]>([])
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')

  const applyEvents = useCallback((result: { events: CollectorEvent[] }) => {
    setEvents(result.events)
    setLoaded(true)
    setError('')
  }, [])
  const refresh = useCallback(() => getCollectorEvents().then(applyEvents), [applyEvents])

  useEffect(() => {
    if (!visible) return
    void getCollectorEvents()
      .then(applyEvents)
      .catch((cause: unknown) =>
        setError(cause instanceof Error ? cause.message : 'Could not load collector events'),
      )
  }, [applyEvents, visible])

  return { events, loaded, error, refresh }
}
