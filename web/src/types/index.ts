export type UsageSummary = {
  period: string
  available: boolean
  downloadBytes: number | null
  uploadBytes: number | null
  totalBytes: number | null
  activeDevices: number | null
  unavailableReason?: string
}

export type SystemStatus = {
  routerConfigured: boolean
  routerAddress: string
  routerAdapter: string
  collectorState:
    | 'not-configured'
    | 'worker-offline'
    | 'awaiting-interface'
    | 'starting'
    | 'running'
    | 'stale'
    | 'error'
  lastCollectedAt: string | null
  collectionIntervalSeconds: number
  timezone: string
  maintenance: MaintenanceWindow | null
  worker: {
    source: string
    instanceId: string
    startedAt: string
    heartbeatAt: string
    lastAttemptAt: string | null
    lastSuccessAt: string | null
    lastError: string
    consecutiveFailures: number
  } | null
}

export type MaintenanceWindow = {
  id: number
  source: string
  kind: 'one-off' | 'weekly'
  label: string
  startsAt: string | null
  endsAt: string | null
  weekdays: number[]
  startMinute: number | null
  durationMinutes: number | null
  timezone: string
  createdBy: string
  createdAt: string
  cancelledBy: string
  cancelledAt: string | null
}

export type MaintenanceState = {
  active: MaintenanceWindow | null
  windows: MaintenanceWindow[]
}

export type NotificationPreferences = {
  collectorEnabled: boolean
  dataPlanEnabled: boolean
  deviceEnabled: boolean
  reportEnabled: boolean
  updatedAt: string
}

export type AlertReadState = {
  /** Alerts marked read one by one. */
  readIds: string[]
  /** Alerts marked unread after the watermark already covered them. */
  unreadIds: string[]
  /** "Mark all read" watermark: alerts at or before this time are read. */
  readUpTo: string | null
}

export type AlertState = AlertReadState & {
  preferences: NotificationPreferences
}

export type AlertKind =
  | 'collector_failed'
  | 'plan_threshold'
  | 'plan_projection'
  | 'network_degraded'
  | 'device_new'
  | 'counter_reset'
  | 'collection_gap'
  | 'device_collection_failed'
  | 'report_ready'

/** An alert evaluated and stored by the worker. It is open while `resolvedAt` is null. */
export type ServerAlert = {
  id: number
  source: string
  kind: AlertKind
  severity: 'info' | 'warning' | 'critical'
  title: string
  message: string
  firstSeenAt: string
  lastSeenAt: string
  resolvedAt: string | null
  maintenanceWindowId: number | null
  /** Raised during maintenance, so it must not be notified or shown as urgent. */
  suppressed: boolean
  data: Record<string, unknown>
}

export type CollectorEvent = {
  id: number
  occurredAt: string
  eventType: string
  message: string
  maintenanceWindowId?: number | null
  /** Recorded during a maintenance window, so it must not be shown as critical. */
  suppressed?: boolean
}

export type NetworkQualityReading = {
  id: number
  recordedAt: string
  gatewayReachable: boolean
  gatewayLatencyMs: number | null
  gatewayLossPercent: number
  internetReachable: boolean
  internetLatencyMs: number | null
  internetLossPercent: number
  dnsReachable: boolean
  dnsLatencyMs: number | null
}

export type NetworkQualityHistory = {
  hours: number
  readings: NetworkQualityReading[]
}

export type DailyUsage = {
  date: string
  downloadBytes: number
  uploadBytes: number
  totalBytes: number
}
export type UsageHistory = {
  from: string
  to: string
  available: boolean
  downloadBytes: number
  uploadBytes: number
  totalBytes: number
  days: DailyUsage[]
}
export type Device = {
  id: number
  macAddress: string
  hostname: string
  displayName: string
  manufacturer: string
  ownerName: string
  category: string
  ipAddress: string
  ssidName: string
  connectionType: string
  connectionBand: '2.4 GHz' | '5 GHz' | 'Ethernet' | 'Unknown'
  firstSeenAt: string
  lastSeenAt: string
  online: boolean
  statusAt: string | null
  archivedAt: string | null
  blockedAt: string | null
  blockPending: boolean
}
export type DeviceSort =
  'name' | 'lastSeen' | 'firstSeen' | 'status' | 'ipAddress' | 'owner' | 'category' | 'ssid'
export type SortDirection = 'asc' | 'desc'
export type DataPlan = {
  allowanceBytes: number
  billingDay: number
  alertThresholds: number[]
  updatedAt: string
}
export type PlanUsage = {
  configured: boolean
  cycleStart: string
  cycleEnd: string
  allowanceBytes: number
  usedBytes: number
  remainingBytes: number
  dailyBudgetBytes: number
  projectedBytes: number
  usedPercentage: number
  remainingDays: number
  projectedExhaustionDate: string
  alertThresholds: number[]
}
export type UsageSeries = {
  from: string
  to: string
  granularity: 'hour' | 'day' | 'week' | 'month'
  totalBytes: number
  previousTotalBytes: number
  changePercentage: number
  points: Array<{
    period: string
    downloadBytes: number
    uploadBytes: number
    totalBytes: number
    readingCount: number
  }>
}
export type ReportSchedule = {
  frequency: 'off' | 'weekly' | 'monthly'
  weekday: number
  monthDay: number
  updatedAt: string
  nextReportAt: string
}
export type GeneratedReport = {
  id: number
  frequency: 'weekly' | 'monthly'
  periodStart: string
  periodEnd: string
  downloadBytes: number
  uploadBytes: number
  totalBytes: number
  readingCount: number
  generatedAt: string
}
export type RouterCapabilities = {
  adapter: string
  connectionCounters: boolean
  connectedDevices: boolean
  perDeviceCounters: boolean
  deviceBlocking: boolean
  perDeviceUsageReason: string
}
export type RouterScan = {
  id: number
  source: string
  requestedAt: string
  startedAt: string | null
  completedAt: string | null
  error: string
  result: {
    landingPath: string
    assetPaths: string[]
    pagePaths: string[]
    dataFields: string[]
    structures: string[]
    counterPages: Array<{
      path: string
      fields: string[]
      structures: string[]
      references: string[]
      initClues: string[]
    }>
  }
}
export type DeviceDetail = {
  device: Device
  addresses: Array<{ ipAddress: string; firstSeenAt: string; lastSeenAt: string }>
}
export type DeviceHistory = {
  deviceId: number
  from: string
  to: string
  days: Array<{
    date: string
    firstSeenAt: string
    lastSeenAt: string
    onlineSamples: number
    totalSamples: number
    onlineSessions: number
    estimatedOnlineSeconds: number
  }>
  events: Array<{
    occurredAt: string
    eventType: 'joined' | 'disconnected' | 'returned'
  }>
  usage: {
    available: boolean
    reason: string
    downloadBytes: number
    uploadBytes: number
    totalBytes: number
    days: Array<{
      date: string
      downloadBytes: number
      uploadBytes: number
      totalBytes: number
      readingCount: number
    }>
  }
}
