package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// SECURITY: login throttling policy. Each attempt is counted in three fixed windows:
//
//   - pair: username + client address. Stops one client guessing one password, without
//     affecting the same user on another address.
//   - client: client address across all usernames. Stops one client trying a few passwords on many
//     accounts. It leaves room for several people behind one NAT address.
//   - user: username across all addresses. Slows guessing distributed over many addresses. A cap
//     like this can be abused to lock a user out, so it is 20 times the pair limit: filling it
//     takes at least 20 separate clients, and it clears by itself when the window ends.
//
// An IPv6 client is identified by its /64 network; see clientNetwork.
const (
	loginPairLimit   = 5
	loginClientLimit = 30
	loginUserLimit   = 100
	loginWindow      = 15 * time.Minute
)

// reserveLoginScript counts an attempt in every bucket, or in none if any bucket is full, and
// returns how many milliseconds to wait (0 when the attempt may proceed). Being one script makes
// the check and the increment atomic. The expiry is set whenever it is missing, so a counter can
// never become permanent, and is not extended by later attempts, so a slow trickle of failures
// cannot keep a user locked out.
//
// KEYS: buckets. ARGV: window in milliseconds, then the limit of each bucket.
var reserveLoginScript = redis.NewScript(`
local wait = 0
for i, key in ipairs(KEYS) do
	if tonumber(redis.call('GET', key) or '0') >= tonumber(ARGV[i + 1]) then
		local ttl = redis.call('PTTL', key)
		if ttl < 0 then
			redis.call('PEXPIRE', key, ARGV[1])
			ttl = tonumber(ARGV[1])
		end
		wait = math.max(wait, ttl, 1)
	end
end
if wait > 0 then
	return wait
end
for _, key in ipairs(KEYS) do
	redis.call('INCR', key)
	if redis.call('PTTL', key) < 0 then
		redis.call('PEXPIRE', key, ARGV[1])
	end
end
return 0
`)

// releaseLoginScript takes one attempt back from every bucket. DECR keeps the expiry, and missing
// keys are skipped because DECR would create them without one.
var releaseLoginScript = redis.NewScript(`
for _, key in ipairs(KEYS) do
	local count = tonumber(redis.call('GET', key) or '0')
	if count > 1 then
		redis.call('DECR', key)
	elseif count == 1 then
		redis.call('DEL', key)
	end
end
return 0
`)

// loginAttempt identifies the Redis buckets that one login attempt is counted in.
type loginAttempt struct {
	pairKey   string
	clientKey string
	userKey   string
}

func newLoginAttempt(username string, address netip.Addr) loginAttempt {
	// Case variants of a name share a bucket, so changing the case buys no extra attempts.
	username = strings.ToLower(username)
	client := clientNetwork(address)
	return loginAttempt{
		pairKey:   loginBucketKey("pair", username, client),
		clientKey: loginBucketKey("client", client),
		userKey:   loginBucketKey("user", username),
	}
}

func (l loginAttempt) keys() []string {
	return []string{l.pairKey, l.clientKey, l.userKey}
}

// loginBucketKey hashes the parts so usernames and addresses are not readable in Redis and
// client-supplied text cannot shape a key.
func loginBucketKey(kind string, parts ...string) string {
	digest := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "fibrexwatch:login:" + kind + ":" + hex.EncodeToString(digest[:])
}

// clientNetwork groups an IPv6 address by its /64. One host normally controls a whole /64 and
// could otherwise get new buckets for every attempt. Like people behind one IPv4 NAT address, hosts
// in one /64 share their limits.
func clientNetwork(address netip.Addr) string {
	if address.Is6() {
		if prefix, err := address.Prefix(64); err == nil {
			return prefix.String()
		}
	}
	return address.String()
}

// reserveLogin counts the attempt before the password is checked. SECURITY: counting only after a
// failure would let a burst of parallel requests pass the check while bcrypt is still running. A
// positive duration means the attempt is refused and was not counted. Unknown usernames are
// counted like real ones, so the limiter does not reveal which accounts exist. If Redis is
// unavailable the caller must refuse the login (fail closed): sessions need Redis anyway.
func (a *authenticator) reserveLogin(ctx context.Context, attempt loginAttempt) (time.Duration, error) {
	wait, err := reserveLoginScript.Run(ctx, a.redis, attempt.keys(),
		loginWindow.Milliseconds(), loginPairLimit, loginClientLimit, loginUserLimit).Int64()
	return time.Duration(wait) * time.Millisecond, err
}

// releaseLogin takes back a reservation that did not turn out to be a wrong password.
func (a *authenticator) releaseLogin(ctx context.Context, attempt loginAttempt) error {
	return releaseLoginScript.Run(ctx, a.redis, attempt.keys()).Err()
}

// completeLogin settles the counters after a successful login. SECURITY: only the pair bucket is
// cleared. Clearing the others would let an attacker reset the client limit with an account of
// their own, or have the real user's logins reset the distributed-guessing limit.
func (a *authenticator) completeLogin(ctx context.Context, attempt loginAttempt) error {
	pipe := a.redis.TxPipeline()
	pipe.Del(ctx, attempt.pairKey)
	// Eval, not Run: the EVALSHA fallback in Run cannot work inside a transaction.
	releaseLoginScript.Eval(ctx, pipe, []string{attempt.clientKey, attempt.userKey})
	_, err := pipe.Exec(ctx)
	return err
}

// clientAddress returns the address that login attempts are attributed to.
//
// SECURITY: X-Forwarded-For is client input except for the entries appended by our own proxies,
// so it is read only when the peer is a trusted proxy, and from the right. The first address that
// is not a trusted proxy is the closest one we did not write ourselves. Anything further left can
// be forged. A malformed entry ends the walk for the same reason: the last address that a trusted
// proxy vouched for is used instead of looking past it.
func clientAddress(r *http.Request, trustedProxies []netip.Prefix) netip.Addr {
	address := peerAddress(r.RemoteAddr)
	if !trustedProxy(address, trustedProxies) {
		return address
	}
	// Join repeated headers: Get would return only the first, which may be the client's own.
	forwarded := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(forwarded) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(forwarded[i]))
		if err != nil {
			return address
		}
		address = normalizeAddress(hop)
		if !trustedProxy(address, trustedProxies) {
			return address
		}
	}
	return address
}

// peerAddress parses http.Request.RemoteAddr. It returns the zero Addr if that is not an IP
// address: such a peer is never trusted, and all such peers share one bucket.
func peerAddress(remoteAddr string) netip.Addr {
	if peer, err := netip.ParseAddrPort(remoteAddr); err == nil {
		return normalizeAddress(peer.Addr())
	}
	address, err := netip.ParseAddr(remoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	return normalizeAddress(address)
}

// normalizeAddress gives each client one spelling. ::ffff:192.0.2.1 becomes 192.0.2.1, and the
// IPv6 zone, which is free text, is dropped.
func normalizeAddress(address netip.Addr) netip.Addr {
	return address.Unmap().WithZone("")
}

// trustedProxy reports whether the address may supply X-Forwarded-For. Loopback is always trusted
// so that a proxy on the same host, such as the Vite development server, works by default.
func trustedProxy(address netip.Addr, trustedProxies []netip.Prefix) bool {
	if address.IsLoopback() {
		return true
	}
	for _, prefix := range trustedProxies {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}
