package router

import (
	"context"
	"errors"
	"math"
	"time"
)

var ErrCapabilityUnsupported = errors.New("router capability is unsupported")

type Capabilities struct {
	ConnectionCounters bool `json:"connectionCounters"`
	ConnectedDevices   bool `json:"connectedDevices"`
	DeviceCounters     bool `json:"deviceCounters"`
	DeviceBlocking     bool `json:"deviceBlocking"`
}

type Identity struct {
	Manufacturer string `json:"manufacturer"`
	Model        string `json:"model"`
	Firmware     string `json:"firmware"`
}

type TrafficCounters struct {
	RecordedAt    time.Time `json:"recordedAt"`
	DownloadBytes uint64    `json:"downloadBytes"`
	UploadBytes   uint64    `json:"uploadBytes"`
	UptimeSeconds uint64    `json:"uptimeSeconds"`
}

type Device struct {
	MACAddress     string    `json:"macAddress"`
	IPAddress      string    `json:"ipAddress"`
	Hostname       string    `json:"hostname"`
	SSIDName       string    `json:"ssidName"`
	ConnectionType string    `json:"connectionType"`
	Online         bool      `json:"online"`
	LastSeen       time.Time `json:"lastSeen"`
}

type DeviceTrafficCounters struct {
	MACAddress    string    `json:"macAddress"`
	RecordedAt    time.Time `json:"recordedAt"`
	DownloadBytes uint64    `json:"downloadBytes"`
	UploadBytes   uint64    `json:"uploadBytes"`
}

type DeviceBlockRequest struct {
	MACAddress string
	SSIDName   string
	DeviceName string
}

type Adapter interface {
	Identity(context.Context) (Identity, error)
	Capabilities(context.Context) (Capabilities, error)
	ConnectionCounters(context.Context) (TrafficCounters, error)
	ConnectedDevices(context.Context) ([]Device, error)
	DeviceCounters(context.Context) ([]DeviceTrafficCounters, error)
	BlockDevice(context.Context, DeviceBlockRequest) error
}

// DefaultMaxBytesPerSecond caps how fast a counter can plausibly grow between
// two readings. 150,000,000 B/s is about 1.2 Gbps, which leaves headroom over a
// 1 Gbps link. A 32-bit wrap that implies a faster rate is treated as a reset.
const DefaultMaxBytesPerSecond uint64 = 150_000_000

// counterWrap is the modulus of the 32-bit byte counters exposed by some ONTs,
// such as the Huawei HG8145X7.
const counterWrap uint64 = 1 << 32

// maxWrapDelta bounds the deltas booked as a 32-bit wrap. Following serial
// number arithmetic (RFC 1982), a decrease is a wrap only when the forward
// distance is under half the counter range (below 2^31). Without it, an undetected reboot
// (unknown uptime) would be booked as a wrap of up to 4 GiB, because the rate
// cap alone (9 GB per 60 s poll) can never reject a 32-bit wrap.
const maxWrapDelta uint64 = counterWrap / 2

type Delta struct {
	DownloadBytes uint64
	UploadBytes   uint64
	Reset         bool
	Wrapped       bool
}

// CalculateDelta converts two cumulative readings into interval usage.
//
// If both uptimes are known (non-zero) and the current uptime is lower, the
// router rebooted: both directions report their current cumulative value and
// Reset is set.
//
// Otherwise each direction is handled independently. An increase is the plain
// difference. A decrease where both values fit in 32 bits is treated as a
// 32-bit counter wrap (Wrapped is set) when the wrapped delta is below 2^31
// and does not exceed maxBytesPerSecond times the elapsed seconds. Otherwise
// that direction is treated as a reset. A decrease involving a value of 2^32 or more is a reset
// for that direction. A reset direction reports its current value and sets
// Reset. maxBytesPerSecond of 0 disables the plausibility cap.
func CalculateDelta(previous, current TrafficCounters, maxBytesPerSecond uint64) Delta {
	if previous.UptimeSeconds > 0 && current.UptimeSeconds > 0 &&
		current.UptimeSeconds < previous.UptimeSeconds {
		return Delta{
			DownloadBytes: current.DownloadBytes,
			UploadBytes:   current.UploadBytes,
			Reset:         true,
		}
	}

	limit, capped := wrapLimit(previous, current, maxBytesPerSecond)
	var delta Delta
	var reset, wrapped bool
	delta.DownloadBytes, reset, wrapped = counterDelta(
		previous.DownloadBytes, current.DownloadBytes, limit, capped,
	)
	delta.Reset = delta.Reset || reset
	delta.Wrapped = delta.Wrapped || wrapped
	delta.UploadBytes, reset, wrapped = counterDelta(
		previous.UploadBytes, current.UploadBytes, limit, capped,
	)
	delta.Reset = delta.Reset || reset
	delta.Wrapped = delta.Wrapped || wrapped
	return delta
}

// wrapLimit returns the largest plausible per-direction delta for the interval
// between two readings, and whether such a limit applies. No limit applies when
// the cap is disabled or the elapsed time is unknown or not positive.
func wrapLimit(previous, current TrafficCounters, maxBytesPerSecond uint64) (uint64, bool) {
	if maxBytesPerSecond == 0 || previous.RecordedAt.IsZero() || current.RecordedAt.IsZero() {
		return 0, false
	}
	elapsed := current.RecordedAt.Sub(previous.RecordedAt)
	if elapsed <= 0 {
		return 0, false
	}
	seconds := uint64(elapsed / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	if maxBytesPerSecond > math.MaxUint64/seconds {
		return math.MaxUint64, true
	}
	return maxBytesPerSecond * seconds, true
}

// counterDelta computes one direction's delta and reports whether it was
// treated as a reset or as a 32-bit wrap.
func counterDelta(previous, current, limit uint64, capped bool) (uint64, bool, bool) {
	if current >= previous {
		return current - previous, false, false
	}
	if previous >= counterWrap || current >= counterWrap {
		return current, true, false
	}
	wrappedDelta := current + counterWrap - previous
	if wrappedDelta >= maxWrapDelta || (capped && wrappedDelta > limit) {
		return current, true, false
	}
	return wrappedDelta, false, true
}
