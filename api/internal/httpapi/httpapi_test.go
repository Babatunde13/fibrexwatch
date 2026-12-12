package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/local/mtn-fibrex/api/internal/config"
	"github.com/local/mtn-fibrex/api/internal/store"
)

func TestBackupRequiresAuthentication(t *testing.T) {
	handler := New(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		nil,
		config.Config{},
	)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/export/backup", nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
	if response.Header().Get("Content-Disposition") != "" {
		t.Fatal("unauthenticated response must not include a backup attachment")
	}
}

func TestBackupDocumentMetadata(t *testing.T) {
	location := time.FixedZone("Africa/Lagos", 60*60)
	now := time.Date(2026, time.November, 12, 9, 8, 7, 0, location)
	document := newBackupHeader(now, "huawei-web")

	if document.SchemaVersion != 1 || document.Source != "huawei-web" {
		t.Fatalf("unexpected backup metadata: %+v", document)
	}
	if document.Timezone != "Africa/Lagos" || !document.GeneratedAt.Equal(now) {
		t.Fatalf("unexpected backup time metadata: %+v", document)
	}
	if filename := backupFilename(now); filename != "fibrex-backup-2026-11-12-090807.json" {
		t.Fatalf("filename = %q", filename)
	}
}

func TestValidCSRF(t *testing.T) {
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/devices/1", nil)
	request.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "token"})
	request.Header.Set("X-CSRF-Token", "token")
	if !validCSRF(request) {
		t.Fatal("expected matching CSRF cookie and header to be valid")
	}
	request.Header.Set("X-CSRF-Token", "different")
	if validCSRF(request) {
		t.Fatal("expected mismatched CSRF values to be invalid")
	}
}

func TestSecurityHeaders(t *testing.T) {
	handler := withSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), config.Config{AuthCookieSecure: true})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	for _, header := range []string{"Content-Security-Policy", "Referrer-Policy", "X-Content-Type-Options", "X-Frame-Options", "Permissions-Policy", "Strict-Transport-Security"} {
		if response.Header().Get(header) == "" {
			t.Fatalf("expected %s header", header)
		}
	}
}

func TestStarterTimezone(t *testing.T) {
	location, err := time.LoadLocation("Africa/Lagos")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Timezone: location}
	if got := cfg.Timezone.String(); got != "Africa/Lagos" {
		t.Fatalf("timezone = %q", got)
	}
}

func TestParseDateRange(t *testing.T) {
	location, err := time.LoadLocation("Africa/Lagos")
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("GET", "/api/v1/usage/daily?from=2026-08-01&to=2026-08-15", nil)
	from, to, err := parseDateRange(request, location)
	if err != nil {
		t.Fatal(err)
	}
	if from.Format(time.DateOnly) != "2026-08-01" || to.Format(time.DateOnly) != "2026-08-15" || from.Location() != location {
		t.Fatalf("unexpected range: %v to %v", from, to)
	}
}

func TestParseDateRangeRejectsReverseRange(t *testing.T) {
	request := httptest.NewRequest("GET", "/api/v1/usage/daily?from=2026-08-15&to=2026-08-01", nil)
	if _, _, err := parseDateRange(request, time.UTC); err == nil {
		t.Fatal("expected reverse range error")
	}
}

func TestNetworkQualityRejectsInvalidWindow(t *testing.T) {
	for _, hours := range []string{"0", "169", "invalid"} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/api/v1/network-quality?hours="+hours, nil)
		(&api{}).networkQuality(response, request)
		if response.Code != http.StatusBadRequest {
			t.Errorf("hours=%q status = %d, want %d", hours, response.Code, http.StatusBadRequest)
		}
	}
}

func TestAlertStateRejectsInvalidKeys(t *testing.T) {
	for _, body := range [][]byte{
		[]byte(`{"alertKeys":[],"read":true}`),
		[]byte(`{"alertKeys":[""],"read":true}`),
	} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPatch, "/api/v1/alerts/read", bytes.NewReader(body))
		(&api{}).setAlertsRead(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d", response.Code, http.StatusBadRequest)
		}
	}
}

func TestAuthenticatedUsernameFromContext(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request = request.WithContext(context.WithValue(request.Context(), authContextKey{}, "admin"))
	if username := authenticatedUsername(request); username != "admin" {
		t.Fatalf("username = %q, want admin", username)
	}
}

func TestCollectNowResponse(t *testing.T) {
	tests := []struct {
		name       string
		queued     store.QueuedCollection
		err        error
		wantCode   int
		wantStatus string
		wantRetry  string
	}{
		{"new request", store.QueuedCollection{ID: 7}, nil, http.StatusAccepted, "queued", ""},
		{
			"existing pending request",
			store.QueuedCollection{ID: 7, Deduplicated: true},
			nil,
			http.StatusOK,
			"already-queued",
			"",
		},
		{
			"cooldown",
			store.QueuedCollection{},
			fmt.Errorf("wrapped: %w", &store.CollectionCooldownError{RetryAfter: 1500 * time.Millisecond}),
			http.StatusTooManyRequests,
			"",
			"2",
		},
		{
			"store failure",
			store.QueuedCollection{},
			errors.New("database unavailable"),
			http.StatusInternalServerError,
			"",
			"",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			writeCollectNowResponse(response, test.queued, test.err)
			if response.Code != test.wantCode {
				t.Fatalf("status = %d, want %d", response.Code, test.wantCode)
			}
			if got := response.Header().Get("Retry-After"); got != test.wantRetry {
				t.Fatalf("Retry-After = %q, want %q", got, test.wantRetry)
			}
			var body map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if test.wantStatus != "" && body["status"] != test.wantStatus {
				t.Fatalf("body status = %v, want %q", body["status"], test.wantStatus)
			}
			if test.wantStatus != "" && body["requestId"] != float64(test.queued.ID) {
				t.Fatalf("requestId = %v, want %d", body["requestId"], test.queued.ID)
			}
		})
	}
}

func TestRetryAfterSeconds(t *testing.T) {
	cases := map[time.Duration]int{
		0:                       1,
		200 * time.Millisecond:  1,
		time.Second:             1,
		1001 * time.Millisecond: 2,
		30 * time.Second:        30,
	}
	for wait, want := range cases {
		if got := retryAfterSeconds(wait); got != want {
			t.Fatalf("retryAfterSeconds(%s) = %d, want %d", wait, got, want)
		}
	}
}
