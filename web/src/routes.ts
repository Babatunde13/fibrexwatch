import {
  IconActivityHeartbeat,
  IconBell,
  IconBulb,
  IconChartDonut,
  IconDevices,
  IconFileSearch,
  IconGauge,
  IconReportAnalytics,
  IconSettings,
} from '@tabler/icons-react'

export type PageRoute =
  | 'overview'
  | 'analytics'
  | 'devices'
  | 'insights'
  | 'reports'
  | 'alerts'
  | 'inspector'
  | 'health'
  | 'settings'

export const pageRoutes: Array<{
  page: PageRoute
  path: string
  label: string
  icon: typeof IconGauge
  title: string
  description: string
}> = [
  {
    page: 'overview',
    path: '/',
    label: 'Overview',
    icon: IconGauge,
    title: 'Network overview',
    description: 'Your fibre usage, devices, and router health at a glance.',
  },
  {
    page: 'analytics',
    path: '/analytics',
    label: 'Analytics',
    icon: IconChartDonut,
    title: 'Usage analytics',
    description: 'Explore usage patterns, compare periods, and export your history.',
  },
  {
    page: 'devices',
    path: '/devices',
    label: 'Devices',
    icon: IconDevices,
    title: 'Connected devices',
    description: 'Identify, organise, and review devices seen on your network.',
  },
  {
    page: 'insights',
    path: '/insights',
    label: 'Insights',
    icon: IconBulb,
    title: 'Usage insights',
    description: 'See meaningful changes, forecasts, and network findings in plain language.',
  },
  {
    page: 'reports',
    path: '/reports',
    label: 'Reports',
    icon: IconReportAnalytics,
    title: 'Usage reports',
    description: 'Generate clear weekly and monthly statements from your stored readings.',
  },
  {
    page: 'alerts',
    path: '/alerts',
    label: 'Alerts',
    icon: IconBell,
    title: 'Alerts',
    description: 'Review collector incidents, allowance warnings, and device notifications.',
  },
  {
    page: 'inspector',
    path: '/router-inspector',
    label: 'Inspector',
    icon: IconFileSearch,
    title: 'Router Inspector',
    description: 'Safely inventory sanitized pages and capabilities exposed by your router.',
  },
  {
    page: 'health',
    path: '/network-health',
    label: 'Network health',
    icon: IconActivityHeartbeat,
    title: 'Network health',
    description: 'Monitor collection freshness, router reachability, and service status.',
  },
  {
    page: 'settings',
    path: '/settings',
    label: 'Settings',
    icon: IconSettings,
    title: 'Settings',
    description: 'Configure your data plan and local dashboard preferences.',
  },
]

export const mobilePrimaryPages: PageRoute[] = ['overview', 'analytics', 'devices', 'health']
export const mobileMorePages: PageRoute[] = [
  'insights',
  'reports',
  'alerts',
  'inspector',
  'settings',
]

export function routeFromPath(pathname: string): PageRoute {
  return pageRoutes.find((route) => route.path === pathname)?.page ?? 'overview'
}
