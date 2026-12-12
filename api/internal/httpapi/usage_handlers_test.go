package httpapi

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/local/mtn-fibrex/api/internal/config"
	"github.com/local/mtn-fibrex/api/internal/store"
)

// The zero store has no connection pool, so these requests must be rejected before any query.
func TestUsageHistoryRejectsInvalidInput(t *testing.T) {
	const validRange = "from=2026-03-01&to=2026-03-02"
	tests := []struct{ name, query, want string }{
		{"granularity", validRange + "&granularity=minute", "granularity must be"},
		{"missing range", "granularity=day", "from and to are required"},
		{"bad date", "from=yesterday&to=2026-03-02", "from must use"},
		{"reversed range", "from=2026-03-02&to=2026-03-01", "on or after"},
		{"range too long", "from=2024-01-01&to=2026-01-01", "cannot exceed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			a := &api{
				logger: slog.New(slog.NewTextHandler(&logs, nil)),
				store:  &store.Store{},
				cfg:    config.Config{Timezone: time.UTC},
			}
			recorder := httptest.NewRecorder()
			a.usageHistory(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/usage/history?"+test.query, nil))
			if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), test.want) {
				t.Fatalf("response = %d %s, want 400 containing %q", recorder.Code, recorder.Body, test.want)
			}
			if logs.Len() != 0 {
				t.Fatalf("client error was logged: %s", logs.String())
			}
		})
	}
}

func TestUsageHistoryDatabaseErrorIsGeneric500(t *testing.T) {
	var logs bytes.Buffer
	a := &api{logger: slog.New(slog.NewTextHandler(&logs, nil))}
	recorder := httptest.NewRecorder()
	a.writeUsageHistoryError(recorder, fmt.Errorf("query usage history: %w", errors.New("secret relation detail")))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
	if body := strings.TrimSpace(recorder.Body.String()); body != `{"error":"load usage history"}` {
		t.Fatalf("body = %s, want the generic error", body)
	}
	if !strings.Contains(logs.String(), "secret relation detail") {
		t.Fatalf("logs = %q, want the underlying error", logs.String())
	}
}
