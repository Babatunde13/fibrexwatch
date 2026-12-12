package config

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"

	"github.com/local/mtn-fibrex/api/internal/networkquality"
)

type Config struct {
	APIAddress              string
	DatabaseURL             string
	RedisURL                string
	RouterAddress           string
	RouterAdapter           string
	RouterInsecureTLS       bool
	RouterUsername          string
	RouterPassword          string
	RouterDiscovery         bool
	RouterWritesEnabled     bool // allow ONT config changes (MAC-filter blocking); off by default
	RouterSSIDName          string
	Router24GHzSSIDs        []string
	Router5GHzSSIDs         []string
	AllowedOrigins          string
	CollectionInterval      time.Duration
	NetworkQualityInterval  time.Duration
	NetworkQualityTargets   []string // host:port TCP targets used to judge internet access
	NetworkQualityDNSServer string   // host:port resolver queried directly by the DNS check
	RawRetentionDays        int
	ReportRetentionDays     int
	Timezone                *time.Location
	AuthSessionTTL          time.Duration
	AuthCookieSecure        bool
	TrustedProxies          []netip.Prefix // peers, besides loopback, whose X-Forwarded-For is believed
	AlertWebhookURL         string         // optional; may carry a secret, so it must never be logged
}

func Load() (Config, error) {
	if err := loadDotEnv(); err != nil {
		return Config{}, err
	}
	interval, err := time.ParseDuration(envOrDefault("COLLECTION_INTERVAL", "60s"))
	if err != nil || interval < 5*time.Second {
		return Config{}, fmt.Errorf("COLLECTION_INTERVAL must be a duration of at least 5s")
	}
	qualityInterval, err := time.ParseDuration(envOrDefault("NETWORK_QUALITY_INTERVAL", "5m"))
	if err != nil || qualityInterval < time.Minute {
		return Config{}, fmt.Errorf("NETWORK_QUALITY_INTERVAL must be a duration of at least 1m")
	}
	qualityTargets := envSliceOrDefault("NETWORK_QUALITY_TARGETS", strings.Join(networkquality.DefaultInternetTargets, ","), ",")
	if len(qualityTargets) > networkquality.MaxInternetTargets {
		return Config{}, fmt.Errorf("NETWORK_QUALITY_TARGETS must list at most %d targets", networkquality.MaxInternetTargets)
	}
	for _, target := range qualityTargets {
		if !validHostPort(target) {
			return Config{}, fmt.Errorf("NETWORK_QUALITY_TARGETS must be a comma-separated list of host:port values")
		}
	}
	qualityDNSServer := strings.TrimSpace(envOrDefault("NETWORK_QUALITY_DNS_SERVER", networkquality.DefaultDNSServer))
	if !validHostPort(qualityDNSServer) {
		return Config{}, fmt.Errorf("NETWORK_QUALITY_DNS_SERVER must be a host:port value")
	}

	timezone, err := time.LoadLocation(envOrDefault("APP_TIMEZONE", "Africa/Lagos"))
	if err != nil {
		return Config{}, fmt.Errorf("load APP_TIMEZONE: %w", err)
	}

	allowedOriginSlice := envSliceOrDefault("ALLOWED_ORIGINS", "http://localhost:5173", ",")
	allowedOrigins := strings.Join(allowedOriginSlice, ", ")
	insecureTLS, err := strconv.ParseBool(envOrDefault("ROUTER_INSECURE_TLS", "false"))
	if err != nil {
		return Config{}, fmt.Errorf("ROUTER_INSECURE_TLS must be true or false")
	}

	discovery, err := strconv.ParseBool(envOrDefault("ROUTER_DISCOVERY", "false"))
	if err != nil {
		return Config{}, fmt.Errorf("ROUTER_DISCOVERY must be true or false")
	}

	writesEnabled, err := strconv.ParseBool(envOrDefault("ROUTER_WRITES_ENABLED", "false"))
	if err != nil {
		return Config{}, fmt.Errorf("ROUTER_WRITES_ENABLED must be true or false")
	}

	username, password := os.Getenv("ROUTER_USERNAME"), os.Getenv("ROUTER_PASSWORD")
	if (username == "") != (password == "") {
		return Config{}, fmt.Errorf("ROUTER_USERNAME and ROUTER_PASSWORD must be set together")
	}

	retentionDays, err := strconv.Atoi(envOrDefault("RAW_RETENTION_DAYS", "90"))
	if err != nil || retentionDays < 1 {
		return Config{}, fmt.Errorf("RAW_RETENTION_DAYS must be a positive integer")
	}

	reportRetentionDays, err := strconv.Atoi(envOrDefault("REPORT_RETENTION_DAYS", "365"))
	if err != nil || reportRetentionDays < 1 {
		return Config{}, fmt.Errorf("REPORT_RETENTION_DAYS must be a positive integer")
	}

	sessionTTL, err := time.ParseDuration(envOrDefault("AUTH_SESSION_TTL", "24h"))
	if err != nil || sessionTTL < time.Minute {
		return Config{}, fmt.Errorf("AUTH_SESSION_TTL must be a duration of at least 1m")
	}

	cookieSecure, err := strconv.ParseBool(envOrDefault("AUTH_COOKIE_SECURE", "false"))
	if err != nil {
		return Config{}, fmt.Errorf("AUTH_COOKIE_SECURE must be true or false")
	}

	trustedProxies, err := parseTrustedProxies(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		return Config{}, err
	}

	alertWebhookURL := os.Getenv("ALERT_WEBHOOK_URL")
	if alertWebhookURL != "" && !validWebhookURL(alertWebhookURL) {
		// The value is left out of the error because webhook URLs usually contain a secret.
		return Config{}, fmt.Errorf("ALERT_WEBHOOK_URL must be an absolute http or https URL")
	}

	return Config{
		APIAddress:              envOrDefault("API_ADDRESS", "127.0.0.1:8080"),
		DatabaseURL:             envOrDefault("DATABASE_URL", "postgres://fibrex:fibrex@localhost:5433/fibrex?sslmode=disable"),
		RedisURL:                envOrDefault("REDIS_URL", "redis://localhost:6379/0"),
		RouterAddress:           os.Getenv("ROUTER_ADDRESS"),
		RouterAdapter:           envOrDefault("ROUTER_ADAPTER", "none"),
		RouterInsecureTLS:       insecureTLS,
		RouterUsername:          username,
		RouterPassword:          password,
		RouterDiscovery:         discovery,
		RouterWritesEnabled:     writesEnabled,
		RouterSSIDName:          envOrDefault("ROUTER_SSID_NAME", "SSID-1"),
		Router24GHzSSIDs:        envSliceOrDefault("ROUTER_24GHZ_SSIDS", "SSID-1,SSID1", ","),
		Router5GHzSSIDs:         envSliceOrDefault("ROUTER_5GHZ_SSIDS", "SSID-5,SSID5", ","),
		CollectionInterval:      interval,
		NetworkQualityInterval:  qualityInterval,
		NetworkQualityTargets:   qualityTargets,
		NetworkQualityDNSServer: qualityDNSServer,
		RawRetentionDays:        retentionDays,
		ReportRetentionDays:     reportRetentionDays,
		Timezone:                timezone,
		AllowedOrigins:          allowedOrigins,
		AuthSessionTTL:          sessionTTL,
		AuthCookieSecure:        cookieSecure,
		TrustedProxies:          trustedProxies,
		AlertWebhookURL:         alertWebhookURL,
	}, nil
}

