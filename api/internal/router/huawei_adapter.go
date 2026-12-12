package router

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var huaweiProductName = regexp.MustCompile(`var\s+ProductName\s*=\s*'([^']+)'`)
var localAssetPath = regexp.MustCompile(`(?i)(?:src|href)=["'](/[^"'?#]+)`)
var localPageReference = regexp.MustCompile(`(?i)([a-z0-9_./-]+\.(?:asp|html|cgi))`)
var javascriptIdentifier = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]{2,}`)
var javascriptFunction = regexp.MustCompile(`(?i)function\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(([^)]*)\)`)
var menuDataCall = regexp.MustCompile(`(?s)new\s+stMenuData\s*\((.*?)\)`)
var wanEthStatsCall = regexp.MustCompile(`(?s)(?:new\s+)?WanEthStats\s*\((.*?)\)`)
var wanInfoStatsCall = regexp.MustCompile(`(?s)(?:new\s+)?WaninfoStats\s*\((.*?)\)`)
var userDeviceInfoCall = regexp.MustCompile(`(?s)(?:new\s+)?stUserDevInfoPTVDF\s*\((.*?)\)`)
var lanUserDeviceCall = regexp.MustCompile(`(?s)(?:new\s+)?USERDevice\s*\((.*?)\)`)
var javascriptStringLiteral = regexp.MustCompile(`["']([^"']+)["']`)
var javascriptHexEscape = regexp.MustCompile(`\\x([0-9a-fA-F]{2})`)
var localNavigationPath = regexp.MustCompile(`(?i)(?:window\.)?location(?:\.href)?\s*=\s*["'](/[^"'?#]+)`)
var localPageName = regexp.MustCompile(`(?i)var\s+pageName\s*=\s*["'](/[^"'?#]*)`)
var loginFailureFlag = regexp.MustCompile(`LoginFailedFlag\s*=\s*['"]1['"]`)
var loginTimes = regexp.MustCompile(`LoginTimes\s*=\s*['"]([1-9][0-9]*)['"]`)
var loginUsernameField = regexp.MustCompile(`(?i)id\s*=\s*["']txt_Username["']`)

const huaweiWANInfoPath = "/html/bbsp/waninfo/waninfo.asp"
const huaweiWANListInfoPath = "/html/bbsp/common/wan_list_info.asp"
const huaweiUserDevicePagePath = "/html/bbsp/userdevinfo/userdevinfo1.asp"
const huaweiUserDeviceInfoPath = "/html/bbsp/userdevinfo/getuserdevinfo.asp"
const huaweiLANUserDeviceInfoPath = "/html/bbsp/common/GetLanUserDevInfo.asp"

var huaweiWANStatsPaths = []string{
	"/html/bbsp/common/get_wan_list_ipwanstat.asp",
	"/html/bbsp/common/get_wan_list_pppwanstat.asp",
}

// huaweiWANPaths lists every page that may carry WAN counters or service types.
// The order matters: the first record found for a WAN wins.
var huaweiWANPaths = append([]string{huaweiWANInfoPath, huaweiWANListInfoPath}, huaweiWANStatsPaths...)

var (
	ErrCredentialsRequired  = errors.New("Huawei router credentials are required")
	ErrAuthenticationFailed = errors.New("Huawei router authentication failed")
	// ErrLoginDeferred is returned, wrapped in a *LoginDeferredError, when a
	// login is refused locally without contacting the ONT.
	ErrLoginDeferred = errors.New("Huawei router login deferred")
	// errLoginRejected marks a login the ONT explicitly refused (LoginFailedFlag
	// or a LoginTimes failure count). Other ErrAuthenticationFailed cases, such
	// as an error status or a bare bounce to the login page, are ambiguous: the
	// ONT also does that while it boots.
	errLoginRejected = fmt.Errorf("%w: router rejected the credentials", ErrAuthenticationFailed)
)

// huaweiLoginCooldown is how long logins are paused after the ONT explicitly
// rejects one. The ONT also rejects logins while a person holds its single
// admin session, so the pause is timed rather than permanent; it stays long
// enough that retries cannot trip the firmware's LoginTimes lockout.
const huaweiLoginCooldown = 15 * time.Minute

// huaweiAmbiguousLoginCooldown is how long logins are paused after a login
// fails without an explicit rejection marker, e.g. while the ONT is still
// booting after a power cut. A genuine rejection is caught by the next
// attempt's LoginFailedFlag/LoginTimes and then gets the full cooldown.
const huaweiAmbiguousLoginCooldown = 2 * time.Minute

// huaweiMinLoginInterval is the minimum time between two login attempts of one
// adapter, whatever the outcome of the previous attempt.
const huaweiMinLoginInterval = 60 * time.Second

// LoginDeferredError reports that a login was not attempted, and when the next
// attempt will be allowed.
type LoginDeferredError struct {
	RetryAt time.Time
	Reason  string
}

func (e *LoginDeferredError) Error() string {
	return fmt.Sprintf("%s: %s until %s", ErrLoginDeferred, e.Reason, e.RetryAt.Format(time.RFC3339))
}

func (e *LoginDeferredError) Unwrap() error { return ErrLoginDeferred }

// HuaweiAdapter performs read-only discovery and counter collection against
// the ONT web interface.
type HuaweiAdapter struct {
	baseURL       string
	client        *http.Client
	username      string
	password      string
	authMu        sync.Mutex
	authenticated bool
	now           func() time.Time // injectable clock for login pacing
	lastLoginAt   time.Time        // start of the last login attempt
	cooldownUntil time.Time        // no login before this, after a rejection
	landingPath   string
	landingBody   string
	writesEnabled bool // see WithRouterWrites; MAC-filter blocking is the only write

	// wanMu guards the WAN connections (domain to counter source) counted by
	// the last accepted ConnectionCounters reading, used to reject partial
	// readings, and the number of consecutive readings rejected since.
	wanMu                sync.Mutex
	lastWANSources       map[string]string
	lastWANByServiceType bool
	wanRejections        int
	wanPlan              *huaweiWANPlan // nil when the next poll must read every WAN page

	uptime huaweiUptimeState // see uptimeSeconds; backs off after a failed read
}

// huaweiWANRebaselineAfter is how many consecutive WAN readings may be rejected
// before the current selection is accepted as the new reference. It lets
// collection recover, after a few minutes of polls, from a WAN that the ISP
// removed or renumbered, instead of failing until the worker restarts.
const huaweiWANRebaselineAfter = 5

// huaweiWANFullFetchInterval is how often every WAN page is read again, to
// notice a WAN that appeared on a page the reduced polls skip.
const huaweiWANFullFetchInterval = time.Hour

type sessionDiagnostic struct {
	responseCookies int
	jarCookies      int
	sessionCookie   bool
	sessionUpdated  bool
	responseMeta    []string
	jarNames        []string
}

func (d sessionDiagnostic) String() string {
	return fmt.Sprintf("responseCookies=%d responseMeta=%v jarCookies=%d jarNames=%v sessionCookie=%t sessionUpdated=%t",
		d.responseCookies, d.responseMeta, d.jarCookies, d.jarNames, d.sessionCookie, d.sessionUpdated)
}

func NewHuaweiAdapter(baseURL string, insecureTLS bool, username, password string, opts ...HuaweiAdapterOption) (*HuaweiAdapter, error) {
	baseURL = strings.TrimRight(baseURL, "/")
	if !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
		return nil, fmt.Errorf("router address must include http:// or https://")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecureTLS} //nolint:gosec
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("create cookie jar: %w", err)
	}
	adapter := &HuaweiAdapter{
		baseURL:  baseURL,
		client:   &http.Client{Timeout: 8 * time.Second, Transport: transport, Jar: jar},
		username: username,
		password: password,
		now:      time.Now,
	}
	for _, opt := range opts {
		opt(adapter)
	}
	return adapter, nil
}

