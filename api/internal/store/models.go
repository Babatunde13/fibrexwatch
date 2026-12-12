package store

import (
	"encoding/json"
	"time"
)

type UsageSummary struct {
	DownloadBytes int64
	UploadBytes   int64
	ReadingCount  int64
	ActiveDevices int64
}
type DailyUsage struct {
	Date          time.Time
	DownloadBytes int64
	UploadBytes   int64
	ReadingCount  int64
}
type UsagePoint struct {
	Period        time.Time
	DownloadBytes int64
	UploadBytes   int64
	ReadingCount  int64
}
type WorkerStatus struct {
	Source              string     `json:"source"`
	InstanceID          string     `json:"instanceId"`
	StartedAt           time.Time  `json:"startedAt"`
	HeartbeatAt         time.Time  `json:"heartbeatAt"`
	LastAttemptAt       *time.Time `json:"lastAttemptAt"`
	LastSuccessAt       *time.Time `json:"lastSuccessAt"`
	LastError           string     `json:"lastError"`
	ConsecutiveFailures int        `json:"consecutiveFailures"`
}
type CollectorEvent struct {
	ID         int64     `json:"id"`
	OccurredAt time.Time `json:"occurredAt"`
	EventType  string    `json:"eventType"`
	Message    string    `json:"message"`
	// MaintenanceWindowID is the maintenance window active when the event was recorded.
	MaintenanceWindowID *int64 `json:"maintenanceWindowId"`
	// Suppressed is true when the event happened during maintenance and should not be
	// treated as critical or delivered as an alert.
	Suppressed bool `json:"suppressed"`
}
type MaintenanceWindow struct {
	ID              int64      `json:"id"`
	Source          string     `json:"source"`
	Kind            string     `json:"kind"`
	Label           string     `json:"label"`
	StartsAt        *time.Time `json:"startsAt"`
	EndsAt          *time.Time `json:"endsAt"`
	Weekdays        []int16    `json:"weekdays"`
	StartMinute     *int16     `json:"startMinute"`
	DurationMinutes *int16     `json:"durationMinutes"`
	Timezone        string     `json:"timezone"`
	CreatedBy       string     `json:"createdBy"`
	CreatedAt       time.Time  `json:"createdAt"`
	CancelledBy     string     `json:"cancelledBy"`
	CancelledAt     *time.Time `json:"cancelledAt"`
}
type RouterScan struct {
	ID          int64           `json:"id"`
	Source      string          `json:"source"`
	RequestedAt time.Time       `json:"requestedAt"`
	StartedAt   *time.Time      `json:"startedAt"`
	CompletedAt *time.Time      `json:"completedAt"`
	Error       string          `json:"error"`
	Result      json.RawMessage `json:"result"`
}
type DeviceSummary struct {
	ID             int64      `json:"id"`
	MACAddress     string     `json:"macAddress"`
	Hostname       string     `json:"hostname"`
	DisplayName    string     `json:"displayName"`
	Manufacturer   string     `json:"manufacturer"`
	OwnerName      string     `json:"ownerName"`
	Category       string     `json:"category"`
	IPAddress      string     `json:"ipAddress"`
	SSIDName       string     `json:"ssidName"`
	ConnectionType string     `json:"connectionType"`
	ConnectionBand string     `json:"connectionBand"`
	FirstSeenAt    time.Time  `json:"firstSeenAt"`
	LastSeenAt     time.Time  `json:"lastSeenAt"`
	Online         bool       `json:"online"`
	StatusAt       *time.Time `json:"statusAt"`
	ArchivedAt     *time.Time `json:"archivedAt"`
	BlockedAt      *time.Time `json:"blockedAt"`
	BlockPending   bool       `json:"blockPending"`
}

type DeviceControlRequest struct {
	ID         int64
	DeviceID   int64
	MACAddress string
	DeviceName string
	SSIDName   string
}
type DeviceHistoryDay struct {
	Date           time.Time `json:"-"`
	FirstSeenAt    time.Time `json:"firstSeenAt"`
	LastSeenAt     time.Time `json:"lastSeenAt"`
	OnlineSamples  int64     `json:"onlineSamples"`
	TotalSamples   int64     `json:"totalSamples"`
	OnlineSessions int64     `json:"onlineSessions"`
	OnlineSeconds  int64     `json:"estimatedOnlineSeconds"`
}
type DevicePresenceEvent struct {
	OccurredAt time.Time `json:"occurredAt"`
	EventType  string    `json:"eventType"`
}
type DeviceUsageDay struct {
	Date          time.Time `json:"-"`
	DownloadBytes int64     `json:"downloadBytes"`
	UploadBytes   int64     `json:"uploadBytes"`
	ReadingCount  int64     `json:"readingCount"`
}
type DeviceAddress struct {
	IPAddress   string    `json:"ipAddress"`
	FirstSeenAt time.Time `json:"firstSeenAt"`
	LastSeenAt  time.Time `json:"lastSeenAt"`
}
type DataPlan struct {
	AllowanceBytes  int64     `json:"allowanceBytes"`
	BillingDay      int       `json:"billingDay"`
	AlertThresholds []int32   `json:"alertThresholds"`
	UpdatedAt       time.Time `json:"updatedAt"`
}
type ReportSchedule struct {
	Frequency string    `json:"frequency"`
	Weekday   int       `json:"weekday"`
	MonthDay  int       `json:"monthDay"`
	UpdatedAt time.Time `json:"updatedAt"`
}
type ReportDay struct {
	Date          string `json:"date"`
	DownloadBytes int64  `json:"downloadBytes"`
	UploadBytes   int64  `json:"uploadBytes"`
	TotalBytes    int64  `json:"totalBytes"`
	ReadingCount  int64  `json:"readingCount"`
}
type GeneratedReport struct {
	ID            int64       `json:"id"`
	Source        string      `json:"source"`
	Frequency     string      `json:"frequency"`
	PeriodStart   time.Time   `json:"-"`
	PeriodEnd     time.Time   `json:"-"`
	DownloadBytes int64       `json:"downloadBytes"`
	UploadBytes   int64       `json:"uploadBytes"`
	ReadingCount  int64       `json:"readingCount"`
	Days          []ReportDay `json:"days,omitempty"`
	GeneratedAt   time.Time   `json:"generatedAt"`
}
