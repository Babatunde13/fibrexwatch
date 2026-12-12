package main

import (
	"errors"
	"testing"
)

func TestDecideBaseline(t *testing.T) {
	tests := []struct {
		name    string
		state   schemaState
		want    int64
		wantErr bool
	}{
		{name: "fresh database", state: schemaState{}, want: 0},
		{
			name:  "goose already tracks the database",
			state: schemaState{HasVersionTable: true, HasLegacySchema: true, HasLatestLegacy: true},
			want:  0,
		},
		{
			name:  "goose table without schema",
			state: schemaState{HasVersionTable: true},
			want:  0,
		},
		{
			name:  "goose table with partial schema is left to goose",
			state: schemaState{HasVersionTable: true, HasLegacySchema: true},
			want:  0,
		},
		{
			name:  "full pre-goose schema is baselined",
			state: schemaState{HasLegacySchema: true, HasLatestLegacy: true},
			want:  legacyBaselineVersion,
		},
		{
			name:    "partial pre-goose schema is refused",
			state:   schemaState{HasLegacySchema: true},
			wantErr: true,
		},
		{
			// The latest marker without the first one is not a recognisable legacy database.
			name:  "latest marker alone is treated as fresh",
			state: schemaState{HasLatestLegacy: true},
			want:  0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decideBaseline(tt.state)
			if tt.wantErr {
				if !errors.Is(err, errPartialLegacySchema) {
					t.Fatalf("decideBaseline() error = %v, want errPartialLegacySchema", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("decideBaseline() unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("decideBaseline() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestLegacyBaselineVersionIsFrozen(t *testing.T) {
	// Changing this would skip or replay migrations on already-baselined installs.
	if legacyBaselineVersion != 17 {
		t.Fatalf("legacyBaselineVersion = %d, must stay 17", legacyBaselineVersion)
	}
}
