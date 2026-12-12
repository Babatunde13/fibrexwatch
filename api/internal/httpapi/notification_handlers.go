package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/local/mtn-fibrex/api/internal/store"
)

func (a *api) alertState(w http.ResponseWriter, r *http.Request) {
	state, preferences, err := a.store.AlertState(r.Context(), authenticatedUsername(r))
	if err != nil {
		a.logger.Error("load alert state", "error", err)
		writeJSON(w, 500, map[string]string{"error": "load alert state"})
		return
	}
	writeJSON(w, 200, map[string]any{
		"readIds":     state.ReadIDs,
		"unreadIds":   state.UnreadIDs,
		"readUpTo":    state.ReadUpTo,
		"preferences": preferences,
	})
}

// alertReadRequest is a validated PATCH /api/v1/alerts/read body. ReadUpTo, when set, is the
// "mark all read" watermark; AlertKeys are per-alert exceptions and may then be empty.
type alertReadRequest struct {
	AlertKeys []string
	Read      bool
	ReadUpTo  *time.Time
}

var errInvalidAlertRead = errors.New(
	"alertKeys must contain between 1 and 500 valid keys, or readUpTo must be set with read=true")

// parseAlertReadRequest decodes and validates the alert read body, trimming and de-duplicating
// keys. It returns errInvalidAlertRead for any invalid body.
func parseAlertReadRequest(w http.ResponseWriter, r *http.Request) (alertReadRequest, error) {
	var body struct {
		AlertKeys []string   `json:"alertKeys"`
		Read      bool       `json:"read"`
		ReadUpTo  *time.Time `json:"readUpTo"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || len(body.AlertKeys) > 500 {
		return alertReadRequest{}, errInvalidAlertRead
	}
	if body.ReadUpTo != nil && (!body.Read || body.ReadUpTo.IsZero()) {
		return alertReadRequest{}, errInvalidAlertRead
	}
	if body.ReadUpTo == nil && len(body.AlertKeys) == 0 {
		return alertReadRequest{}, errInvalidAlertRead
	}
	seen := make(map[string]struct{}, len(body.AlertKeys))
	keys := make([]string, 0, len(body.AlertKeys))
	for _, key := range body.AlertKeys {
		key = strings.TrimSpace(key)
		if len(key) < 1 || len(key) > 240 {
			return alertReadRequest{}, errInvalidAlertRead
		}
		if _, exists := seen[key]; !exists {
			seen[key] = struct{}{}
			keys = append(keys, key)
		}
	}
	return alertReadRequest{AlertKeys: keys, Read: body.Read, ReadUpTo: body.ReadUpTo}, nil
}

func (a *api) setAlertsRead(w http.ResponseWriter, r *http.Request) {
	request, err := parseAlertReadRequest(w, r)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	readUpTo, err := a.store.SetAlertsRead(
		r.Context(), authenticatedUsername(r), request.AlertKeys, request.Read, request.ReadUpTo)
	if err != nil {
		a.logger.Error("save alert state", "error", err)
		writeJSON(w, 500, map[string]string{"error": "save alert state"})
		return
	}
	writeJSON(w, 200, map[string]any{
		"updated":  len(request.AlertKeys),
		"read":     request.Read,
		"readUpTo": readUpTo,
	})
}

func (a *api) saveNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	var preferences store.NotificationPreferences
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&preferences); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid notification preferences"})
		return
	}
	saved, err := a.store.SaveNotificationPreferences(r.Context(), authenticatedUsername(r), preferences)
	if err != nil {
		a.logger.Error("save notification preferences", "error", err)
		writeJSON(w, 500, map[string]string{"error": "save notification preferences"})
		return
	}
	writeJSON(w, 200, saved)
}