func (h *HuaweiAdapter) HasCredentials() bool {
	return h.username != "" && h.password != ""
}

// WithClock replaces the clock used to pace login attempts. It is meant for
// tests.
func WithClock(now func() time.Time) HuaweiAdapterOption {
	return func(h *HuaweiAdapter) {
		h.now = now
	}
}

// Authenticate establishes one router session per process. Login attempts are
// paced to avoid triggering the MTN firmware's login lockout: attempts are at
// least huaweiMinLoginInterval apart, and a credential rejection pauses logins
// for huaweiLoginCooldown. A paced attempt returns a *LoginDeferredError
// without contacting the ONT.
func (h *HuaweiAdapter) Authenticate(ctx context.Context) error {
	h.authMu.Lock()
	defer h.authMu.Unlock()
	if h.authenticated {
		return nil
	}
	return h.login(ctx)
}

func (h *HuaweiAdapter) reauthenticate(ctx context.Context) error {
	h.authMu.Lock()
	defer h.authMu.Unlock()
	h.authenticated = false
	return h.login(ctx)
}

// login performs one paced login attempt. The caller must hold authMu.
func (h *HuaweiAdapter) login(ctx context.Context) error {
	if !h.HasCredentials() {
		return ErrCredentialsRequired
	}
	now := h.now()
	if now.Before(h.cooldownUntil) {
		return &LoginDeferredError{RetryAt: h.cooldownUntil, Reason: "router rejected the last login"}
	}
	if !h.lastLoginAt.IsZero() {
		if next := h.lastLoginAt.Add(huaweiMinLoginInterval); now.Before(next) {
			return &LoginDeferredError{RetryAt: next, Reason: "minimum login interval"}
		}
	}
	h.lastLoginAt = now
	err := h.authenticate(ctx)
	switch {
	case errors.Is(err, errLoginRejected):
		h.cooldownUntil = now.Add(huaweiLoginCooldown)
	case errors.Is(err, ErrAuthenticationFailed):
		h.cooldownUntil = now.Add(huaweiAmbiguousLoginCooldown)
	}
	h.authenticated = err == nil
	// The ONT may have rebooted or changed; read every WAN page again.
	h.setWANPlan(nil)
	return err
}

