package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestClientAddress(t *testing.T) {
	trusted := []netip.Prefix{
		netip.MustParsePrefix("172.31.255.10/32"),
		netip.MustParsePrefix("10.0.0.0/24"),
		netip.MustParsePrefix("2001:db8:ffff::/48"),
	}
	const nginx = "172.31.255.10:4000"
	tests := []struct {
		name      string
		peer      string
		forwarded []string
		want      string
	}{
		{"direct client", "192.0.2.1:4000", nil, "192.0.2.1"},
		{"untrusted peer cannot spoof", "192.0.2.1:4000", []string{"198.51.100.7"}, "192.0.2.1"},
		{"trusted proxy", nginx, []string{"192.0.2.1"}, "192.0.2.1"},
		{"neighbour of the trusted proxy", "172.31.255.2:4000", []string{"192.0.2.1"}, "172.31.255.2"},
		{"loopback proxy", "127.0.0.1:4000", []string{"192.0.2.1"}, "192.0.2.1"},
		{"IPv6 loopback proxy", "[::1]:4000", []string{"192.0.2.1"}, "192.0.2.1"},
		{"spoofed leftmost value", nginx, []string{"198.51.100.7, 192.0.2.1"}, "192.0.2.1"},
		{"spoofed separate header", nginx, []string{"198.51.100.7", "192.0.2.1"}, "192.0.2.1"},
		{"multi-hop skips trusted proxies", nginx, []string{"198.51.100.7, 192.0.2.1, 10.0.0.5, 127.0.0.1"}, "192.0.2.1"},
		{"all hops trusted", nginx, []string{"10.0.0.6, 10.0.0.5"}, "10.0.0.6"},
		{"no header", nginx, nil, "172.31.255.10"},
		{"empty header", nginx, []string{""}, "172.31.255.10"},
		{"malformed entry", nginx, []string{"unknown"}, "172.31.255.10"},
		{"does not look past malformed entry", nginx, []string{"198.51.100.7, unknown, 10.0.0.5"}, "10.0.0.5"},
		{"trailing comma", nginx, []string{"198.51.100.7,"}, "172.31.255.10"},
		{"malformed entry left of the client", nginx, []string{"<script>, 192.0.2.1"}, "192.0.2.1"},
		{"IPv6 client", nginx, []string{"2001:db8::1"}, "2001:db8::1"},
		{"IPv6 spelling is canonical", nginx, []string{"2001:0DB8:0:0::1"}, "2001:db8::1"},
		{"IPv6 proxy", "[2001:db8:ffff::2]:4000", []string{"2001:db8::1"}, "2001:db8::1"},
		{"IPv4-mapped peer", "[::ffff:172.31.255.10]:4000", []string{"::ffff:192.0.2.1"}, "192.0.2.1"},
		{"zone is dropped", "[fe80::1%eth0]:4000", nil, "fe80::1"},
		{"unparseable peer", "@", []string{"192.0.2.1"}, "invalid IP"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
			request.RemoteAddr = tc.peer
			for _, value := range tc.forwarded {
				request.Header.Add("X-Forwarded-For", value)
			}
			if got := clientAddress(request, trusted).String(); got != tc.want {
				t.Fatalf("clientAddress = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestLoginAttemptKeys(t *testing.T) {
	attempt := func(username, address string) loginAttempt {
		return newLoginAttempt(username, netip.MustParseAddr(address))
	}
	base := attempt("owner", "192.0.2.1")
	if base != attempt("OWNER", "192.0.2.1") {
		t.Error("username case must not create new buckets")
	}
	otherAddress := attempt("owner", "192.0.2.2")
	if base.pairKey == otherAddress.pairKey || base.clientKey == otherAddress.clientKey {
		t.Error("another address must have its own pair and client buckets")
	}
	if base.userKey != otherAddress.userKey {
		t.Error("the user bucket must not depend on the address")
	}
	otherUser := attempt("viewer", "192.0.2.1")
	if base.pairKey == otherUser.pairKey || base.userKey == otherUser.userKey {
		t.Error("another username must have its own pair and user buckets")
	}
	if base.clientKey != otherUser.clientKey {
		t.Error("the client bucket must not depend on the username")
	}

	first, second := attempt("owner", "2001:db8::1"), attempt("owner", "2001:db8::2")
	if first != second {
		t.Error("addresses in one IPv6 /64 must share their buckets")
	}
	otherNetwork := attempt("owner", "2001:db8:0:1::1")
	if first.clientKey == otherNetwork.clientKey || first.pairKey == otherNetwork.pairKey {
		t.Error("different IPv6 /64 networks must not share a pair or client bucket")
	}

	// A username equal to an address must not share the client bucket of that address.
	if spoof := attempt("192.0.2.1", "192.0.2.1"); spoof.userKey == spoof.clientKey {
		t.Error("user and client buckets must be separate")
	}
	for _, key := range base.keys() {
		if !strings.HasPrefix(key, "fibrexwatch:login:") || strings.Contains(key, "owner") || strings.Contains(key, "192.0.2.1") {
			t.Errorf("key %q must be namespaced and hide its inputs", key)
		}
	}
}

// testLimiter connects to the Redis named by HTTPAPI_TEST_REDIS_URL, for example
// redis://localhost:6390/0. The limiter is a Lua script, so it needs a real server. Only the
// buckets that a test asks for are deleted.
func testLimiter(t *testing.T) *authenticator {
	t.Helper()
	redisURL := os.Getenv("HTTPAPI_TEST_REDIS_URL")
	if redisURL == "" {
		t.Skip("HTTPAPI_TEST_REDIS_URL is not set")
	}
	options, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatalf("parse HTTPAPI_TEST_REDIS_URL: %v", err)
	}
	client := redis.NewClient(options)
	t.Cleanup(func() { _ = client.Close() })
	return newAuthenticator(nil, client, time.Hour, false, nil)
}

func testAttempt(t *testing.T, a *authenticator, username, address string) loginAttempt {
	t.Helper()
	attempt := newLoginAttempt(t.Name()+username, netip.MustParseAddr(address))
	clean := func() { _ = a.redis.Del(context.Background(), attempt.keys()...).Err() }
	clean()
	t.Cleanup(clean)
	return attempt
}

func reserve(t *testing.T, a *authenticator, attempt loginAttempt) time.Duration {
	t.Helper()
	wait, err := a.reserveLogin(context.Background(), attempt)
	if err != nil {
		t.Fatalf("reserveLogin: %v", err)
	}
	return wait
}

func bucketCount(t *testing.T, a *authenticator, key string) int {
	t.Helper()
	count, err := a.redis.Get(context.Background(), key).Int()
	if err != nil && err != redis.Nil {
		t.Fatalf("read bucket: %v", err)
	}
	return count
}

func TestLoginLimiterPair(t *testing.T) {
	a := testLimiter(t)
	attacker := testAttempt(t, a, "owner", "192.0.2.1")
	victim := testAttempt(t, a, "owner", "192.0.2.2")
	for i := range loginPairLimit {
		if wait := reserve(t, a, attacker); wait != 0 {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	for range 200 {
		if wait := reserve(t, a, attacker); wait <= 0 || wait > loginWindow {
			t.Fatalf("wait = %s, want within (0, %s]", wait, loginWindow)
		}
	}
	// Refused attempts are not counted, so they cannot fill the user bucket.
	if count := bucketCount(t, a, attacker.userKey); count != loginPairLimit {
		t.Fatalf("user bucket = %d, want %d", count, loginPairLimit)
	}
	if wait := reserve(t, a, victim); wait != 0 {
		t.Fatal("a user was locked out by attempts from another address")
	}
}

func TestLoginLimiterClient(t *testing.T) {
	a := testLimiter(t)
	address := netip.MustParseAddr("192.0.2.1")
	testAttempt(t, a, "", address.String()) // start with an empty client bucket
	for i := range loginClientLimit {
		attempt := newLoginAttempt(fmt.Sprint(t.Name(), i), address)
		t.Cleanup(func() { _ = a.redis.Del(context.Background(), attempt.keys()...).Err() })
		if wait := reserve(t, a, attempt); wait != 0 {
			t.Fatalf("username %d refused early", i+1)
		}
	}
	if wait := reserve(t, a, newLoginAttempt(t.Name()+"next", address)); wait <= 0 {
		t.Fatal("client limit across usernames was not applied")
	}
}

func TestLoginLimiterUser(t *testing.T) {
	a := testLimiter(t)
	addresses := loginUserLimit / loginPairLimit
	for i := range addresses {
		attempt := newLoginAttempt(t.Name(), netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)}))
		t.Cleanup(func() { _ = a.redis.Del(context.Background(), attempt.keys()...).Err() })
		for range loginPairLimit {
			if wait := reserve(t, a, attempt); wait != 0 {
				t.Fatalf("address %d refused early", i+1)
			}
		}
	}
	if wait := reserve(t, a, newLoginAttempt(t.Name(), netip.MustParseAddr("198.51.100.1"))); wait <= 0 {
		t.Fatal("user limit across addresses was not applied")
	}
}

func TestLoginLimiterConcurrentAttempts(t *testing.T) {
	a := testLimiter(t)
	attempt := testAttempt(t, a, "owner", "192.0.2.1")
	var allowed atomic.Int32
	var group sync.WaitGroup
	for range 50 {
		group.Go(func() {
			if wait, err := a.reserveLogin(context.Background(), attempt); err == nil && wait == 0 {
				allowed.Add(1)
			}
		})
	}
	group.Wait()
	if got := allowed.Load(); got != loginPairLimit {
		t.Fatalf("%d parallel attempts allowed, want %d", got, loginPairLimit)
	}
}

func TestLoginLimiterExpiry(t *testing.T) {
	a := testLimiter(t)
	ctx := context.Background()
	attempt := testAttempt(t, a, "owner", "192.0.2.1")
	reserve(t, a, attempt)
	for _, key := range attempt.keys() {
		if ttl := a.redis.PTTL(ctx, key).Val(); ttl <= 0 || ttl > loginWindow {
			t.Fatalf("expiry = %s, want within (0, %s]", ttl, loginWindow)
		}
	}
	// A later attempt must not extend the window.
	a.redis.PExpire(ctx, attempt.pairKey, time.Minute)
	reserve(t, a, attempt)
	if ttl := a.redis.PTTL(ctx, attempt.pairKey).Val(); ttl > time.Minute {
		t.Fatalf("expiry was extended to %s", ttl)
	}
	// A full bucket that somehow lost its expiry must get one instead of blocking forever.
	a.redis.Set(ctx, attempt.pairKey, loginPairLimit, 0)
	if wait := reserve(t, a, attempt); wait <= 0 {
		t.Fatal("full bucket did not refuse the attempt")
	}
	if ttl := a.redis.PTTL(ctx, attempt.pairKey).Val(); ttl <= 0 {
		t.Fatal("missing expiry was not restored")
	}
}

func TestLoginLimiterSettlement(t *testing.T) {
	a := testLimiter(t)
	ctx := context.Background()
	attempt := testAttempt(t, a, "owner", "192.0.2.1")
	for range 3 {
		reserve(t, a, attempt)
	}
	if err := a.completeLogin(ctx, attempt); err != nil {
		t.Fatalf("completeLogin: %v", err)
	}
	pair, client, user := bucketCount(t, a, attempt.pairKey), bucketCount(t, a, attempt.clientKey), bucketCount(t, a, attempt.userKey)
	if pair != 0 || client != 2 || user != 2 {
		t.Fatalf("after success pair, client, user = %d, %d, %d; want 0, 2, 2", pair, client, user)
	}
	// Releasing more often than reserving must not leave negative or permanent counters.
	for range 4 {
		if err := a.releaseLogin(ctx, attempt); err != nil {
			t.Fatalf("releaseLogin: %v", err)
		}
	}
	if existing := a.redis.Exists(ctx, attempt.keys()...).Val(); existing != 0 {
		t.Fatalf("%d counters left after release", existing)
	}
}

func TestLoginFailsClosedWithoutRedis(t *testing.T) {
	client := redis.NewClient(&redis.Options{
		Dialer: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("redis is down")
		},
		MaxRetries: -1,
	})
	t.Cleanup(func() { _ = client.Close() })
	a := newAuthenticator(nil, client, time.Hour, false, nil)
	body := strings.NewReader(`{"username":"owner","password":"secret"}`)
	response := httptest.NewRecorder()
	// The store is nil, so reaching the password check would panic.
	a.login(response, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", body))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", response.Code)
	}
}

func TestLoginRefusedWhenLimited(t *testing.T) {
	a := testLimiter(t)
	attempt := testAttempt(t, a, "", "192.0.2.1")
	for range loginPairLimit {
		reserve(t, a, attempt)
	}
	body := strings.NewReader(fmt.Sprintf(`{"username":%q,"password":"wrong"}`, t.Name()))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", body)
	request.RemoteAddr = "127.0.0.1:4000"
	request.Header.Set("X-Forwarded-For", "198.51.100.7, 192.0.2.1")
	response := httptest.NewRecorder()
	a.login(response, request) // the store is nil, so reaching the password check would panic
	if response.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", response.Code)
	}
	seconds, err := strconv.Atoi(response.Header().Get("Retry-After"))
	if err != nil || seconds < 1 || seconds > int(loginWindow.Seconds()) {
		t.Fatalf("Retry-After = %q", response.Header().Get("Retry-After"))
	}
}
