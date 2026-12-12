package store

import (
	"context"
	"time"
)

type NotificationPreferences struct {
	CollectorEnabled bool      `json:"collectorEnabled"`
	DataPlanEnabled  bool      `json:"dataPlanEnabled"`
	DeviceEnabled    bool      `json:"deviceEnabled"`
	ReportEnabled    bool      `json:"reportEnabled"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// MaxAlertAcknowledgements is a safety bound on the per-alert exceptions AlertState returns.
// "Mark all read" moves the watermark instead of inserting rows and old acknowledgements are
// pruned, so only individual clicks count towards it. Beyond it the watermark still applies.
const MaxAlertAcknowledgements = 10000

// AlertReadState is a user's alert read state.
//
// An alert in UnreadIDs is unread and one in ReadIDs is read. Any other alert is read when its
// time is at or before ReadUpTo. UnreadIDs lets a user mark an alert unread after "mark all read".
type AlertReadState struct {
	ReadIDs   []string
	UnreadIDs []string
	ReadUpTo  *time.Time
}

// AlertState returns the user's alert read state and notification preferences.
func (s *Store) AlertState(ctx context.Context, username string) (AlertReadState, NotificationPreferences, error) {
	state := AlertReadState{ReadIDs: []string{}, UnreadIDs: []string{}}
	preferences, err := s.NotificationPreferences(ctx, username)
	if err != nil {
		return state, NotificationPreferences{}, err
	}
	err = s.db.QueryRow(ctx, `
		select read_up_to from notification_preferences where username=$1`, username,
	).Scan(&state.ReadUpTo)
	if err != nil && !isNoRows(err) {
		return state, NotificationPreferences{}, err
	}
	rows, err := s.db.Query(ctx, `
		select alert_key,is_read from alert_acknowledgements
		where username=$1 order by read_at desc limit $2`, username, MaxAlertAcknowledgements)
	if err != nil {
		return state, NotificationPreferences{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var read bool
		if err := rows.Scan(&id, &read); err != nil {
			return state, NotificationPreferences{}, err
		}
		if read {
			state.ReadIDs = append(state.ReadIDs, id)
		} else {
			state.UnreadIDs = append(state.UnreadIDs, id)
		}
	}
	return state, preferences, rows.Err()
}

// SetAlertsRead records per-alert read (or unread) exceptions and, when readUpTo is set, moves
// the user's "read up to" watermark forward to readUpTo (never past now, never backwards).
// Moving the watermark clears earlier unread exceptions, because "mark all read" covers them.
// It returns the watermark after the update, or nil when the user has none.
func (s *Store) SetAlertsRead(
	ctx context.Context, username string, alertKeys []string, read bool, readUpTo *time.Time,
) (*time.Time, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var watermark *time.Time
	if readUpTo != nil {
		if err := tx.QueryRow(ctx, `
			insert into notification_preferences (username,read_up_to)
			values ($1,least($2::timestamptz,now()))
			on conflict (username) do update set read_up_to=greatest(
				notification_preferences.read_up_to,excluded.read_up_to)
			returning read_up_to`, username, *readUpTo).Scan(&watermark); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `
			delete from alert_acknowledgements where username=$1 and not is_read`, username); err != nil {
			return nil, err
		}
	} else if err := tx.QueryRow(ctx, `
		select read_up_to from notification_preferences where username=$1`, username,
	).Scan(&watermark); err != nil && !isNoRows(err) {
		return nil, err
	}
	for _, key := range alertKeys {
		if _, err := tx.Exec(ctx, `
			insert into alert_acknowledgements (username,alert_key,is_read) values ($1,$2,$3)
			on conflict (username,alert_key) do update set is_read=excluded.is_read,read_at=now()`,
			username, key, read); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return watermark, nil
}

func (s *Store) NotificationPreferences(ctx context.Context, username string) (NotificationPreferences, error) {
	var preferences NotificationPreferences
	err := s.db.QueryRow(ctx, `
		select collector_enabled,data_plan_enabled,device_enabled,report_enabled,updated_at
		from notification_preferences where username=$1`, username,
	).Scan(&preferences.CollectorEnabled, &preferences.DataPlanEnabled, &preferences.DeviceEnabled,
		&preferences.ReportEnabled, &preferences.UpdatedAt)
	if isNoRows(err) {
		return NotificationPreferences{
			CollectorEnabled: true,
			DataPlanEnabled:  true,
			DeviceEnabled:    true,
			ReportEnabled:    true,
		}, nil
	}
	return preferences, err
}

func (s *Store) SaveNotificationPreferences(ctx context.Context, username string, preferences NotificationPreferences) (NotificationPreferences, error) {
	err := s.db.QueryRow(ctx, `
		insert into notification_preferences (
			username,collector_enabled,data_plan_enabled,device_enabled,report_enabled,updated_at
		) values ($1,$2,$3,$4,$5,now())
		on conflict (username) do update set
			collector_enabled=excluded.collector_enabled,
			data_plan_enabled=excluded.data_plan_enabled,
			device_enabled=excluded.device_enabled,
			report_enabled=excluded.report_enabled,
			updated_at=now()
		returning updated_at`, username, preferences.CollectorEnabled, preferences.DataPlanEnabled,
		preferences.DeviceEnabled, preferences.ReportEnabled,
	).Scan(&preferences.UpdatedAt)
	return preferences, err
}
