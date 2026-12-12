import { act, renderHook, waitFor } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { emptySeries, makeUsage } from '../test/fixtures'
import { jsonResponse, mockApi } from '../test/mockApi'
import { useUsageHistory } from './useUsageHistory'

type Answer = { url: URL; send: (response?: Response) => void }

/** Holds back every response until the test sends it. */
const renderHistory = async () => {
  const pending: Answer[] = []
  const hold = (answer: (url: URL) => unknown) => (url: URL) =>
    new Promise((resolve) => {
      pending.push({ url, send: (response) => resolve(response ?? answer(url)) })
    })
  const range = (url: URL) => ({
    from: url.searchParams.get('from'),
    to: url.searchParams.get('to'),
  })
  mockApi({
    'GET /api/v1/usage/daily': hold((url) => ({ ...range(url), totalBytes: 0, days: [] })),
    'GET /api/v1/usage/month': hold((url) =>
      makeUsage({ period: url.searchParams.get('month') ?? '' }),
    ),
    'GET /api/v1/usage/history': hold((url) => ({
      ...emptySeries,
      ...range(url),
      granularity: url.searchParams.get('granularity'),
    })),
  })
  const onMonth = vi.fn()
  const { result } = renderHook(() => useUsageHistory(true, onMonth))
  const send = async (answers: Answer[], response?: () => Response) =>
    act(async () => {
      answers.forEach((answer) => answer.send(response?.()))
      await new Promise((resolve) => setTimeout(resolve, 0))
    })
  /** Runs an action and returns the requests it started. */
  const start = (action: () => unknown) => {
    const before = pending.length
    act(() => void action())
    return pending.slice(before)
  }
  await waitFor(() => expect(pending).toHaveLength(2))
  await send(pending)
  expect(result.current.historyLoaded).toBe(true)
  return { result, onMonth, send, start }
}

it('ignores an older month that answers last', async () => {
  const { result, onMonth, send, start } = await renderHistory()
  const january = start(() => result.current.selectMonth('2020-01'))
  const february = start(() => result.current.selectMonth('2020-02'))
  await send(february)
  expect(result.current.historyLoading).toBe(false)
  await send(january)
  expect(result.current.history.from).toBe('2020-02-01')
  expect(result.current.series?.from).toBe('2020-02-01')
  expect(onMonth.mock.calls).toEqual([[makeUsage({ period: '2020-02' })]])
})

it('ignores the failure of an older month', async () => {
  const { result, send, start } = await renderHistory()
  const january = start(() => result.current.selectMonth('2020-01'))
  const february = start(() => result.current.selectMonth('2020-02'))
  await send(january, () => jsonResponse({}, 500))
  expect(result.current.historyError).toBe('')
  expect(result.current.historyLoading).toBe(true)
  await send(february)
  expect(result.current.history.from).toBe('2020-02-01')
})

it('ignores an older granularity that answers last', async () => {
  const { result, send, start } = await renderHistory()
  const hour = start(() => result.current.changeGranularity('hour'))
  const week = start(() => result.current.changeGranularity('week'))
  await send(week)
  await send(hour)
  expect(result.current.series?.granularity).toBe('week')
})

it('keeps a granularity chosen while a month loads', async () => {
  const { result, send, start } = await renderHistory()
  const month = start(() => result.current.selectMonth('2020-01'))
  const week = start(() => result.current.changeGranularity('week'))
  await send(week)
  await send(month)
  expect(result.current.history.from).toBe('2020-01-01')
  expect(result.current.series).toMatchObject({ from: '2020-01-01', granularity: 'week' })
})

it('returns to the shown granularity when the new one fails', async () => {
  const { result, send, start } = await renderHistory()
  const hour = start(() => result.current.changeGranularity('hour'))
  expect(result.current.granularity).toBe('hour')
  await send(hour, () => jsonResponse({}, 500))
  expect(result.current.granularity).toBe('day')
  expect(result.current.historyError).toBe('')
})

it('does not replace a newly selected range with a reload of the old one', async () => {
  const { result, send, start } = await renderHistory()
  const old = result.current.history
  await send(start(() => result.current.selectMonth('2020-01')))
  act(() => result.current.refreshHistory({ ...old, totalBytes: 9 }))
  expect(result.current.history.from).toBe('2020-01-01')
  act(() => result.current.refreshHistory({ ...result.current.history, totalBytes: 9 }))
  expect(result.current.history.totalBytes).toBe(9)
})
