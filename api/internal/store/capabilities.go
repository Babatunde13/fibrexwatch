package store

import (
	"context"
	"fmt"
	"time"

	"github.com/local/mtn-fibrex/api/internal/router"
)

// RouterCapabilityRecord is the identity and capability set the worker last
// read from its router adapter for one source.
type RouterCapabilityRecord struct {
	Source       string
	Identity     router.Identity
	Capabilities router.Capabilities
	UpdatedAt    time.Time
}

// UpsertRouterCapabilities stores the adapter's identity and capabilities for
// source. Empty identity fields keep the previously stored values, so a failed
// identity probe still refreshes the capabilities without erasing the model.
func (s *Store) UpsertRouterCapabilities(ctx context.Context, source string, identity router.Identity, capabilities router.Capabilities) error {
	_, err := s.db.Exec(ctx, `
		insert into router_capabilities (
			source,manufacturer,model,firmware,
			connection_counters,connected_devices,device_counters,device_blocking,updated_at
		) values ($1,$2,$3,$4,$5,$6,$7,$8,now())
		on conflict (source) do update set
			manufacturer=coalesce(nullif(excluded.manufacturer,''),router_capabilities.manufacturer),
			model=coalesce(nullif(excluded.model,''),router_capabilities.model),
			firmware=coalesce(nullif(excluded.firmware,''),router_capabilities.firmware),
			connection_counters=excluded.connection_counters,
			connected_devices=excluded.connected_devices,
			device_counters=excluded.device_counters,
			device_blocking=excluded.device_blocking,
			updated_at=excluded.updated_at`,
		source, identity.Manufacturer, identity.Model, identity.Firmware,
		capabilities.ConnectionCounters, capabilities.ConnectedDevices,
		capabilities.DeviceCounters, capabilities.DeviceBlocking)
	if err != nil {
		return fmt.Errorf("upsert router capabilities: %w", err)
	}
	return nil
}

// GetRouterCapabilities returns the stored capability row for source, or nil
// when no worker has reported one yet.
func (s *Store) GetRouterCapabilities(ctx context.Context, source string) (*RouterCapabilityRecord, error) {
	record := RouterCapabilityRecord{Source: source}
	err := s.db.QueryRow(ctx, `
		select
			manufacturer,model,firmware,
			connection_counters,connected_devices,device_counters,device_blocking,updated_at
		from router_capabilities
		where source=$1`, source).Scan(
		&record.Identity.Manufacturer, &record.Identity.Model, &record.Identity.Firmware,
		&record.Capabilities.ConnectionCounters, &record.Capabilities.ConnectedDevices,
		&record.Capabilities.DeviceCounters, &record.Capabilities.DeviceBlocking,
		&record.UpdatedAt)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get router capabilities: %w", err)
	}
	return &record, nil
}
