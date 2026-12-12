package httpapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/local/mtn-fibrex/api/internal/config"
	"github.com/local/mtn-fibrex/api/internal/store"
	"github.com/redis/go-redis/v9"
)

type api struct {
	logger  *slog.Logger
	store   *store.Store
	cfg     config.Config
	sources *store.SourceResolver
}

func New(logger *slog.Logger, repository *store.Store, redisClient *redis.Client, cfg config.Config) http.Handler {
	a := &api{
		logger: logger, store: repository, cfg: cfg,
		sources: store.NewSourceResolver(repository, cfg.RouterAdapter, store.DefaultSourceCacheTTL),
	}
	protected := http.NewServeMux()
	for _, route := range a.protectedRoutes() {
		protected.Handle(route.pattern, requireRole(route.role, route.handler))
	}

	auth := newAuthenticator(repository, redisClient, cfg.AuthSessionTTL, cfg.AuthCookieSecure, cfg.TrustedProxies)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", a.health)
	mux.HandleFunc("POST /api/v1/auth/login", auth.login)
	mux.HandleFunc("POST /api/v1/auth/logout", auth.logout)
	mux.HandleFunc("GET /api/v1/auth/session", auth.session)
	mux.Handle("/api/v1/", auth.require(protected))
	return withSecurityHeaders(withCORS(withRequestLog(logger, mux), cfg), cfg)
}

// protectedRoute is an authenticated endpoint together with the minimum role that may call it.
type protectedRoute struct {
	pattern string
	role    store.Role
	handler http.HandlerFunc
}

// protectedRoutes lists every authenticated endpoint with a deliberate minimum role.
// SECURITY: this table is the authorization policy. Viewers may read everything and manage only
// their own alert state; admins may change devices and settings and trigger collections; owners
// alone may write to the router, delete devices forever and export the full database.
func (a *api) protectedRoutes() []protectedRoute {
	viewer, admin, owner := store.RoleViewer, store.RoleAdmin, store.RoleOwner
	return []protectedRoute{
		{"GET /api/v1/status", viewer, a.status},
		{"GET /api/v1/router", viewer, a.routerCapabilities},
		{"GET /api/v1/router/scan", viewer, a.latestRouterScan},
		{"POST /api/v1/router/scan", admin, a.queueRouterScan},
		{"POST /api/v1/collector/run", admin, a.collectNow},
		{"GET /api/v1/collector/events", viewer, a.collectorEvents},
		{"GET /api/v1/network-quality", viewer, a.networkQuality},
		{"GET /api/v1/settings/maintenance", viewer, a.listMaintenance},
		{"POST /api/v1/settings/maintenance", admin, a.createMaintenance},
		{"DELETE /api/v1/settings/maintenance/{id}", admin, a.cancelMaintenance},
		{"GET /api/v1/alerts", viewer, a.listAlerts},
		{"GET /api/v1/alerts/state", viewer, a.alertState},
		{"PATCH /api/v1/alerts/read", viewer, a.setAlertsRead},
		{"PATCH /api/v1/settings/notifications", viewer, a.saveNotificationPreferences},
		{"GET /api/v1/usage/today", viewer, a.today},
		{"GET /api/v1/usage/month", viewer, a.month},
		{"GET /api/v1/usage/daily", viewer, a.daily},
		{"GET /api/v1/usage/history", viewer, a.usageHistory},
		{"GET /api/v1/usage/plan", viewer, a.planUsage},
		{"GET /api/v1/devices", viewer, a.devices},
		{"GET /api/v1/devices/{id}", viewer, a.device},
		{"PATCH /api/v1/devices/{id}", admin, a.updateDevice},
		{"DELETE /api/v1/devices/{id}", admin, a.archiveDevice},
		{"POST /api/v1/devices/{id}/restore", admin, a.restoreDevice},
		{"POST /api/v1/devices/{id}/block", owner, a.blockDevice},
		{"DELETE /api/v1/devices/{id}/permanent", owner, a.deleteDevice},
		{"GET /api/v1/devices/{id}/history", viewer, a.deviceHistory},
		{"GET /api/v1/settings/data-plan", viewer, a.getDataPlan},
		{"PATCH /api/v1/settings/data-plan", admin, a.saveDataPlan},
		{"GET /api/v1/settings/report-schedule", viewer, a.getReportSchedule},
		{"PATCH /api/v1/settings/report-schedule", admin, a.saveReportSchedule},
		{"GET /api/v1/reports", viewer, a.generatedReports},
		{"GET /api/v1/reports/{id}", viewer, a.generatedReport},
		{"GET /api/v1/export/backup", owner, a.exportBackup},
	}
}

func (a *api) health(w http.ResponseWriter, r *http.Request) {
	if err := a.store.Ping(r.Context()); err != nil {
		writeJSON(w, 503, map[string]string{"status": "unhealthy"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "healthy"})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func withCORS(next http.Handler, cfg config.Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		originAllowed := origin == ""
		for _, allowed := range strings.Split(cfg.AllowedOrigins, ",") {
			if strings.TrimSpace(allowed) == origin {
				originAllowed = true
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Add("Vary", "Origin")
				break
			}
		}
		if !originAllowed {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "origin is not allowed"})
			return
		}
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-CSRF-Token")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(204)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func withSecurityHeaders(next http.Handler, cfg config.Config) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if cfg.AuthCookieSecure {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

func withRequestLog(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		next.ServeHTTP(w, r)
		logger.Info("request", "method", r.Method, "path", r.URL.Path, "duration", time.Since(started))
	})
}
