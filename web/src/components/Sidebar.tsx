import { Badge, Menu } from '@mantine/core'
import { IconDots, IconWifi } from '@tabler/icons-react'
import { mobileMorePages, mobilePrimaryPages, pageRoutes, type PageRoute } from '../routes'
import type { SystemStatus } from '../types'

export function Sidebar({
  page,
  newReportCount,
  collectorState,
  onNavigate,
}: {
  page: PageRoute
  newReportCount: number
  /** Undefined until the first load finishes. */
  collectorState: SystemStatus['collectorState'] | undefined
  onNavigate: (page: PageRoute, path: string) => void
}) {
  return (
    <aside className="dashboard-sidebar">
      <div className="sidebar-brand">
        <span className="brand-mark">
          <IconWifi size={24} />
        </span>
        <div>
          <strong>FibreX</strong>
          <small>Network console</small>
        </div>
      </div>
      <nav
        className="sidebar-nav desktop-nav"
        aria-label="Dashboard sections"
      >
        {pageRoutes.map((route) => {
          const NavIcon = route.icon
          return (
            <a
              key={route.page}
              href={route.path}
              className={page === route.page ? 'active' : undefined}
              aria-current={page === route.page ? 'page' : undefined}
              aria-label={
                route.page === 'reports' && newReportCount
                  ? `${route.label}, ${newReportCount} new report`
                  : route.label
              }
              onClick={(event) => {
                event.preventDefault()
                onNavigate(route.page, route.path)
              }}
            >
              <NavIcon size={19} /> <span>{route.label}</span>
              {route.page === 'reports' && newReportCount > 0 && (
                <span className="nav-notification">{newReportCount}</span>
              )}
            </a>
          )
        })}
      </nav>
      <nav
        className="mobile-nav"
        aria-label="Mobile dashboard sections"
      >
        {pageRoutes
          .filter((route) => mobilePrimaryPages.includes(route.page))
          .map((route) => {
            const NavIcon = route.icon
            return (
              <a
                key={route.page}
                href={route.path}
                className={page === route.page ? 'active' : undefined}
                aria-current={page === route.page ? 'page' : undefined}
                onClick={(event) => {
                  event.preventDefault()
                  onNavigate(route.page, route.path)
                }}
              >
                <NavIcon size={20} /> <span>{route.label}</span>
              </a>
            )
          })}
        <Menu
          position="top-end"
          width={210}
          shadow="md"
        >
          <Menu.Target>
            <button
              type="button"
              className={mobileMorePages.includes(page) ? 'active' : undefined}
              aria-label="More dashboard sections"
            >
              <IconDots size={20} /> <span>More</span>
              {newReportCount > 0 && <span className="nav-notification">{newReportCount}</span>}
            </button>
          </Menu.Target>
          <Menu.Dropdown>
            <Menu.Label>More sections</Menu.Label>
            {pageRoutes
              .filter((route) => mobileMorePages.includes(route.page))
              .map((route) => {
                const NavIcon = route.icon
                return (
                  <Menu.Item
                    key={route.page}
                    leftSection={<NavIcon size={17} />}
                    rightSection={
                      route.page === 'reports' && newReportCount > 0 ? (
                        <Badge
                          size="xs"
                          color="teal"
                        >
                          {newReportCount}
                        </Badge>
                      ) : undefined
                    }
                    onClick={() => onNavigate(route.page, route.path)}
                  >
                    {route.label}
                  </Menu.Item>
                )
              })}
          </Menu.Dropdown>
        </Menu>
      </nav>
      <div className="sidebar-status">
        <span className={`status-dot ${collectorState === 'running' ? 'online' : ''}`} />
        <div>
          <strong>{collectorState?.replaceAll('-', ' ') ?? 'Connecting'}</strong>
          <small>Collector status</small>
        </div>
      </div>
    </aside>
  )
}
