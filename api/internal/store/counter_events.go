package store

import (
	"encoding/json"
	"fmt"
	"time"
)

// counterResetMessage is the human-readable text shown in the collector event list.
const counterResetMessage = "Router counters reset (router restart or counter reset detected); " +
	"usage for this interval was estimated from the new totals."

// counterResetDetail is the JSON detail stored with a counter_reset collector event. The
// event list reads Message; the remaining fields keep the event useful for diagnostics.
type counterResetDetail struct {
	Message            string `json:"message"`
	RecordedAt         string `json:"recordedAt"`
	PreviousRecordedAt string `json:"previousRecordedAt"`
	Source             string `json:"source"`
}

// counterResetEventDetail builds the JSON detail for a counter_reset collector event.
//
// Counter wraps (router.Delta.Wrapped) deliberately get no event: a 32-bit counter wraps
// roughly hourly on a busy link, so such events would only be noise.
func counterResetEventDetail(source string, previousRecordedAt, recordedAt time.Time) ([]byte, error) {
	detail, err := json.Marshal(counterResetDetail{
		Message:            counterResetMessage,
		RecordedAt:         recordedAt.UTC().Format(time.RFC3339Nano),
		PreviousRecordedAt: previousRecordedAt.UTC().Format(time.RFC3339Nano),
		Source:             source,
	})
	if err != nil {
		return nil, fmt.Errorf("encode counter reset detail: %w", err)
	}
	return detail, nil
}