func (h *HuaweiAdapter) authenticate(ctx context.Context) error {
	if !h.HasCredentials() {
		return ErrCredentialsRequired
	}
	token, err := h.fetchLoginToken(ctx)
	if err != nil {
		return err
	}
	form := url.Values{
		"UserName":     {h.username},
		"PassWord":     {base64.StdEncoding.EncodeToString([]byte(h.password))},
		"Language":     {"english"},
		"x.X_HW_Token": {token},
	}
	routerURL, err := url.Parse(h.baseURL)
	if err != nil {
		return fmt.Errorf("parse router address: %w", err)
	}
	h.client.Jar.SetCookies(routerURL, []*http.Cookie{{
		Name:  "Cookie",
		Value: "body:Language:english:id=-1",
		Path:  "/",
	}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.baseURL+"/login.cgi", strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("create login request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", h.baseURL+"/login.asp")
	req.Header.Set("Origin", h.baseURL)
	response, err := h.client.Do(req)
	if err != nil {
		return fmt.Errorf("submit router login: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read login response: %w", err)
	}
	if loginFailureFlag.Match(body) || loginTimes.Match(body) {
		return errLoginRejected
	}
	if response.StatusCode >= http.StatusBadRequest ||
		strings.HasSuffix(response.Request.URL.Path, "/login.asp") {
		return ErrAuthenticationFailed
	}
	landingPath := response.Request.URL.Path
	landingBody := string(body)
	if strings.HasSuffix(landingPath, "/login.cgi") {
		diagnostic := h.sessionDiagnostic(routerURL, response)
		match := localNavigationPath.FindStringSubmatch(landingBody)
		landingPath = "/"
		pageNameMatch := localPageName.FindStringSubmatch(landingBody)
		if len(pageNameMatch) == 2 {
			landingPath = pageNameMatch[1]
		} else if len(match) == 2 {
			if strings.HasSuffix(match[1], "/login.asp") {
				return ErrAuthenticationFailed
			}
			landingPath = match[1]
		}
		// MTN's Waiting page points to "/", while the browser ultimately opens
		// the operator-confirmed authenticated landing page at /index.asp.
		if landingPath == "/" {
			landingPath = "/index.asp"
		}
		page, err := h.fetchPage(ctx, landingPath)
		if err != nil {
			return fmt.Errorf("follow authenticated landing page (%s, responseBytes=%d): %w", diagnostic.String(), len(body), err)
		}
		landingBody = page
	}
	h.landingPath = landingPath
	h.landingBody = landingBody
	return nil
}

func (h *HuaweiAdapter) sessionDiagnostic(routerURL *url.URL, response *http.Response) sessionDiagnostic {
	diagnostic := sessionDiagnostic{responseCookies: len(response.Cookies())}
	for _, cookie := range response.Cookies() {
		diagnostic.responseMeta = append(diagnostic.responseMeta, fmt.Sprintf("%s(path=%q secure=%t maxAge=%d)", cookie.Name, cookie.Path, cookie.Secure, cookie.MaxAge))
	}
	for _, cookie := range h.client.Jar.Cookies(routerURL) {
		diagnostic.jarCookies++
		diagnostic.jarNames = append(diagnostic.jarNames, cookie.Name)
		if cookie.Name == "Cookie" {
			diagnostic.sessionCookie = true
			diagnostic.sessionUpdated = cookie.Value != "body:Language:english:id=-1"
		}
	}
	return diagnostic
}

func (h *HuaweiAdapter) fetchPage(ctx context.Context, path string) (string, error) {
	return h.requestPage(ctx, http.MethodGet, path)
}

func (h *HuaweiAdapter) requestPage(ctx context.Context, method, path string) (string, error) {
	return h.requestPageBody(ctx, method, path, "")
}

func (h *HuaweiAdapter) requestPageBody(ctx context.Context, method, path, requestBody string) (string, error) {
	return h.requestPageBodyWithReferer(ctx, method, path, requestBody, huaweiUserDevicePagePath)
}

func (h *HuaweiAdapter) requestPageBodyWithReferer(ctx context.Context, method, path, requestBody, refererPath string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, method, h.baseURL+path, strings.NewReader(requestBody))
	if err != nil {
		return "", fmt.Errorf("create page request: %w", err)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.Header.Set("Referer", h.baseURL+refererPath)
	}
	response, err := h.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("request page: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return "", ErrAuthenticationFailed
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("request page: status %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read page: %w", err)
	}
	if loginFailureFlag.Match(body) || loginTimes.Match(body) || loginUsernameField.Match(body) {
		return "", ErrAuthenticationFailed
	}
	return string(body), nil
}

func splitJavaScriptArgs(input string) []string {
	args := make([]string, 0)
	start := 0
	var quote rune
	escaped := false
	for index, char := range input {
		if escaped {
			escaped = false
			continue
		}
		if char == '\\' && quote != 0 {
			escaped = true
			continue
		}
		if char == '\'' || char == '"' {
			if quote == 0 {
				quote = char
			} else if quote == char {
				quote = 0
			}
			continue
		}
		if char == ',' && quote == 0 {
			args = append(args, input[start:index])
			start = index + 1
		}
	}
	args = append(args, input[start:])
	return args
}

// huaweiWANCounter holds the cumulative counters of one WAN connection,
// identified by its TR-098 domain (for example
// InternetGatewayDevice.WANDevice.1.WANConnectionDevice.2.WANPPPConnection.1).
type huaweiWANCounter struct {
	Domain   string
	Source   string // record type the counters came from, e.g. WanEthStats
	Page     int    // index of the document the counters came from
	Download uint64
	Upload   uint64
	// Err is set when the record could not be parsed. It fails the reading
	// only if this WAN is counted, so a malformed TR-069 or VoIP record does
	// not stop internet usage collection.
	Err error
}

// huaweiWANSelection is the set of WAN connections counted as internet usage.
type huaweiWANSelection struct {
	Counters []huaweiWANCounter
	// ByServiceType reports whether the WAN list exposed a service type for
	// the counted connections. When false, every de-duplicated WAN was counted.
	ByServiceType bool
	// ServicePages are the indexes of the documents that supplied the service
	// types of the counted connections.
	ServicePages []int
}

// huaweiWANServiceTokens are the values the ONT uses in X_HW_SERVICELIST,
// either alone or joined with "_" (for example "TR069_INTERNET").
var huaweiWANServiceTokens = map[string]struct{}{
	"INTERNET": {}, "TR069": {}, "VOIP": {}, "IPTV": {}, "OTHER": {},
}

// huaweiWANConnectionName matches default Huawei WAN names such as
// "2_INTERNET_R_VID_10" or "1_TR069_VOIP_R_VID_".
var huaweiWANConnectionName = regexp.MustCompile(`^\d+_([A-Z0-9_]+?)_[RB]_VID_`)

// huaweiWANListRecord matches WAN-list constructor calls whose first argument
// is a quoted domain, such as new WanPPP("InternetGatewayDevice...", ...).
// Requiring a quoted first argument skips wrappers like new Array(new WanPPP(...)).
var huaweiWANListRecord = regexp.MustCompile(`(?s)new\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(\s*("[^"]*"|'[^']*')([^)]*)\)`)

func parseHuaweiWANStats(document string) (download, upload uint64, err error) {
	selection, err := selectHuaweiInternetWANs(document)
	if err != nil {
		return 0, 0, err
	}
	return sumHuaweiWANCounters(selection.Counters)
}

// parseHuaweiWANCounterRecords extracts one counter record per WAN domain.
//
// WanEthStats records are read before WaninfoStats records, each in document
// order across all documents, and the first record seen for a domain wins. A fixed source per
// domain keeps successive readings comparable; taking the larger of two
// sources could switch between a 32-bit and a 64-bit counter between polls.
//
// Calls whose first argument is not a quoted string (function declarations or
// script code) are not data and are ignored. A record with an empty domain is
// an error. A record whose counters cannot be parsed is kept with Err set:
// skipping it would shrink the total and look like a counter reset.
func parseHuaweiWANCounterRecords(documents ...string) ([]huaweiWANCounter, error) {
	type counterRecord struct {
		name          string
		call          *regexp.Regexp
		receivedIndex int
		sentIndex     int
	}
	recordsByType := []counterRecord{
		// WanEthStats(domain, BytesReceived, PacketsReceived, BytesSent, PacketsSent)
		{name: "WanEthStats", call: wanEthStatsCall, receivedIndex: 1, sentIndex: 3},
		// WaninfoStats(domain, BytesSent, BytesReceived, ...)
		{name: "WaninfoStats", call: wanInfoStatsCall, receivedIndex: 2, sentIndex: 1},
	}
	records := make([]huaweiWANCounter, 0)
	seen := make(map[string]struct{})
	for _, recordType := range recordsByType {
		for page, document := range documents {
			for _, match := range recordType.call.FindAllStringSubmatch(document, -1) {
				args := splitJavaScriptArgs(match[1])
				if !isJavaScriptStringLiteral(args[0]) {
					continue
				}
				domain := normalizeHuaweiWANDomain(args[0])
				if domain == "" {
					return nil, fmt.Errorf("Huawei %s record has an empty WAN domain", recordType.name)
				}
				if _, exists := seen[domain]; exists {
					continue
				}
				seen[domain] = struct{}{}
				record := parseHuaweiWANCounter(recordType.name, domain, args,
					recordType.receivedIndex, recordType.sentIndex)
				record.Page = page
				records = append(records, record)
			}
		}
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("Huawei WAN counter records were not found")
	}
	return records, nil
}

// parseHuaweiWANCounter reads the received and sent byte counters at the
// given argument positions of one stats record. Parse failures are reported
// through the returned counter's Err.
func parseHuaweiWANCounter(source, domain string, args []string, receivedIndex, sentIndex int) huaweiWANCounter {
	counter := huaweiWANCounter{Domain: domain, Source: source}
	if len(args) <= receivedIndex || len(args) <= sentIndex {
		counter.Err = fmt.Errorf("Huawei %s record for %s has %d fields", source, domain, len(args))
		return counter
	}
	received, err := parseHuaweiCounter(args[receivedIndex])
	if err != nil {
		counter.Err = fmt.Errorf("parse Huawei %s received bytes for %s: %w", source, domain, err)
		return counter
	}
	sent, err := parseHuaweiCounter(args[sentIndex])
	if err != nil {
		counter.Err = fmt.Errorf("parse Huawei %s sent bytes for %s: %w", source, domain, err)
		return counter
	}
	counter.Download = received
	counter.Upload = sent
	return counter
}

// parseHuaweiWANServiceTypes maps WAN domains to the services they carry,
// taken from WAN-list records (WanIP/WanPPP and similar) in the same pages.
// The X_HW_SERVICELIST value (for example "TR069_INTERNET") is preferred. The
// field position differs between firmware builds, so it is found by its
// value. The default connection name ("2_INTERNET_R_VID_10") is the fallback.
func parseHuaweiWANServiceTypes(document string) map[string]map[string]struct{} {
	services := make(map[string]map[string]struct{})
	for _, match := range huaweiWANListRecord.FindAllStringSubmatch(document, -1) {
		if len(match) != 4 || match[1] == "WanEthStats" || match[1] == "WaninfoStats" {
			continue
		}
		domain := normalizeHuaweiWANDomain(match[2])
		if domain == "" {
			continue
		}
		if _, exists := services[domain]; exists {
			continue
		}
		if found := huaweiWANServicesFromArgs(splitJavaScriptArgs(match[3])); len(found) > 0 {
			services[domain] = found
		}
	}
	return services
}

func huaweiWANServicesFromArgs(args []string) map[string]struct{} {
	for _, arg := range args {
		if found := huaweiWANServiceList(strings.ToUpper(parseHuaweiString(arg))); found != nil {
			return found
		}
	}
	for _, arg := range args {
		name := huaweiWANConnectionName.FindStringSubmatch(strings.ToUpper(parseHuaweiString(arg)))
		if len(name) != 2 {
			continue
		}
		if found := huaweiWANServiceList(name[1]); found != nil {
			return found
		}
	}
	return nil
}

// huaweiWANServiceList returns the services in value, or nil when value is
// not made only of known service tokens.
func huaweiWANServiceList(value string) map[string]struct{} {
	if value == "" {
		return nil
	}
	found := make(map[string]struct{})
	for _, token := range strings.Split(value, "_") {
		if _, known := huaweiWANServiceTokens[token]; !known {
			return nil
		}
		found[token] = struct{}{}
	}
	return found
}

// selectHuaweiInternetWANs returns the de-duplicated WAN counters that carry
// internet traffic. TR-069 management, VoIP and IPTV WANs are excluded. The
// first document that gives a WAN's counters or service types wins.
func selectHuaweiInternetWANs(documents ...string) (huaweiWANSelection, error) {
	records, err := parseHuaweiWANCounterRecords(documents...)
	if err != nil {
		return huaweiWANSelection{}, err
	}
	services := make(map[string]map[string]struct{})
	servicePage := make(map[string]int)
	for page, document := range documents {
		for domain, found := range parseHuaweiWANServiceTypes(document) {
			if _, exists := services[domain]; !exists {
				services[domain] = found
				servicePage[domain] = page
			}
		}
	}
	typed := false
	for _, record := range records {
		if _, ok := services[record.Domain]; ok {
			typed = true
			break
		}
	}
	if !typed {
		// The pages did not expose a service type for any counted WAN (some
		// firmware builds omit the WAN list). Counting every de-duplicated WAN
		// is the only option left; on single-WAN ONTs it is also correct.
		if err := huaweiWANCountersError(records); err != nil {
			return huaweiWANSelection{}, err
		}
		return huaweiWANSelection{Counters: records}, nil
	}
	selected := make([]huaweiWANCounter, 0, len(records))
	servicePages := make([]int, 0, len(records))
	for _, record := range records {
		// A WAN with no known service type is excluded once others are typed,
		// because it cannot be shown to carry internet traffic.
		if _, internet := services[record.Domain]["INTERNET"]; internet {
			selected = append(selected, record)
			servicePages = append(servicePages, servicePage[record.Domain])
		}
	}
	if len(selected) == 0 {
		return huaweiWANSelection{}, fmt.Errorf("Huawei WAN list has no INTERNET connection with counters")
	}
	if err := huaweiWANCountersError(selected); err != nil {
		return huaweiWANSelection{}, err
	}
	return huaweiWANSelection{Counters: selected, ByServiceType: true, ServicePages: servicePages}, nil
}

// huaweiWANCountersError returns the first parse error among counters.
func huaweiWANCountersError(counters []huaweiWANCounter) error {
	for _, counter := range counters {
		if counter.Err != nil {
			return counter.Err
		}
	}
	return nil
}

func sumHuaweiWANCounters(counters []huaweiWANCounter) (download, upload uint64, err error) {
	for _, counter := range counters {
		if ^uint64(0)-download < counter.Download || ^uint64(0)-upload < counter.Upload {
			return 0, 0, fmt.Errorf("Huawei WAN counters overflowed")
		}
		download += counter.Download
		upload += counter.Upload
	}
	return download, upload, nil
}

func normalizeHuaweiWANDomain(value string) string {
	return strings.TrimSuffix(strings.TrimSpace(parseHuaweiString(value)), ".")
}

func isJavaScriptStringLiteral(value string) bool {
	value = strings.TrimSpace(value)
	return len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0]
}

