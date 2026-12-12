import { lazy, Suspense, useCallback } from 'react'
import { Alert } from '@mantine/core'
import { IconAlertTriangle } from '@tabler/icons-react'
import { DashboardNotices } from './components/DashboardNotices'
import { DeviceDialogs } from './components/DeviceDialogs'
import { PageSkeleton } from './components/PageSkeleton'
import { Sidebar } from './components/Sidebar'
import { SystemStatusPanel } from './components/SystemStatusPanel'
import { Topbar } from './components/Topbar'
import { useAlerts } from './hooks/useAlerts'
import { useCollectNow } from './hooks/useCollectNow'
import { useCollectorEvents } from './hooks/useCollectorEvents'
import { useDashboardData } from './hooks/useDashboardData'
import { useDeviceDialogs } from './hooks/useDeviceDialogs'
import { useDevices } from './hooks/useDevices'
import { useNow } from './hooks/useNow'
import { useOnline } from './hooks/useOnline'
import { usePage } from './hooks/usePage'
import { usePlanForm } from './hooks/usePlanForm'
import { useUsageHistory } from './hooks/useUsageHistory'
import { AnalyticsPage } from './pages/AnalyticsPage'
import { OverviewPage } from './pages/OverviewPage'
import { SettingsPage } from './pages/SettingsPage'
import type { PageRoute } from './routes'
import type { UsageSummary } from './types'

const DevicesPage = lazy(() =>
  import('./pages/DevicesPage').then((module) => ({ default: module.DevicesPage })),
)
const NetworkHealthPage = lazy(() =>
  import('./components/NetworkHealthPage').then((module) => ({
    default: module.NetworkHealthPage,
  })),
)
const InsightsPage = lazy(() =>
  import('./components/InsightsPage').then((module) => ({ default: module.InsightsPage })),
)
const AlertsPage = lazy(() =>
  import('./components/AlertsPage').then((module) => ({ default: module.AlertsPage })),
)
const RouterInspectorPage = lazy(() =>
  import('./components/RouterInspectorPage').then((module) => ({
    default: module.RouterInspectorPage,
  })),
)
const ReportsPage = lazy(() =>
  import('./components/ReportsPage').then((module) => ({ default: module.ReportsPage })),
)

