package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/local/mtn-fibrex/api/internal/store"
)

func withRole(r *http.Request, role store.Role) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), roleContextKey{}, role))
}

func TestRequireRole(t *testing.T) {
	cases := []struct {
		name    string
		role    store.Role
		minimum store.Role
		want    int
	}{
		{"viewer on viewer route", store.RoleViewer, store.RoleViewer, http.StatusNoContent},
		{"viewer on admin route", store.RoleViewer, store.RoleAdmin, http.StatusForbidden},
		{"admin on admin route", store.RoleAdmin, store.RoleAdmin, http.StatusNoContent},
		{"admin on owner route", store.RoleAdmin, store.RoleOwner, http.StatusForbidden},
		{"owner on owner route", store.RoleOwner, store.RoleOwner, http.StatusNoContent},
		{"owner on viewer route", store.RoleOwner, store.RoleViewer, http.StatusNoContent},
		{"missing role", "", store.RoleViewer, http.StatusForbidden},
		{"unknown role", store.Role("root"), store.RoleViewer, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})
			response := httptest.NewRecorder()
			request := withRole(httptest.NewRequest(http.MethodPost, "/api/v1/x", nil), tc.role)
			requireRole(tc.minimum, next).ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status = %d, want %d", response.Code, tc.want)
			}
			if tc.want != http.StatusForbidden {
				return
			}
			var body map[string]string
			if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
				t.Fatalf("decode 403 body: %v", err)
			}
			if !strings.Contains(body["error"], string(tc.minimum)) {
				t.Fatalf("error %q does not name the required role %q", body["error"], tc.minimum)
			}
		})
	}
}

// viewerMutations are the only state-changing routes a viewer may call: they touch nothing but
// the caller's own alert state.
var viewerMutations = map[string]bool{
	"PATCH /api/v1/alerts/read":            true,
	"PATCH /api/v1/settings/notifications": true,
}

// ownerOnly are routes that write to the router, destroy data or export the whole database.
var ownerOnly = []string{
	"POST /api/v1/devices/{id}/block",
	"DELETE /api/v1/devices/{id}/permanent",
	"GET /api/v1/export/backup",
}

func TestEveryProtectedRouteHasDeliberateRole(t *testing.T) {
	routes := (&api{}).protectedRoutes()
	seen := map[string]store.Role{}
	for _, route := range routes {
		if _, err := store.ParseRole(string(route.role)); err != nil {
			t.Errorf("%s has invalid role %q", route.pattern, route.role)
		}
		if route.handler == nil {
			t.Errorf("%s has no handler", route.pattern)
		}
		if _, duplicate := seen[route.pattern]; duplicate {
			t.Errorf("%s is registered twice", route.pattern)
		}
		seen[route.pattern] = route.role
		method := strings.SplitN(route.pattern, " ", 2)[0]
		if isUnsafeMethod(method) && route.role == store.RoleViewer && !viewerMutations[route.pattern] {
			t.Errorf("mutating route %s is open to viewers; require admin or owner", route.pattern)
		}
	}
	for _, pattern := range ownerOnly {
		if seen[pattern] != store.RoleOwner {
			t.Errorf("%s role = %q, want owner", pattern, seen[pattern])
		}
	}
}

// TestProtectedMuxEnforcesRoles routes real requests through a mux built from the route table,
// as New does, and checks that under-privileged callers are refused before any handler runs.
func TestProtectedMuxEnforcesRoles(t *testing.T) {
	routes := (&api{}).protectedRoutes()
	mux := http.NewServeMux()
	for _, route := range routes {
		mux.Handle(route.pattern, requireRole(route.role, route.handler))
	}
	below := map[store.Role]store.Role{store.RoleAdmin: store.RoleViewer, store.RoleOwner: store.RoleAdmin}
	for _, route := range routes {
		caller, restricted := below[route.role]
		if !restricted {
			continue
		}
		parts := strings.SplitN(route.pattern, " ", 2)
		path := strings.ReplaceAll(parts[1], "{id}", "1")
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, withRole(httptest.NewRequest(parts[0], path, nil), caller))
		if response.Code != http.StatusForbidden {
			t.Errorf("%s as %s: status = %d, want 403", route.pattern, caller, response.Code)
		}
	}
}