func parseHuaweiCounter(value string) (uint64, error) {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	return strconv.ParseUint(value, 10, 64)
}

func relevantStructures(document string) []string {
	keywords := []string{"wan", "device", "client", "host", "user", "stat", "traffic", "info", "data"}
	seen := make(map[string]struct{})
	structures := make([]string, 0)
	for _, match := range javascriptFunction.FindAllStringSubmatch(document, -1) {
		if len(match) != 3 {
			continue
		}
		signature := match[1] + "(" + strings.Join(strings.Fields(match[2]), "") + ")"
		lower := strings.ToLower(signature)
		relevant := false
		for _, keyword := range keywords {
			if strings.Contains(lower, keyword) {
				relevant = true
				break
			}
		}
		if !relevant {
			continue
		}
		if _, exists := seen[signature]; exists {
			continue
		}
		seen[signature] = struct{}{}
		structures = append(structures, signature)
	}
	return structures
}

func containsPath(paths []string, wanted string) bool {
	for _, path := range paths {
		if path == wanted {
			return true
		}
	}
	return false
}

func relevantIdentifiers(document string) []string {
	keywords := []string{"byte", "packet", "receive", "received", "send", "sent", "upload", "download", "uptime", "traffic", "device", "client", "host", "mac", "address", "rate"}
	seen := make(map[string]struct{})
	fields := make([]string, 0)
	for _, identifier := range javascriptIdentifier.FindAllString(document, -1) {
		lower := strings.ToLower(identifier)
		relevant := false
		for _, keyword := range keywords {
			if strings.Contains(lower, keyword) {
				relevant = true
				break
			}
		}
		if !relevant {
			continue
		}
		if _, exists := seen[identifier]; exists {
			continue
		}
		seen[identifier] = struct{}{}
		fields = append(fields, identifier)
	}
	return fields
}

