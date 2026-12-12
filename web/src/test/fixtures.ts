import type {
  AlertReadState,
  AlertState,
  Device,
  NetworkQualityReading,
  NotificationPreferences,
  PlanUsage,
  RouterCapabilities,
  ServerAlert,
  SystemStatus,
  UsageSeries,
  UsageSummary,
} from '../types'

// Synthetic data only. MAC addresses use the 00:00:5E:00:53 documentation range (RFC 7042).

export const makeDevice = (overrides: Partial<Device> = {}): Device => ({
  id: 1,
  macAddress: '00:00:5E:00:53:01',
  hostname: 'example-laptop',
  displayName: 'Example laptop',
  manufacturer: '',
  ownerName: '',
  category: '',
  ipAddress: '192.0.2.10',
  ssidName: '',
  connectionType: '',
  connectionBand: '5 GHz',
  firstSeenAt: '2020-01-01T00:00:00Z',
  lastSeenAt: '2020-01-02T00:00:00Z',
  online: true,
  statusAt: null,
  archivedAt: null,
  blockedAt: null,
  blockPending: false,
  ...overrides,
})

export const makeAlert = (overrides: Partial<ServerAlert> = {}): ServerAlert => ({
  id: 1,
  source: 'test',
  kind: 'collector_failed',
  severity: 'critical',
  title: 'Collector failed',
  message: 'The router did not answer.',
  firstSeenAt: '2020-01-01T10:00:00Z',
  lastSeenAt: '2020-01-01T10:00:00Z',
  resolvedAt: null,
  maintenanceWindowId: null,
  suppressed: false,
  data: {},
  ...overrides,
})

export const preferences: NotificationPreferences = {
  collectorEnabled: true,
  dataPlanEnabled: true,
  deviceEnabled: true,
  reportEnabled: true,
  updatedAt: '2020-01-01T00:00:00Z',
}

export const unreadState: AlertReadState = { readIds: [], unreadIds: [], readUpTo: null }

export const makeAlertState = (overrides: Partial<AlertState> = {}): AlertState => ({
  ...unreadState,
  preferences,
  ...overrides,
})

export const makeStatus = (overrides: Partial<SystemStatus> = {}): SystemStatus => ({
  routerConfigured: true,
  routerAddress: '192.0.2.1',
  routerAdapter: 'mock',
  collectorState: 'running',
  lastCollectedAt: '2020-01-01T10:00:00Z',
  collectionIntervalSeconds: 60,
  timezone: 'UTC',
  maintenance: null,
  worker: {
    source: 'test',
    instanceId: 'worker-1',
    startedAt: '2020-01-01T09:00:00Z',
    heartbeatAt: '2020-01-01T10:00:00Z',
    lastAttemptAt: null,
    lastSuccessAt: null,
    lastError: '',
    consecutiveFailures: 0,
  },
  ...overrides,
})

export const makeUsage = (overrides: Partial<UsageSummary> = {}): UsageSummary => ({
  period: '2020-01',
  available: true,
  downloadBytes: 3 * 1024 ** 3,
  uploadBytes: 1024 ** 3,
  totalBytes: 4 * 1024 ** 3,
  activeDevices: 7,
  ...overrides,
})

export const makePlanUsage = (overrides: Partial<PlanUsage> = {}): PlanUsage => ({
  configured: true,
  cycleStart: '2020-01-01',
  cycleEnd: '2020-01-31',
  allowanceBytes: 500 * 1024 ** 3,
  usedBytes: 100 * 1024 ** 3,
  remainingBytes: 400 * 1024 ** 3,
  dailyBudgetBytes: 20 * 1024 ** 3,
  projectedBytes: 300 * 1024 ** 3,
  usedPercentage: 20,
  remainingDays: 20,
  projectedExhaustionDate: '',
  alertThresholds: [50, 75, 90, 100],
  ...overrides,
})

export const emptySeries: UsageSeries = {
  from: '2020-01-01',
  to: '2020-01-31',
  granularity: 'day',
  totalBytes: 0,
  previousTotalBytes: 0,
  changePercentage: 0,
  points: [],
}

export const makeCapabilities = (
  overrides: Partial<RouterCapabilities> = {},
): RouterCapabilities => ({
  adapter: 'mock',
  connectionCounters: true,
  connectedDevices: true,
  perDeviceCounters: false,
  deviceBlocking: false,
  perDeviceUsageReason: '',
  ...overrides,
})

export const makeReading = (
  overrides: Partial<NetworkQualityReading> = {},
): NetworkQualityReading => ({
  id: 1,
  recordedAt: '2020-01-01T10:00:00Z',
  gatewayReachable: true,
  gatewayLatencyMs: 2,
  gatewayLossPercent: 0,
  internetReachable: true,
  internetLatencyMs: 25,
  internetLossPercent: 0,
  dnsReachable: true,
  dnsLatencyMs: 12,
  ...overrides,
})
