import { Alert, Button, Group, Skeleton, Text } from '@mantine/core'
import { IconAlertTriangle, IconCalendarStats, IconCloudOff } from '@tabler/icons-react'
import type { LoadState } from '../hooks/useDashboardData'

/** Loading, connection and collector notices shown above every page. */
export function DashboardNotices({
  state,
  online,
  stale,
  refreshError,
  onDismissRefreshError,
}: {
  state: LoadState
  online: boolean
  stale: boolean
  refreshError: string
  onDismissRefreshError: () => void
}) {
  return (
    <>
      {state.kind === 'loading' && (
        <section
          className="loading-grid"
          aria-label="Loading dashboard"
        >
          {Array.from({ length: 6 }, (_, index) => (
            <Skeleton
              key={index}
              height={148}
              radius="lg"
            />
          ))}
        </section>
      )}

      {state.kind === 'error' && (
        <Alert
          className="dashboard-alert"
          color="red"
          title="Something went wrong"
          icon={<IconAlertTriangle size={20} />}
        >
          {state.message}. Verify that the local API is running and accessible.
        </Alert>
      )}

      {!online && (
        <Alert
          className="dashboard-alert"
          color="red"
          title="You are offline"
          icon={<IconCloudOff size={20} />}
        >
          Live updates are paused. The dashboard will reconnect automatically when the network
          returns.
        </Alert>
      )}

      {online && state.kind === 'ready' && (stale || refreshError) && (
        <Alert
          className="dashboard-alert"
          color="orange"
          title={stale ? 'Dashboard data may be stale' : 'Live refresh failed'}
          icon={<IconAlertTriangle size={20} />}
          withCloseButton
          onClose={onDismissRefreshError}
        >
          <Group
            justify="space-between"
            align="center"
          >
            <Text size="sm">
              {refreshError || 'No successful refresh has completed in the last 90 seconds.'}
            </Text>
            <Button
              size="xs"
              variant="light"
              color="orange"
              onClick={() => window.location.reload()}
            >
              Retry now
            </Button>
          </Group>
        </Alert>
      )}

      {state.kind === 'ready' && state.status.maintenance && (
        <Alert
          className="dashboard-alert"
          color="orange"
          title="Maintenance mode active"
          icon={<IconCalendarStats size={18} />}
        >
          {state.status.maintenance.label}. Expected outage alerts are suppressed while all
          measurements and events continue recording.
        </Alert>
      )}
      {state.kind === 'ready' && !state.usage.available && (
        <Alert
          className="dashboard-alert"
          color="yellow"
          title="Router collection is not active yet"
          icon={<IconAlertTriangle size={20} />}
        >
          {state.usage.unavailableReason}
        </Alert>
      )}
    </>
  )
}