func (h *HuaweiAdapter) fetchLoginToken(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.baseURL+"/asp/GetRandCount.asp", nil)
	if err != nil {
		return "", fmt.Errorf("create login token request: %w", err)
	}
	response, err := h.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("request login token: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4096))
	if err != nil {
		return "", fmt.Errorf("read login token: %w", err)
	}
	// This firmware prefixes GetRandCount.asp with a UTF-8 BOM. Browsers remove
	// it while decoding the AJAX response, so the native client must do the same.
	token := strings.TrimSpace(strings.TrimPrefix(string(body), "\uFEFF"))
	if response.StatusCode != http.StatusOK || token == "" {
		return "", fmt.Errorf("request login token: invalid response")
	}
	return token, nil
}

func (h *HuaweiAdapter) Identity(ctx context.Context) (Identity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.baseURL+"/", nil)
	if err != nil {
		return Identity{}, fmt.Errorf("create identity request: %w", err)
	}
	response, err := h.client.Do(req)
	if err != nil {
		return Identity{}, fmt.Errorf("request login page: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Identity{}, fmt.Errorf("request login page: status %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return Identity{}, fmt.Errorf("read login page: %w", err)
	}
	model, err := parseHuaweiProductName(string(body))
	if err != nil {
		return Identity{}, err
	}
	return Identity{Manufacturer: "Huawei", Model: model}, nil
}

