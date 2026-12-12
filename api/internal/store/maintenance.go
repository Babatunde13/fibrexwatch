package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

type MaintenanceInput struct {
	Source          string
	Kind            string
	Label           string
	StartsAt        *time.Time
	EndsAt          *time.Time
	Weekdays        []int16
	StartMinute     *int16
	DurationMinutes *int16
	Timezone        string
	CreatedBy       string
}

func (s *Store) CreateMaintenanceWindow(ctx context.Context, input MaintenanceInput) (MaintenanceWindow, error) {
	var window MaintenanceWindow
	err := s.db.QueryRow(ctx, `
		insert into maintenance_windows (
			source,kind,label,starts_at,ends_at,weekdays,start_minute,duration_minutes,timezone,created_by
		) values ($1,$2,$3,$4,$5,coalesce($6::smallint[],'{}'),$7,$8,$9,$10)
		returning id,source,kind,label,starts_at,ends_at,weekdays,start_minute,duration_minutes,
			timezone,created_by,created_at,coalesce(cancelled_by,''),cancelled_at`,
		input.Source, input.Kind, input.Label, input.StartsAt, input.EndsAt, input.Weekdays,
		input.StartMinute, input.DurationMinutes, input.Timezone, input.CreatedBy,
	).Scan(&window.ID, &window.Source, &window.Kind, &window.Label, &window.StartsAt,
		&window.EndsAt, &window.Weekdays, &window.StartMinute, &window.DurationMinutes,
		&window.Timezone, &window.CreatedBy, &window.CreatedAt, &window.CancelledBy,
		&window.CancelledAt)
	return window, err
}

func (s *Store) ListMaintenanceWindows(ctx context.Context, source string, limit int) ([]MaintenanceWindow, error) {
	rows, err := s.db.Query(ctx, `
		select id,source,kind,label,starts_at,ends_at,weekdays,start_minute,duration_minutes,
			timezone,created_by,created_at,coalesce(cancelled_by,''),cancelled_at
		from maintenance_windows where source=$1
		order by (cancelled_at is null) desc, created_at desc limit $2`, source, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	windows := []MaintenanceWindow{}
	for rows.Next() {
		var window MaintenanceWindow
		if err := rows.Scan(&window.ID, &window.Source, &window.Kind, &window.Label,
			&window.StartsAt, &window.EndsAt, &window.Weekdays, &window.StartMinute,
			&window.DurationMinutes, &window.Timezone, &window.CreatedBy, &window.CreatedAt,
			&window.CancelledBy, &window.CancelledAt); err != nil {
			return nil, err
		}
		windows = append(windows, window)
	}
	return windows, rows.Err()
}

func (s *Store) CancelMaintenanceWindow(ctx context.Context, source string, id int64, username string) (bool, error) {
	result, err := s.db.Exec(ctx, `
		update maintenance_windows set cancelled_by=$3,cancelled_at=now()
		where id=$1 and source=$2 and cancelled_at is null`, id, source, username)
	return result.RowsAffected() == 1, err
}

// ActiveMaintenance returns the newest maintenance window for source that is active now,
// or nil when none is. It queries every uncancelled window directly (via the
// active_maintenance_window_id SQL function, which collector event inserts also use), so it
// is not limited to the newest windows that ListMaintenanceWindows returns.
func (s *Store) ActiveMaintenance(ctx context.Context, source string) (*MaintenanceWindow, error) {
	var window MaintenanceWindow
	err := s.db.QueryRow(ctx, `
		select id,source,kind,label,starts_at,ends_at,weekdays,start_minute,duration_minutes,
			timezone,created_by,created_at,coalesce(cancelled_by,''),cancelled_at
		from maintenance_windows
		where id=active_maintenance_window_id($1,now())`, source,
	).Scan(&window.ID, &window.Source, &window.Kind, &window.Label, &window.StartsAt,
		&window.EndsAt, &window.Weekdays, &window.StartMinute, &window.DurationMinutes,
		&window.Timezone, &window.CreatedBy, &window.CreatedAt, &window.CancelledBy,
		&window.CancelledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load active maintenance window: %w", err)
	}
	return &window, nil
}

func ValidateMaintenanceInput(input MaintenanceInput) error {
	if input.Label == "" || len(input.Label) > 120 {
		return fmt.Errorf("label must be between 1 and 120 characters")
	}
	if input.Kind == "one-off" {
		if input.StartsAt == nil || input.EndsAt == nil || !input.EndsAt.After(*input.StartsAt) {
			return fmt.Errorf("one-off maintenance requires a valid start and end")
		}
		if input.EndsAt.Sub(*input.StartsAt) > 7*24*time.Hour {
			return fmt.Errorf("one-off maintenance cannot exceed 7 days")
		}
		return nil
	}
	if input.Kind != "weekly" || len(input.Weekdays) == 0 || input.StartMinute == nil || input.DurationMinutes == nil {
		return fmt.Errorf("weekly maintenance requires weekdays, start time, and duration")
	}
	for _, day := range input.Weekdays {
		if day < 0 || day > 6 {
			return fmt.Errorf("weekday must be between 0 and 6")
		}
	}
	if *input.StartMinute < 0 || *input.StartMinute > 1439 || *input.DurationMinutes < 15 || *input.DurationMinutes > 1440 {
		return fmt.Errorf("weekly maintenance time or duration is invalid")
	}
	return nil
}
