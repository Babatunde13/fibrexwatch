package store

import (
	"testing"
	"time"
)

func TestDerivePresenceEventsSuppressesSingleSampleNoise(t *testing.T) {
	start := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	samples := []devicePresenceSample{
		{start.Add(-time.Minute), false},
		{start, false},
		{start.Add(time.Minute), true},
		{start.Add(2 * time.Minute), false},
		{start.Add(3 * time.Minute), false},
	}
	if events := derivePresenceEvents(samples, true, start); len(events) != 0 {
		t.Fatalf("events = %+v, want transient online sample suppressed", events)
	}
}

func TestDerivePresenceEventsTracksJoinDisconnectAndReturn(t *testing.T) {
	start := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	samples := []devicePresenceSample{
		{start, true},
		{start.Add(time.Minute), true},
		{start.Add(2 * time.Minute), false},
		{start.Add(3 * time.Minute), false},
		{start.Add(4 * time.Minute), true},
		{start.Add(5 * time.Minute), true},
	}
	events := derivePresenceEvents(samples, false, start)
	want := []string{"joined", "disconnected", "returned"}
	if len(events) != len(want) {
		t.Fatalf("events = %+v, want %v", events, want)
	}
	for index, event := range events {
		if event.EventType != want[index] {
			t.Fatalf("event %d = %q, want %q", index, event.EventType, want[index])
		}
	}
}
