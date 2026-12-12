import { Badge, Button, Loader } from '@mantine/core'
import { IconRefresh, IconWifi } from '@tabler/icons-react'
import { useRole } from '../role'
import type { SystemStatus } from '../types'

export function SystemStatusPanel({
  status,
  collecting,
  onCollect,
}: {
  status: SystemStatus
  collecting: boolean
  onCollect: () => void
}) {
  const { canAdmin } = useRole()
  return (
    <section className="grid single-panel">
      <article className="panel status-panel">
        <div className="collector-heading">
          <span className={`collector-icon ${status.collectorState === 'running' ? 'online' : ''}`}>
            <IconWifi size={22} />
          </span>
          <div>
            <p className="panel-label">Collector</p>
            <h2>System status</h2>
          </div>
          <Badge
            ml="auto"
            color={status.collectorState === 'running' ? 'teal' : 'orange'}
            variant="light"
          >
            {status.collectorState.replaceAll('-', ' ')}
          </Badge>
        </div>
        <dl>
          <div>
            <dt>Adapter</dt>
            <dd>{status.routerAdapter}</dd>
          </div>
          <div>
            <dt>Router</dt>
            <dd>{status.routerAddress || 'Not configured'}</dd>
          </div>
          <div>
            <dt>Interval</dt>
            <dd>{status.collectionIntervalSeconds}s</dd>
          </div>
          <div>
            <dt>Last reading</dt>
            <dd>
              {status.lastCollectedAt
                ? new Date(status.lastCollectedAt).toLocaleTimeString()
                : 'None'}
            </dd>
          </div>
          <div>
            <dt>Timezone</dt>
            <dd>{status.timezone}</dd>
          </div>
        </dl>
        <Button
          className="collect-button"
          color="dark"
          leftSection={
            collecting ? (
              <Loader
                size={15}
                color="gray"
              />
            ) : (
              <IconRefresh size={17} />
            )
          }
          disabled={!canAdmin || collecting || status.collectorState === 'worker-offline'}
          onClick={onCollect}
        >
          {collecting ? 'Collecting…' : 'Collect now'}
        </Button>
      </article>
    </section>
  )
}
