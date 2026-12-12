package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/local/mtn-fibrex/api/internal/store"
	"github.com/redis/go-redis/v9"
)

const (
	sessionCookieName = "fibrexwatch_session"
	csrfCookieName    = "fibrexwatch_csrf"
)

type authContextKey struct{}

type roleContextKey struct{}

type authenticator struct {
	store  *store.Store
	redis  *redis.Client
	ttl    time.Duration
	secure bool
	// trustedProxies may supply X-Forwarded-For; see clientAddress.
	trustedProxies []netip.Prefix
}

// authSession is the Redis session payload. It deliberately does not hold the role:
// sessionUser loads the role from PostgreSQL on every request (in the same query that already
// checks auth_version), so promoting or demoting an account takes effect immediately instead of
// when its session expires.
type authSession struct {
	Username    string `json:"username"`
	AuthVersion int64  `json:"authVersion"`
}

// sessionIdentity is the authenticated account behind a request.
type sessionIdentity struct {
	Username string
	Role     store.Role
}

func newAuthenticator(repository *store.Store, redisClient *redis.Client, ttl time.Duration, secure bool, trustedProxies []netip.Prefix) *authenticator {
	return &authenticator{store: repository, redis: redisClient, ttl: ttl, secure: secure, trustedProxies: trustedProxies}
}

func (a *authenticator) login(w http.ResponseWriter, r *http.Request) {
	var credentials struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&credentials); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid login request"})
		return
	}
	credentials.Username = strings.TrimSpace(credentials.Username)
	attempt := newLoginAttempt(credentials.Username, clientAddress(r, a.trustedProxies))
	wait, err := a.reserveLogin(r.Context(), attempt)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "authentication service unavailable"})
		return
	}
	if wait > 0 {
		// The response does not say which limit was hit.
		w.Header().Set("Retry-After", fmt.Sprint(int(math.Ceil(wait.Seconds()))))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many login attempts; try again later"})
		return
	}
	user, valid, err := a.store.AuthenticateUser(r.Context(), credentials.Username, credentials.Password)
	if err != nil {
		// No password was checked, so a database outage must not use up the user's attempts. If
		// this fails too, the attempt stays counted until the window ends, which is the safe side.
		_ = a.releaseLogin(r.Context(), attempt)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "authenticate user"})
		return
	}
	if !valid {
		// The attempt was already counted by reserveLogin.
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid username or password"})
		return
	}
	if err := a.completeLogin(r.Context(), attempt); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "authentication service unavailable"})
		return
	}
	token, err := randomToken()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "create session"})
		return
	}
	csrfToken, err := randomToken()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "create session"})
		return
	}
	payload, err := json.Marshal(authSession{Username: user.Username, AuthVersion: user.AuthVersion})
	if err != nil || a.redis.Set(r.Context(), sessionKey(token), payload, a.ttl).Err() != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "authentication service unavailable"})
		return
	}
	expires := time.Now().Add(a.ttl)
	http.SetCookie(w, a.cookie(sessionCookieName, token, true, expires, int(a.ttl.Seconds())))
	http.SetCookie(w, a.cookie(csrfCookieName, csrfToken, false, expires, int(a.ttl.Seconds())))
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "authenticationEnabled": true, "username": user.Username, "role": user.Role})
}

func (a *authenticator) logout(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(sessionCookieName); err == nil && !validCSRF(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid CSRF token"})
		return
	}
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		_ = a.redis.Del(r.Context(), sessionKey(cookie.Value)).Err()
	}
	http.SetCookie(w, a.cookie(sessionCookieName, "", true, time.Unix(1, 0), -1))
	http.SetCookie(w, a.cookie(csrfCookieName, "", false, time.Unix(1, 0), -1))
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
}

func (a *authenticator) cookie(name, value string, httpOnly bool, expires time.Time, maxAge int) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: httpOnly, Secure: a.secure, SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: maxAge}
}

func (a *authenticator) session(w http.ResponseWriter, r *http.Request) {
	identity, authenticated, err := a.sessionUser(r.Context(), r)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "authentication service unavailable"})
		return
	}
	response := map[string]any{"authenticated": authenticated, "authenticationEnabled": true, "username": identity.Username}
	if authenticated {
		response["role"] = identity.Role
	}
	writeJSON(w, http.StatusOK, response)
}

func (a *authenticator) require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, authenticated, err := a.sessionUser(r.Context(), r)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "authentication service unavailable"})
			return
		}
		if !authenticated {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
			return
		}
		if isUnsafeMethod(r.Method) && !validCSRF(r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid CSRF token"})
			return
		}
		ctx := context.WithValue(r.Context(), authContextKey{}, identity.Username)
		ctx = context.WithValue(ctx, roleContextKey{}, identity.Role)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requireRole wraps a protected handler so that only accounts with at least the given role
// reach it. SECURITY: this is the authorization boundary for every /api/v1 route; it fails
// closed, so a request without a known role in its context is rejected.
func requireRole(minimum store.Role, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authenticatedRole(r).Allows(minimum) {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": fmt.Sprintf("this action requires the %s role or higher", minimum),
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func authenticatedRole(r *http.Request) store.Role {
	role, _ := r.Context().Value(roleContextKey{}).(store.Role)
	return role
}

func authenticatedUsername(r *http.Request) string {
	username, _ := r.Context().Value(authContextKey{}).(string)
	return username
}

func (a *authenticator) sessionUser(ctx context.Context, r *http.Request) (sessionIdentity, bool, error) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return sessionIdentity{}, false, nil
	}
	payload, err := a.redis.Get(ctx, sessionKey(cookie.Value)).Bytes()
	if errors.Is(err, redis.Nil) {
		return sessionIdentity{}, false, nil
	}
	if err != nil {
		return sessionIdentity{}, false, err
	}
	var session authSession
	if err := json.Unmarshal(payload, &session); err != nil {
		_ = a.redis.Del(ctx, sessionKey(cookie.Value)).Err()
		return sessionIdentity{}, false, nil
	}
	user, enabled, err := a.store.SessionUserState(ctx, session.Username)
	if err != nil {
		return sessionIdentity{}, false, err
	}
	if !enabled || user.AuthVersion != session.AuthVersion {
		_ = a.redis.Del(ctx, sessionKey(cookie.Value)).Err()
		return sessionIdentity{}, false, nil
	}
	return sessionIdentity{Username: session.Username, Role: user.Role}, true, nil
}

func sessionKey(token string) string {
	digest := sha256.Sum256([]byte(token))
	return "fibrexwatch:session:" + hex.EncodeToString(digest[:])
}

func randomToken() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func isUnsafeMethod(method string) bool {
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
}

func validCSRF(r *http.Request) bool {
	cookie, err := r.Cookie(csrfCookieName)
	header := r.Header.Get("X-CSRF-Token")
	if err != nil || cookie.Value == "" || len(cookie.Value) != len(header) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(header)) == 1
}