/** Dashboard layout: it picks the page to show and passes each page the data it needs. */
export function App({ onLogout }: { onLogout: () => Promise<void> }) {
  const { page, route, openPage } = usePage()
  const now = useNow()
  const online = useOnline()
  const alerts = useAlerts()
  const events = useCollectorEvents(page === 'health')
  const deviceState = useDevices(page === 'devices')
  const dialogs = useDeviceDialogs()
  const dashboard = useDashboardData({
    page,
    hiddenDevicesVisible: page === 'devices' && deviceState.view === 'archived',
    loadDevices: deviceState.loadDevices,
    loadAlertState: alerts.loadState,
    refreshEvents: events.refresh,
  })
  const { state, planUsage, lastUpdatedAt, updateData } = dashboard
  const planForm = usePlanForm(dashboard.dataPlan, (dataPlan, savedPlanUsage) => {
    dashboard.setDataPlan(dataPlan)
    if (savedPlanUsage) dashboard.setPlanUsage(savedPlanUsage)
  })
  const usageHistory = useUsageHistory(
    state.kind === 'ready' && (page === 'analytics' || page === 'insights'),
    useCallback((month: UsageSummary) => updateData({ month }), [updateData]),
  )
  const { collecting, collectNow } = useCollectNow(({ history, ...data }) => {
    updateData(data)
    usageHistory.refreshHistory(history)
  })

  const navigate = (nextPage: PageRoute, path: string) => {
    if (nextPage === 'reports') alerts.markReportsRead()
    openPage(nextPage, path)
  }

  const statusPanel = state.kind === 'ready' && (
    <SystemStatusPanel
      status={state.status}
      collecting={collecting}
      onCollect={() => void collectNow(state.month.period, usageHistory.history)}
    />
  )

  return (
    <div className="dashboard-shell">
      <Sidebar
        page={page}
        newReportCount={alerts.newReportCount}
        collectorState={state.kind === 'ready' ? state.status.collectorState : undefined}
        onNavigate={navigate}
      />
      <main
        className="dashboard-main"
        id="main-content"
      >
        <Topbar
          title={route.title}
          description={route.description}
          lastUpdatedAt={lastUpdatedAt}
          now={now}
          onLogout={onLogout}
        />
        <DashboardNotices
          state={state}
          online={online}
          stale={lastUpdatedAt !== null && now - lastUpdatedAt.getTime() > 90_000}
          refreshError={dashboard.refreshError}
          onDismissRefreshError={dashboard.clearRefreshError}
        />

        {state.kind === 'ready' && (
          <Suspense fallback={<PageSkeleton />}>
            {page === 'overview' && (
              <OverviewPage
                usage={state.usage}
                month={state.month}
                planUsage={planUsage}
                newDeviceCount={deviceState.newDeviceCount}
                newReportCount={alerts.newReportCount}
                onViewReport={() => navigate('reports', '/reports')}
              >
                {statusPanel}
              </OverviewPage>
            )}
            {page === 'analytics' && <AnalyticsPage usageHistory={usageHistory} />}
            {page === 'devices' && (
              <DevicesPage
                deviceState={deviceState}
                dialogs={dialogs}
              />
            )}
            {page === 'insights' && usageHistory.historyError && (
              <LoadError title="Could not calculate insights">
                {usageHistory.historyError}
              </LoadError>
            )}
            {page === 'insights' &&
              !usageHistory.historyError &&
              (usageHistory.historyLoaded ? (
                <InsightsPage
                  usage={state.usage}
                  series={usageHistory.series}
                  plan={planUsage}
                  devices={deviceState.devices}
                  status={state.status}
                  newDeviceCount={deviceState.newDeviceCount}
                />
              ) : (
                <PageSkeleton />
              ))}
            {page === 'reports' && <ReportsPage />}
            {page === 'alerts' && alerts.error && (
              <LoadError title="Could not load alerts">{alerts.error}</LoadError>
            )}
            {page === 'alerts' &&
              (alerts.alerts ? (
                <AlertsPage
                  alerts={alerts.alerts.alerts}
                  hasMore={alerts.alerts.hasMore}
                  readState={alerts.readState}
                  onReadStateChange={alerts.setReadState}
                  status={state.status}
                  preferences={alerts.preferences}
                  onPreferencesChange={alerts.setPreferences}
                />
              ) : (
                !alerts.error && <PageSkeleton />
              ))}
            {page === 'inspector' && <RouterInspectorPage />}
            {page === 'health' && events.error && (
              <LoadError title="Could not load network history">{events.error}</LoadError>
            )}
            {page === 'health' &&
              (events.loaded ? (
                <Suspense fallback={<PageSkeleton />}>
                  <NetworkHealthPage
                    status={state.status}
                    events={events.events}
                    now={now}
                  />
                </Suspense>
              ) : (
                !events.error && <PageSkeleton />
              ))}
            {page === 'health' && statusPanel}
            {page === 'settings' && (
              <SettingsPage
                planForm={planForm}
                planUsage={planUsage}
              />
            )}
          </Suspense>
        )}
        {state.kind === 'ready' && (
          <DeviceDialogs
            dialogs={dialogs}
            onSave={deviceState.saveDevice}
            onLifecycle={deviceState.changeLifecycle}
          />
        )}
      </main>
    </div>
  )
}

function LoadError({ title, children }: { title: string; children: string }) {
  return (
    <Alert
      color="red"
      title={title}
      icon={<IconAlertTriangle size={20} />}
    >
      {children}
    </Alert>
  )
}
