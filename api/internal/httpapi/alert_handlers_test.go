package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/local/mtn-fibrex/api/internal/store"
)

func TestAlertPageJSON(t *testing.T) {
	at := time.Date(2026, time.March, 20, 12, 0, 0, 0, time.UTC)
	rows := []store.Alert{
		{ID: 2, Kind: "device_new", DedupeKey: "internal", FirstSeenAt: at, Suppressed: true, Data: json.RawMessage(`{"deviceId":7}`)},
		{ID: 1, Kind: "counter_reset", FirstSeenAt: at, ResolvedAt: &at, Data: json.RawMessage(`{}`)},
	}
	recorder := httptest.NewRecorder()
	writeJSON(recorder, 200, alertPage(rows, 1))
	var body struct {
		Alerts  []map[string]any `json:"alerts"`
		HasMore bool             `json:"hasMore"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.HasMore || len(body.Alerts) != 1 {
		t.Fatalf("body = %+v, want one alert and more available", body)
	}
	alert := body.Alerts[0]
	if alert["id"] != float64(2) || alert["suppressed"] != true || alert["firstSeenAt"] != "2026-03-20T12:00:00Z" {
		t.Fatalf("alert = %v", alert)
	}
	if resolvedAt, present := alert["resolvedAt"]; !present || resolvedAt != nil {
		t.Fatalf("resolvedAt = %v, want explicit null", resolvedAt)
	}
	if _, present := alert["dedupeKey"]; present {
		t.Fatal("internal dedupe key is exposed")
	}
	if page := alertPage(rows, 2); page.HasMore || len(page.Alerts) != 2 {
		t.Fatalf("full page = %+v", page)
	}
}

func TestListAlertsRejectsInvalidPaging(t *testing.T) {
	for _, query := range []string{"limit=0", "limit=201", "limit=x", "offset=-1", "offset=10001"} {
		recorder := httptest.NewRecorder()
		(&api{}).listAlerts(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/alerts?"+query, nil))
		if recorder.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", query, recorder.Code)
		}
	}
}
