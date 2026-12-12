import { useCallback, useEffect, useRef, useState } from 'react'
import { notifications } from '@mantine/notifications'
import { getDailyUsage, getMonthUsage, getUsageSeries } from '../api'
import type { UsageHistory, UsageSeries, UsageSummary } from '../types'
import { currentMonth, initialMonthRange, monthRange } from '../utils/dates'

const emptyHistory: UsageHistory = {
  from: initialMonthRange.from,
  to: initialMonthRange.to,
  available: false,
  downloadBytes: 0,
  uploadBytes: 0,
  totalBytes: 0,
  days: [],
}

/** Usage for a chosen period. The first load waits until a page needs it. */
export function useUsageHistory(needed: boolean, onMonth: (month: UsageSummary) => void) {
  const [history, setHistory] = useState(emptyHistory)
  const [series, setSeries] = useState<UsageSeries | null>(null)
  const [monthFilter, setMonthFilter] = useState(currentMonth)
  const [from, setFrom] = useState(initialMonthRange.from)
  const [to, setTo] = useState(initialMonthRange.to)
  const [granularity, setGranularity] = useState<UsageSeries['granularity']>('day')
  const [historyLoaded, setHistoryLoaded] = useState(false)
  const [historyLoading, setHistoryLoading] = useState(false)
  const [historyError, setHistoryError] = useState('')

  // Only the latest request of each kind may change what is shown. The chart has its own counter
  // because changing the granularity reloads only the chart.
  const lastHistoryRequest = useRef(0)
  const lastSeriesRequest = useRef(0)

  const loadHistory = useCallback(
    async (rangeFrom: string, rangeTo: string, month?: string) => {
      const historyRequest = ++lastHistoryRequest.current
      const seriesRequest = ++lastSeriesRequest.current
      setHistoryLoading(true)
      setHistoryError('')
      try {
        const [loadedHistory, selectedMonth, usageSeries] = await Promise.all([
          getDailyUsage(rangeFrom, rangeTo),
          month ? getMonthUsage(month) : Promise.resolve(null),
          getUsageSeries(rangeFrom, rangeTo, granularity),
        ])
        if (historyRequest !== lastHistoryRequest.current) return
        if (seriesRequest === lastSeriesRequest.current) setSeries(usageSeries)
        setHistoryLoaded(true)
        setHistory(loadedHistory)
        if (selectedMonth) onMonth(selectedMonth)
      } catch (error) {
        if (historyRequest !== lastHistoryRequest.current) return
        setHistoryError(error instanceof Error ? error.message : 'Could not load usage history')
      } finally {
        if (historyRequest === lastHistoryRequest.current) setHistoryLoading(false)
      }
    },
    [granularity, onMonth],
  )

  useEffect(() => {
    if (!needed || historyLoaded) return
    const timer = window.setTimeout(() => void loadHistory(from, to), 0)
    return () => window.clearTimeout(timer)
  }, [from, historyLoaded, loadHistory, needed, to])

  const selectMonth = (month: string) => {
    setMonthFilter(month)
    const range = monthRange(month)
    setFrom(range.from)
    setTo(range.to)
    void loadHistory(range.from, range.to, month)
  }

  const changeGranularity = async (value: UsageSeries['granularity']) => {
    const request = ++lastSeriesRequest.current
    setGranularity(value)
    try {
      const loaded = await getUsageSeries(from, to, value)
      if (request === lastSeriesRequest.current) setSeries(loaded)
    } catch (error) {
      if (request !== lastSeriesRequest.current) return
      // The chart still shows the old series, so the control must match it.
      setGranularity(series?.granularity ?? 'day')
      notifications.show({
        title: 'Could not change the chart',
        message: error instanceof Error ? error.message : 'Could not load usage history',
        color: 'red',
      })
    }
  }

  /** Applies a reloaded history unless the user picked another range in the meantime. */
  const refreshHistory = (loaded: UsageHistory) =>
    setHistory((current) =>
      current.from === loaded.from && current.to === loaded.to ? loaded : current,
    )

  return {
    history,
    refreshHistory,
    series,
    monthFilter,
    from,
    setFrom,
    to,
    setTo,
    granularity,
    historyLoaded,
    historyLoading,
    historyError,
    loadHistory,
    selectMonth,
    changeGranularity,
  }
}
