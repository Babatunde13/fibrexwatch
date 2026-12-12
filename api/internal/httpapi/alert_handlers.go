package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"github.com/local/mtn-fibrex/api/internal/store"
)

const (
	defaultAlertLimit = 50
	maxAlertLimit     = 200
	maxAlertOffset    = 10000
	// resolvedAlertWindow is how long resolved alerts stay in the list.
	resolvedAlertWindow = 30 * 24 * time.Hour
)

type alertListResponse struct {
	Alerts  []store.Alert `json:"alerts"`
	HasMore bool          `json:"hasMore"`
}

// alertPage trims rows, fetched with one extra, to limit and reports whether more exist.
func alertPage(rows []store.Alert, limit int) alertListResponse {
	if len(rows) > limit {
		return alertListResponse{Alerts: rows[:limit], HasMore: true}
	}
	return alertListResponse{Alerts: rows}
}

// listAlerts returns open alerts first, then recently resolved ones, newest first.
func (a *api) listAlerts(w http.ResponseWriter, r *http.Request) {
	limit, limitOK := queryInt(r, "limit", defaultAlertLimit, 1, maxAlertLimit)
	offset, offsetOK := queryInt(r, "offset", 0, 0, maxAlertOffset)
	if !limitOK || !offsetOK {
		writeJSON(w, 400, map[string]string{"error": "limit must be between 1 and 200 and offset between 0 and 10000"})
		return
	}
	rows, err := a.store.ListAlerts(
		r.Context(), a.dataSource(r.Context()), time.Now().Add(-resolvedAlertWindow), limit+1, offset)
	if err != nil {
		a.logger.Error("list alerts", "error", err)
		writeJSON(w, 500, map[string]string{"error": "list alerts"})
		return
	}
	writeJSON(w, 200, alertPage(rows, limit))
}

func queryInt(r *http.Request, name string, fallback, minimum, maximum int) (int, bool) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return fallback, true
	}
	value, err := strconv.Atoi(raw)
	return value, err == nil && value >= minimum && value <= maximum
}