func parseHuaweiProductName(page string) (string, error) {
	match := huaweiProductName.FindStringSubmatch(page)
	if len(match) != 2 {
		return "", fmt.Errorf("Huawei ProductName was not found on login page")
	}
	return strings.ReplaceAll(match[1], `\x2d`, "-"), nil
}

func (h *HuaweiAdapter) Capabilities(context.Context) (Capabilities, error) {
	return Capabilities{ConnectionCounters: true, ConnectedDevices: true, DeviceBlocking: h.writesEnabled}, nil
}

func (h *HuaweiAdapter) ConnectionCounters(ctx context.Context) (TrafficCounters, error) {
	if err := h.Authenticate(ctx); err != nil {
		return TrafficCounters{}, err
	}
	counters, err := h.connectionCounters(ctx)
	if !errors.Is(err, ErrAuthenticationFailed) {
		return counters, err
	}
	if err := h.reauthenticate(ctx); err != nil {
		return TrafficCounters{}, fmt.Errorf("renew Huawei router session: %w", err)
	}
	return h.connectionCounters(ctx)
}

// connectionCounters reads the WAN counters, then the uptime.
//
// RecordedAt is when the counters were sampled, not when the poll finished: see
// huaweiWANReading.sampledAt.
func (h *HuaweiAdapter) connectionCounters(ctx context.Context) (TrafficCounters, error) {
	startedAt := h.now()
	reading, pageCount, err := h.readWAN(ctx)
	// The uptime read that follows is not part of the WAN duration or page count.
	slog.Debug("Huawei WAN poll finished",
		"duration", h.now().Sub(startedAt), "pages", pageCount, "failed", err != nil)
	if err != nil {
		return TrafficCounters{}, err
	}
	download, upload, err := sumHuaweiWANCounters(reading.selection.Counters)
	if err != nil {
		return TrafficCounters{}, err
	}
	// Read after the WAN reading succeeds; an unknown uptime (0) never fails it.
	uptime := h.uptimeSeconds(ctx)
	return TrafficCounters{
		RecordedAt: reading.sampledAt(), DownloadBytes: download, UploadBytes: upload, UptimeSeconds: uptime,
	}, nil
}

// huaweiWANPage is one fetched WAN page.
type huaweiWANPage struct {
	path string
	body string
	// sampledAt is the midpoint of the request, the best estimate of when the
	// ONT read its counters: it is off by at most half the request duration.
	sampledAt time.Time
}

// huaweiWANReading is a WAN selection with the pages it was parsed from.
type huaweiWANReading struct {
	pages     []huaweiWANPage
	selection huaweiWANSelection
}

// sampledAt returns the sample time of the page that supplied the counted
// WAN's counters. When WANs from several pages are summed it is the latest of
// those pages, so that no part of the total was counted after the timestamp.
// Pages that supplied no counted counters are ignored.
func (r huaweiWANReading) sampledAt() time.Time {
	var latest time.Time
	for _, counter := range r.selection.Counters {
		if at := r.pages[counter.Page].sampledAt; at.After(latest) {
			latest = at
		}
	}
	return latest
}

// huaweiWANOrigin is where a counted WAN's counters were found.
type huaweiWANOrigin struct {
	source string
	path   string
}

// origins maps each counted WAN domain to where its counters were found.
func (r huaweiWANReading) origins() map[string]huaweiWANOrigin {
	origins := make(map[string]huaweiWANOrigin, len(r.selection.Counters))
	for _, counter := range r.selection.Counters {
		origins[counter.Domain] = huaweiWANOrigin{
			source: counter.Source, path: r.pages[counter.Page].path,
		}
	}
	return origins
}

// huaweiWANPlan is the reduced set of pages to read between full fetches, and
// the selection they must reproduce. It never holds service types: those are
// read again on every poll, so a WAN that becomes TR-069 is not counted.
type huaweiWANPlan struct {
	paths         []string
	origins       map[string]huaweiWANOrigin
	byServiceType bool
	fullFetchAt   time.Time
}

