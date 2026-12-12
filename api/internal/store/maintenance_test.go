package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestValidateMaintenanceInput(t *testing.T) {
	now := time.Now()
	later := now.Add(time.Hour)
	if err := ValidateMaintenanceInput(MaintenanceInput{Kind: "one-off", Label: "Router restart", StartsAt: &now, EndsAt: &later}); err != nil {
		t.Fatalf("valid one-off window rejected: %v", err)
	}
	tooLate := now.Add(8 * 24 * time.Hour)
	if err := ValidateMaintenanceInput(MaintenanceInput{Kind: "one-off", Label: "Too long", StartsAt: &now, EndsAt: &tooLate}); err == nil {
		t.Fatal("expected an overlong one-off window to be rejected")
	}
}

func TestCollectorEventJSONExposesSuppression(t *testing.T) {
	windowID := int64(7)
	encoded, err := json.Marshal(CollectorEvent{MaintenanceWindowID: &windowID, Suppressed: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"maintenanceWindowId":7,"suppressed":true`) {
		t.Fatalf("event JSON lacks the maintenance fields: %s", encoded)
	}
}