func (c Config) ConnectionBand(ssidName, connectionType string) string {
	if strings.Contains(strings.ToLower(connectionType), "eth") {
		return "Ethernet"
	}
	for _, ssid := range c.Router24GHzSSIDs {
		if strings.EqualFold(ssid, ssidName) {
			return "2.4 GHz"
		}
	}
	for _, ssid := range c.Router5GHzSSIDs {
		if strings.EqualFold(ssid, ssidName) {
			return "5 GHz"
		}
	}
	return "Unknown"
}

func (c Config) FilterSSIDName(ssidName string) string {
	for _, group := range [][]string{c.Router24GHzSSIDs, c.Router5GHzSSIDs} {
		for _, candidate := range group {
			if strings.EqualFold(candidate, ssidName) && len(group) > 0 {
				return group[0]
			}
		}
	}
	if strings.TrimSpace(ssidName) != "" {
		return ssidName
	}
	return c.RouterSSIDName
}

func loadDotEnv() error {
	for _, filename := range []string{".env", "../.env"} {
		if err := godotenv.Load(filename); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("load %s: %w", filename, err)
		}
	}
	return nil
}

func validHostPort(value string) bool {
	host, port, err := net.SplitHostPort(value)
	if err != nil || host == "" {
		return false
	}
	number, err := strconv.ParseUint(port, 10, 16)
	return err == nil && number > 0
}

// parseTrustedProxies parses a comma-separated list of IP addresses and CIDRs. SECURITY: anything
// listed here can choose the client address used for login throttling, so ambiguous values are
// rejected at startup instead of being widened or ignored. An empty value trusts only loopback.
func parseTrustedProxies(value string) ([]netip.Prefix, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	var proxies []netip.Prefix
	for _, entry := range strings.Split(value, ",") {
		entry = strings.TrimSpace(entry)
		if address, err := netip.ParseAddr(entry); err == nil && address.Zone() == "" {
			address = address.Unmap()
			proxies = append(proxies, netip.PrefixFrom(address, address.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(entry)
		if err != nil || prefix.Addr().Is4In6() {
			return nil, fmt.Errorf("TRUSTED_PROXIES entry %q must be an IP address or CIDR", entry)
		}
		if prefix.Bits() == 0 {
			return nil, fmt.Errorf("TRUSTED_PROXIES entry %q would trust every client", entry)
		}
		if prefix != prefix.Masked() {
			return nil, fmt.Errorf("TRUSTED_PROXIES entry %q has host bits set; use %s or a single address", entry, prefix.Masked())
		}
		proxies = append(proxies, prefix)
	}
	return proxies, nil
}

func validWebhookURL(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Hostname() != ""
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envSliceOrDefault(key, fallback, separator string) []string {
	value := os.Getenv(key)
	list := []string{}
	if value != "" {
		list = strings.Split(value, separator)
	} else {
		list = strings.Split(fallback, separator)
	}
	for i, v := range list {
		list[i] = strings.TrimSpace(v)
	}
	return list
}
