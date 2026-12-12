import type { ReactNode } from 'react'
import { Alert, Button, Group, RingProgress, Text } from '@mantine/core'
import {
  IconAlertTriangle,
  IconCalendarStats,
  IconDeviceDesktopAnalytics,
  IconDownload,
  IconGauge,
  IconReportAnalytics,
  IconSparkles,
  IconUpload,
} from '@tabler/icons-react'
import { Metric } from '../components/Metric'
import type { PlanUsage, UsageSummary } from '../types'
import { formatBytes } from '../utils/format'

export function OverviewPage({
  usage,
  month,
  planUsage,
  newDeviceCount,
  newReportCount,
  onViewReport,
  children,
}: {
  usage: UsageSummary
  month: UsageSummary
  planUsage: PlanUsage | null
  newDeviceCount: number
  newReportCount: number
  onViewReport: () => void
  children: ReactNode
}) {
  return (
    <>
      {newReportCount > 0 && (
        <Alert
          className="dashboard-alert"
          color="teal"
          title="A new usage report is ready"
          icon={<IconReportAnalytics size={20} />}
        >
          <Group justify="space-between">
            <Text size="sm">The worker saved a new immutable report snapshot.</Text>
            <Button
              size="xs"
              variant="light"
              color="teal"
              onClick={onViewReport}
            >
              View report
            </Button>
          </Group>
        </Alert>
      )}

      {planUsage?.configured &&
        planUsage.alertThresholds.some((threshold) => planUsage.usedPercentage >= threshold) && (
          <Alert
            className="dashboard-alert"
            color="orange"
            title="Data-plan threshold reached"
            icon={<IconAlertTriangle size={20} />}
          >
            You have used {planUsage.usedPercentage.toFixed(1)}% of this billing cycle’s allowance.
          </Alert>
        )}

      <section
        className="metrics"
        aria-label="Today's usage"
      >
        <Metric
          label="Used today"
          value={formatBytes(usage.totalBytes)}
          icon={<IconGauge size={20} />}
          featured
        />
        <Metric
          label={`Used in ${month.period}`}
          value={formatBytes(month.totalBytes)}
          icon={<IconCalendarStats size={20} />}
        />
        <Metric
          label="Downloaded"
          value={formatBytes(usage.downloadBytes)}
          icon={<IconDownload size={20} />}
        />
        <Metric
          label="Uploaded"
          value={formatBytes(usage.uploadBytes)}
          icon={<IconUpload size={20} />}
        />
        <Metric
          label="Online devices"
          value={usage.activeDevices?.toString() ?? 'Unavailable'}
          icon={<IconDeviceDesktopAnalytics size={20} />}
        />
        <Metric
          label="New in 24 hours"
          value={newDeviceCount.toString()}
          icon={<IconSparkles size={20} />}
        />
      </section>

      {planUsage?.configured && (
        <section className="plan-overview-card">
          <div className="plan-ring">
            <RingProgress
              size={112}
              thickness={10}
              roundCaps
              sections={[{ value: Math.min(planUsage.usedPercentage, 100), color: 'mtn.5' }]}
              label={
                <Text
                  ta="center"
                  fw={800}
                  size="lg"
                >
                  {planUsage.usedPercentage.toFixed(0)}%
                </Text>
              }
            />
            <div>
              <span>Current allowance</span>
              <strong>{formatBytes(planUsage.allowanceBytes)}</strong>
              <small>{planUsage.remainingDays} days left in this cycle</small>
            </div>
          </div>
          <div className="plan-quick-stats">
            <div>
              <span>Remaining</span>
              <strong>{formatBytes(planUsage.remainingBytes)}</strong>
            </div>
            <div>
              <span>Daily budget</span>
              <strong>{formatBytes(planUsage.dailyBudgetBytes)}</strong>
            </div>
            <div>
              <span>Projected</span>
              <strong>{formatBytes(planUsage.projectedBytes)}</strong>
            </div>
          </div>
        </section>
      )}
      {planUsage?.projectedExhaustionDate && (
        <Alert
          className="dashboard-alert"
          color="orange"
          title="Allowance may run out early"
          icon={<IconAlertTriangle size={20} />}
        >
          At the current rate, the plan is projected to finish around{' '}
          {planUsage.projectedExhaustionDate}.
        </Alert>
      )}

      {children}
    </>
  )
}
