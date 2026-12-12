import { lazy, Suspense } from 'react'
import { Alert, Button, Menu, SegmentedControl, Skeleton, TextInput } from '@mantine/core'
import {
  IconAlertTriangle,
  IconDownload,
  IconFileTypeCsv,
  IconJson,
  IconTrendingDown,
  IconTrendingUp,
} from '@tabler/icons-react'
import { usageCSVURL, usageJSONURL } from '../api'
import { PageSkeleton } from '../components/PageSkeleton'
import type { useUsageHistory } from '../hooks/useUsageHistory'
import type { UsageSeries } from '../types'
import { formatBytes } from '../utils/format'

const UsageBars = lazy(() =>
  import('../components/UsageBars').then((module) => ({ default: module.UsageBars })),
)
const UsageHeatmap = lazy(() =>
  import('../components/UsageHeatmap').then((module) => ({ default: module.UsageHeatmap })),
)

export function AnalyticsPage({
  usageHistory,
}: {
  usageHistory: ReturnType<typeof useUsageHistory>
}) {
  const {
    history,
    series,
    historyLoaded,
    historyLoading,
    historyError,
    monthFilter,
    from,
    to,
    granularity,
    setFrom,
    setTo,
    loadHistory,
    selectMonth,
    changeGranularity,
  } = usageHistory
  return (
    <section className="grid single-panel">
      {!historyLoaded && !historyError && <PageSkeleton />}
      {!historyLoaded && historyError && (
        <Alert
          color="red"
          title="Could not load usage history"
          icon={<IconAlertTriangle size={20} />}
        >
          {historyError}
        </Alert>
      )}
      {historyLoaded && (
        <article className="panel usage-history">
          <div className="panel-heading">
            <div>
              <p className="panel-label">History</p>
              <h2>Daily usage</h2>
            </div>
            <TextInput
              className="month-picker"
              label="Month"
              type="month"
              value={monthFilter}
              onChange={(event) => selectMonth(event.target.value)}
            />
          </div>
          <form
            className="date-filter"
            onSubmit={(event) => {
              event.preventDefault()
              void loadHistory(from, to)
            }}
          >
            <TextInput
              label="From"
              type="date"
              value={from}
              onChange={(event) => setFrom(event.target.value)}
            />
            <TextInput
              label="To"
              type="date"
              value={to}
              min={from}
              onChange={(event) => setTo(event.target.value)}
            />
            <Button
              color="dark"
              type="submit"
              loading={historyLoading}
            >
              Apply range
            </Button>
          </form>
          {historyError && <p className="history-error">{historyError}</p>}
          <div className="history-total">
            <span>
              {history.from} – {history.to}
            </span>
            <strong>{formatBytes(history.totalBytes)}</strong>
          </div>
          <div className="history-tools">
            <SegmentedControl
              className="granularity-control"
              value={granularity}
              data={[
                { value: 'hour', label: 'Hour' },
                { value: 'day', label: 'Day' },
                { value: 'week', label: 'Week' },
                { value: 'month', label: 'Month' },
              ]}
              onChange={(value) => void changeGranularity(value)}
            />
            <Menu
              shadow="md"
              position="bottom-end"
            >
              <Menu.Target>
                <Button
                  variant="default"
                  leftSection={<IconDownload size={16} />}
                >
                  Export
                </Button>
              </Menu.Target>
              <Menu.Dropdown>
                <Menu.Label>Download usage data</Menu.Label>
                <Menu.Item
                  component="a"
                  href={usageCSVURL(from, to, granularity)}
                  leftSection={<IconFileTypeCsv size={17} />}
                >
                  CSV spreadsheet
                </Menu.Item>
                <Menu.Item
                  component="a"
                  href={usageJSONURL(from, to, granularity)}
                  leftSection={<IconJson size={17} />}
                >
                  JSON data
                </Menu.Item>
              </Menu.Dropdown>
            </Menu>
          </div>
          {series && <UsageInsights series={series} />}
          {!!series?.points.length && (
            <Suspense fallback={<ChartSkeleton />}>
              {granularity === 'hour' ? (
                <UsageHeatmap series={series} />
              ) : (
                <UsageBars series={series} />
              )}
            </Suspense>
          )}
          {!series?.points.length && (
            <div className="empty-chart">
              No stored readings exist for this period. History starts when the collector begins
              recording.
            </div>
          )}
        </article>
      )}
    </section>
  )
}

function UsageInsights({ series }: { series: UsageSeries }) {
  const hasPoints = series.points.length > 0
  const changeLabel = series.previousTotalBytes
    ? `${series.changePercentage >= 0 ? '+' : ''}${series.changePercentage.toFixed(1)}%`
    : 'No earlier data'
  return (
    <div className="usage-insights">
      <div>
        <span>Period change</span>
        <strong className={series.changePercentage > 0 ? 'trend-up' : 'trend-down'}>
          {series.changePercentage > 0 ? (
            <IconTrendingUp size={17} />
          ) : (
            <IconTrendingDown size={17} />
          )}
          {changeLabel}
        </strong>
      </div>
      <div>
        <span>Daily average</span>
        <strong>{hasPoints ? formatBytes(series.totalBytes / series.points.length) : '—'}</strong>
      </div>
      <div>
        <span>Peak usage</span>
        <strong>
          {hasPoints
            ? formatBytes(Math.max(...series.points.map((point) => point.totalBytes)))
            : '—'}
        </strong>
      </div>
    </div>
  )
}

function ChartSkeleton() {
  return (
    <div
      className="chart-loading"
      role="status"
      aria-live="polite"
    >
      <Skeleton
        height={250}
        radius="md"
      />
      <span className="sr-only">Loading usage chart</span>
    </div>
  )
}
