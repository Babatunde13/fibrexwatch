package router

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

var (
	ErrCredentialsRequired  = errors.New("Huawei router credentials are required")
	ErrAuthenticationFailed = errors.New("Huawei router authentication failed")
)

// HuaweiAdapter performs read-only discovery and counter collection against
// the ONT web interface.
type HuaweiAdapter struct {
	baseURL       string
	client        *http.Client
	username      string
	password      string
	authMu        sync.Mutex
	authenticated bool
	authErr       error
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
}

// huaweiWANRebaselineAfter is how many consecutive WAN readings may be rejected
// before the current selection is accepted as the new reference. It lets
// collection recover, after a few minutes of polls, from a WAN that the ISP
// removed or renumbered, instead of failing until the worker restarts.
const huaweiWANRebaselineAfter = 5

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
	}
	for _, opt := range opts {
		opt(adapter)
	}
	return adapter, nil
}

func (h *HuaweiAdapter) HasCredentials() bool {
	return h.username != "" && h.password != ""
}

// Authenticate establishes one router session per process. Permanent
// authentication failures are cached to avoid triggering the MTN firmware's
// login lockout. Transient failures are retried by the collector, whose
// collection schedule provides bounded backoff.
func (h *HuaweiAdapter) Authenticate(ctx context.Context) error {
	h.authMu.Lock()
	defer h.authMu.Unlock()
	if h.authenticated {
		return nil
	}
	if isPermanentAuthenticationError(h.authErr) {
		return h.authErr
	}
	h.authErr = h.authenticate(ctx)
	h.authenticated = h.authErr == nil
	return h.authErr
}

func isPermanentAuthenticationError(err error) bool {
	return errors.Is(err, ErrCredentialsRequired) || errors.Is(err, ErrAuthenticationFailed)
}

func (h *HuaweiAdapter) reauthenticate(ctx context.Context) error {
	h.authMu.Lock()
	defer h.authMu.Unlock()
	h.authenticated = false
	h.authErr = nil
	h.authErr = h.authenticate(ctx)
	h.authenticated = h.authErr == nil
	return h.authErr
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
	if response.StatusCode >= http.StatusBadRequest ||
		strings.HasSuffix(response.Request.URL.Path, "/login.asp") ||
		loginFailureFlag.Match(body) || loginTimes.Match(body) {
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
// order, and the first record seen for a domain wins. A fixed source per
// domain keeps successive readings comparable; taking the larger of two
// sources could switch between a 32-bit and a 64-bit counter between polls.
//
// Calls whose first argument is not a quoted string (function declarations or
// script code) are not data and are ignored. A record with an empty domain is
// an error. A record whose counters cannot be parsed is kept with Err set:
// skipping it would shrink the total and look like a counter reset.
func parseHuaweiWANCounterRecords(document string) ([]huaweiWANCounter, error) {
	type counterRecord struct {
		name          string
		matches       [][]string
		receivedIndex int
		sentIndex     int
	}
	recordsByType := []counterRecord{
		// WanEthStats(domain, BytesReceived, PacketsReceived, BytesSent, PacketsSent)
		{name: "WanEthStats", matches: wanEthStatsCall.FindAllStringSubmatch(document, -1), receivedIndex: 1, sentIndex: 3},
		// WaninfoStats(domain, BytesSent, BytesReceived, ...)
		{name: "WaninfoStats", matches: wanInfoStatsCall.FindAllStringSubmatch(document, -1), receivedIndex: 2, sentIndex: 1},
	}
	records := make([]huaweiWANCounter, 0)
	seen := make(map[string]struct{})
	for _, recordType := range recordsByType {
		for _, match := range recordType.matches {
			if len(match) != 2 {
				continue
			}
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
			records = append(records, parseHuaweiWANCounter(recordType.name, domain, args,
				recordType.receivedIndex, recordType.sentIndex))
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
// internet traffic. TR-069 management, VoIP and IPTV WANs are excluded.
func selectHuaweiInternetWANs(document string) (huaweiWANSelection, error) {
	records, err := parseHuaweiWANCounterRecords(document)
	if err != nil {
		return huaweiWANSelection{}, err
	}
	services := parseHuaweiWANServiceTypes(document)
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
	for _, record := range records {
		// A WAN with no known service type is excluded once others are typed,
		// because it cannot be shown to carry internet traffic.
		if _, internet := services[record.Domain]["INTERNET"]; internet {
			selected = append(selected, record)
		}
	}
	if len(selected) == 0 {
		return huaweiWANSelection{}, fmt.Errorf("Huawei WAN list has no INTERNET connection with counters")
	}
	if err := huaweiWANCountersError(selected); err != nil {
		return huaweiWANSelection{}, err
	}
	return huaweiWANSelection{Counters: selected, ByServiceType: true}, nil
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

func (h *HuaweiAdapter) connectionCounters(ctx context.Context) (TrafficCounters, error) {
	page, err := h.fetchPage(ctx, huaweiWANInfoPath)
	if err != nil {
		return TrafficCounters{}, fmt.Errorf("fetch Huawei WAN counters: %w", err)
	}
	wanList, err := h.fetchPage(ctx, huaweiWANListInfoPath)
	if err != nil {
		return TrafficCounters{}, fmt.Errorf("fetch Huawei WAN counter data: %w", err)
	}
	documents := []string{page, wanList}
	for _, statsPath := range huaweiWANStatsPaths {
		statsPage, fetchErr := h.fetchPage(ctx, statsPath)
		if fetchErr != nil {
			return TrafficCounters{}, fmt.Errorf("fetch Huawei WAN statistics (%s): %w", statsPath, fetchErr)
		}
		documents = append(documents, statsPage)
	}
	selection, err := selectHuaweiInternetWANs(strings.Join(documents, "\n"))
	if err != nil {
		return TrafficCounters{}, err
	}
	if err := h.acceptWANSelection(selection); err != nil {
		return TrafficCounters{}, err
	}
	download, upload, err := sumHuaweiWANCounters(selection.Counters)
	if err != nil {
		return TrafficCounters{}, err
	}
	return TrafficCounters{RecordedAt: time.Now(), DownloadBytes: download, UploadBytes: upload}, nil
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
