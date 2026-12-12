package store

import (
	"testing"
	"time"
)

func TestCollectionCooldownRemaining(t *testing.T) {
	now := time.Date(2026, time.December, 12, 10, 0, 0, 0, time.UTC)
	cooldown := 30 * time.Second
	at := func(offset time.Duration) *time.Time {
		value := now.Add(offset)
		return &value
	}
	tests := []struct {
		name          string
		lastCompleted *time.Time
		want          time.Duration
	}{
		{"never completed", nil, 0},
		{"just completed", at(0), 30 * time.Second},
		{"completed 10s ago", at(-10 * time.Second), 20 * time.Second},
		{"cooldown exactly elapsed", at(-30 * time.Second), 0},
		{"completed long ago", at(-time.Hour), 0},
		{"completion in the future is capped", at(time.Minute), 30 * time.Second},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := CollectionCooldownRemaining(test.lastCompleted, now, cooldown); got != test.want {
				t.Fatalf("remaining = %s, want %s", got, test.want)
			}
		})
	}
}

func TestCollectionCooldownErrorMessage(t *testing.T) {
	err := &CollectionCooldownError{RetryAfter: 12 * time.Second}
	if err.Error() != "collection requested too recently; retry in 12s" {
		t.Fatalf("unexpected message %q", err.Error())
	}
}