// newHuaweiWANPlan returns the pages that supplied the counters and service
// types of a full reading, or nil when that is every page.
func newHuaweiWANPlan(reading huaweiWANReading, fullFetchAt time.Time) *huaweiWANPlan {
	needed := make(map[string]struct{})
	for _, counter := range reading.selection.Counters {
		needed[reading.pages[counter.Page].path] = struct{}{}
	}
	for _, page := range reading.selection.ServicePages {
		needed[reading.pages[page].path] = struct{}{}
	}
	if !reading.selection.ByServiceType {
		// Keep reading the WAN list, so that service types missing from this
		// reading are noticed as soon as they appear.
		needed[huaweiWANListInfoPath] = struct{}{}
	}
	if len(needed) == len(huaweiWANPaths) {
		return nil
	}
	plan := &huaweiWANPlan{
		origins:       reading.origins(),
		byServiceType: reading.selection.ByServiceType,
		fullFetchAt:   fullFetchAt,
	}
	for _, path := range huaweiWANPaths {
		if _, ok := needed[path]; ok {
			plan.paths = append(plan.paths, path)
		}
	}
	return plan
}

// matches reports whether a reduced reading counted exactly the WANs of the
// full reading, each from the same page and record type.
func (p *huaweiWANPlan) matches(reading huaweiWANReading) bool {
	return reading.selection.ByServiceType == p.byServiceType &&
		maps.Equal(reading.origins(), p.origins)
}

func (h *HuaweiAdapter) setWANPlan(plan *huaweiWANPlan) {
	h.wanMu.Lock()
	defer h.wanMu.Unlock()
	h.wanPlan = plan
}

// readWAN returns an accepted WAN reading and the number of pages requested.
//
// It reads only the pages in the current plan when there is one. If those do
// not reproduce the planned selection, or the plan is older than
// huaweiWANFullFetchInterval, it reads every page, and only that full reading
// is judged by acceptWANSelection. A page that cannot be fetched fails the poll
// without a full fetch, which would need the same page.
func (h *HuaweiAdapter) readWAN(ctx context.Context) (huaweiWANReading, int, error) {
	h.wanMu.Lock()
	plan := h.wanPlan
	h.wanMu.Unlock()

	requested := 0
	if plan != nil && h.now().Sub(plan.fullFetchAt) < huaweiWANFullFetchInterval {
		pages, count, err := h.fetchWANPages(ctx, plan.paths)
		requested += count
		if err != nil {
			return huaweiWANReading{}, requested, err
		}
		reading, err := newHuaweiWANReading(pages)
		if err == nil && plan.matches(reading) {
			return reading, requested, h.acceptWANSelection(reading.selection)
		}
		slog.Debug("Huawei WAN pages changed; reading every WAN page", "error", err)
	}

	// Stays unset unless the full reading is accepted.
	h.setWANPlan(nil)
	fullFetchAt := h.now()
	pages, count, err := h.fetchWANPages(ctx, huaweiWANPaths)
	requested += count
	if err != nil {
		return huaweiWANReading{}, requested, err
	}
	reading, err := newHuaweiWANReading(pages)
	if err != nil {
		return huaweiWANReading{}, requested, err
	}
	if err := h.acceptWANSelection(reading.selection); err != nil {
		return huaweiWANReading{}, requested, err
	}
	h.setWANPlan(newHuaweiWANPlan(reading, fullFetchAt))
	return reading, requested, nil
}

// fetchWANPages reads the pages in order and returns them with the number of
// requests made, which includes a failed one.
func (h *HuaweiAdapter) fetchWANPages(ctx context.Context, paths []string) ([]huaweiWANPage, int, error) {
	pages := make([]huaweiWANPage, 0, len(paths))
	for _, path := range paths {
		startedAt := h.now()
		body, err := h.fetchPage(ctx, path)
		if err != nil {
			return nil, len(pages) + 1, fmt.Errorf("fetch Huawei WAN counters (%s): %w", path, err)
		}
		pages = append(pages, huaweiWANPage{
			path: path, body: body, sampledAt: startedAt.Add(h.now().Sub(startedAt) / 2),
		})
	}
	return pages, len(pages), nil
}

func newHuaweiWANReading(pages []huaweiWANPage) (huaweiWANReading, error) {
	documents := make([]string, len(pages))
	for i, page := range pages {
		documents[i] = page.body
	}
	selection, err := selectHuaweiInternetWANs(documents...)
	if err != nil {
		return huaweiWANReading{}, err
	}
	return huaweiWANReading{pages: pages, selection: selection}, nil
}

// acceptWANSelection rejects a reading that lacks a WAN counted by the last
// accepted reading, reads one from a different source record, or lost the
// service types used to select it. Each would change the summed total in a way
// the collector would book as a counter reset. Returning an error records a
// failed poll instead. On success the selection becomes the new reference.
// After huaweiWANRebaselineAfter consecutive rejections the selection is
// accepted anyway, so a permanent WAN change does not stop collection.
func (h *HuaweiAdapter) acceptWANSelection(selection huaweiWANSelection) error {
	current := make(map[string]string, len(selection.Counters))
	for _, counter := range selection.Counters {
		current[counter.Domain] = counter.Source
	}
	h.wanMu.Lock()
	defer h.wanMu.Unlock()
	err := h.compareWANSelection(selection, current)
	if err != nil && h.wanRejections+1 < huaweiWANRebaselineAfter {
		h.wanRejections++
		slog.Warn("Huawei WAN reading does not match the previous one; skipping poll",
			"error", err, "rejections", h.wanRejections)
		return err
	}
	if err != nil {
		slog.Warn("Huawei WAN selection changed persistently; accepting it as the new reference",
			"error", err, "rejections", h.wanRejections+1)
	}
	h.wanRejections = 0
	h.lastWANSources = current
	h.lastWANByServiceType = selection.ByServiceType
	return nil
}

// compareWANSelection reports how the current selection differs from the last
// accepted one. The caller must hold wanMu.
func (h *HuaweiAdapter) compareWANSelection(selection huaweiWANSelection, current map[string]string) error {
	if h.lastWANByServiceType && !selection.ByServiceType {
		return fmt.Errorf("Huawei WAN service types were not found; refusing to count every WAN")
	}
	missing := make([]string, 0)
	changed := make([]string, 0)
	for domain, source := range h.lastWANSources {
		currentSource, ok := current[domain]
		switch {
		case !ok:
			missing = append(missing, domain)
		case currentSource != source:
			changed = append(changed, domain)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("Huawei WAN counters are missing for %s", strings.Join(missing, ", "))
	}
	if len(changed) > 0 {
		sort.Strings(changed)
		return fmt.Errorf("Huawei WAN counter source changed for %s", strings.Join(changed, ", "))
	}
	return nil
}

func (h *HuaweiAdapter) ConnectedDevices(ctx context.Context) ([]Device, error) {
	if err := h.Authenticate(ctx); err != nil {
		return nil, err
	}
	devices, err := h.connectedDevices(ctx)
	if !errors.Is(err, ErrAuthenticationFailed) {
		return devices, err
	}
	if err := h.reauthenticate(ctx); err != nil {
		return nil, fmt.Errorf("renew Huawei router session: %w", err)
	}
	return h.connectedDevices(ctx)
}

func (h *HuaweiAdapter) connectedDevices(ctx context.Context) ([]Device, error) {
	page, err := h.fetchPage(ctx, huaweiLANUserDeviceInfoPath)
	if err != nil {
		return nil, fmt.Errorf("fetch Huawei connected devices: %w", err)
	}
	return parseHuaweiUserDevices(page, time.Now())
}

func parseHuaweiUserDevices(document string, recordedAt time.Time) ([]Device, error) {
	type deviceRecord struct {
		matches                                                  [][]string
		hostname, ip, mac, status, realMAC, ssid, connectionType int
	}
	recordTypes := []deviceRecord{
		{userDeviceInfoCall.FindAllStringSubmatch(document, -1), 0, 2, 3, 4, 9, 5, -1},
		{lanUserDeviceCall.FindAllStringSubmatch(document, -1), 9, 1, 2, 6, 16, 3, 7},
	}
	matchCount := len(recordTypes[0].matches) + len(recordTypes[1].matches)
	if matchCount == 0 && strings.TrimSpace(document) != "" {
		trimmed := strings.TrimSpace(document)
		if len(trimmed) <= 16 {
			return nil, fmt.Errorf("Huawei connected-device response format was not recognized (response=%q)", trimmed)
		}
		return nil, fmt.Errorf("Huawei connected-device response format was not recognized (bytes=%d, structures=%v)", len(document), relevantStructures(document))
	}
	devices := make([]Device, 0, matchCount)
	seen := make(map[string]struct{})
	argCounts := make([]int, 0, matchCount)
	macLengths := make([]int, 0, matchCount)
	for _, recordType := range recordTypes {
		for _, match := range recordType.matches {
			if len(match) != 2 {
				continue
			}
			args := splitJavaScriptArgs(match[1])
			argCounts = append(argCounts, len(args))
			if len(args) <= recordType.realMAC {
				macLengths = append(macLengths, -1)
				continue
			}
			hostname := parseHuaweiString(args[recordType.hostname])
			ipAddress := parseHuaweiString(args[recordType.ip])
			ssidName := parseHuaweiString(args[recordType.ssid])
			connectionType := "Wi-Fi"
			if recordType.connectionType >= 0 && len(args) > recordType.connectionType {
				connectionType = parseHuaweiString(args[recordType.connectionType])
			}
			macAddress := parseHuaweiString(args[recordType.realMAC])
			if _, err := net.ParseMAC(macAddress); err != nil {
				macAddress = parseHuaweiString(args[recordType.mac])
			}
			macLengths = append(macLengths, len(macAddress))
			compactMAC := strings.NewReplacer(":", "", "-", "", ".", "").Replace(macAddress)
			if len(compactMAC) == 12 {
				macAddress = strings.Join([]string{compactMAC[0:2], compactMAC[2:4], compactMAC[4:6], compactMAC[6:8], compactMAC[8:10], compactMAC[10:12]}, ":")
			}
			parsedMAC, err := net.ParseMAC(macAddress)
			if err != nil || len(parsedMAC) != 6 {
				continue
			}
			macAddress = strings.ToLower(parsedMAC.String())
			if _, exists := seen[macAddress]; exists {
				continue
			}
			seen[macAddress] = struct{}{}
			if net.ParseIP(ipAddress) == nil {
				ipAddress = ""
			}
			status := strings.ToLower(parseHuaweiString(args[recordType.status]))
			online := status == "1" || status == "online" || status == "connected" || status == "up"
			devices = append(devices, Device{MACAddress: macAddress, IPAddress: ipAddress, Hostname: hostname, SSIDName: ssidName, ConnectionType: connectionType, Online: online, LastSeen: recordedAt})
		}
	}
	if matchCount > 0 && len(devices) == 0 {
		return nil, fmt.Errorf("Huawei connected-device records were invalid (matches=%d, argumentCounts=%v, macLengths=%v)", matchCount, argCounts, macLengths)
	}
	return devices, nil
}

func parseHuaweiString(value string) string {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	return javascriptHexEscape.ReplaceAllStringFunc(value, func(escape string) string {
		decoded, err := strconv.ParseUint(escape[2:], 16, 8)
		if err != nil {
			return escape
		}
		return string(rune(decoded))
	})
}

func (h *HuaweiAdapter) DeviceCounters(context.Context) ([]DeviceTrafficCounters, error) {
	return nil, ErrCapabilityUnsupported
}
