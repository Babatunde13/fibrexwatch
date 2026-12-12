package router

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Wi-Fi MAC-filter blocking is the only Huawei adapter feature that writes to
// the ONT. The read-only policy (plan §3) requires it to be disabled unless
// ROUTER_WRITES_ENABLED is set, and to check the current configuration before
// writing: on an allow-list (whitelist) filter, adding an entry can disconnect
// every other Wi-Fi client, so writes only proceed in blacklist mode.

const huaweiWLANMACFilterPagePath = "/html/bbsp/wlanmacfilter/wlanmacfilter.asp"
const huaweiWLANMACFilterSetPath = "/html/bbsp/wlanmacfilter/set.cgi?x=InternetGatewayDevice.X_HW_Security.WLANMacFilter.1&RequestFile=html/bbsp/wlanmacfilter/wlanmacfilter.asp"

var huaweiTokenInput = regexp.MustCompile(`(?i)name\s*=\s*["']x\.X_HW_Token["'][^>]*value\s*=\s*["']([^"']+)["']`)
var huaweiTokenInputReversed = regexp.MustCompile(`(?i)value\s*=\s*["']([^"']+)["'][^>]*name\s*=\s*["']x\.X_HW_Token["']`)
var huaweiTokenVariable = regexp.MustCompile(`(?i)(?:var\s+)?(?:token|hwonttoken)\s*=\s*["']([^"']+)["']`)

// The page renders the filter policy and the global enable flag into
// JavaScript, e.g. `var FilterMode = '0';` from
// InternetGatewayDevice.X_HW_Security.X_HW_WlanMacFilterPolicy (0 = blacklist,
// 1 = whitelist) and `var enableFilter = '1';` from X_HW_WlanMacFilterRight.
// Firmware variants name the variables differently, so several names are
// accepted; any conflicting or unrecognised value makes the result unknown.
var huaweiMACFilterModeAssignment = regexp.MustCompile(
	`(?i)\b(?:X_HW_)?(?:WlanMacFilterPolicy|MacFilterPolicy|MacFilterMode|FilterMode|FilterPolicy)` +
		`\s*[:=]\s*["']?([A-Za-z0-9_]*)["']?\s*[;,})\r\n]`)

// huaweiMACFilterWrittenEntry matches the quoted domain of the instance that
// huaweiWLANMACFilterSetPath writes, plus the rest of its record's arguments.
var huaweiMACFilterWrittenEntry = regexp.MustCompile(
	`(?i)["']InternetGatewayDevice\.X_HW_Security\.WLANMacFilter\.1\.?["']([^)]*)`)
var huaweiMACAddressText = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:[:-][0-9a-f]{2}){5}\b`)

var huaweiMACFilterEnableAssignment = regexp.MustCompile(
	`(?i)\b(?:X_HW_)?(?:WlanMacFilterRight|MacFilterEnable|MacFilterRight|enableFilter|FilterEnable)` +
		`\s*[:=]\s*["']?([A-Za-z0-9_]*)["']?\s*[;,})\r\n]`)

// ErrMACFilterNotBlacklist is returned when the ONT's WLAN MAC filter is in
// allow-list mode or its mode cannot be read, so a block entry is not written.
var ErrMACFilterNotBlacklist = errors.New("Huawei WLAN MAC filter is not confirmed to be in blacklist mode")

// ErrMACFilterEntryInUse is returned when the filter entry that set.cgi writes
// (WLANMacFilter.1) already holds another MAC address, or one that cannot be
// read. set.cgi on an instance path modifies that instance rather than adding
// one, so writing would silently replace (unblock) the existing entry.
var ErrMACFilterEntryInUse = errors.New("Huawei WLAN MAC filter entry 1 is already in use")

// ErrMACFilterDisabled is returned when the ONT reports MAC filtering as off,
// so a blacklist entry would have no effect.
var ErrMACFilterDisabled = errors.New("Huawei WLAN MAC filtering is disabled on the router")

type macFilterMode string

const (
	macFilterModeUnknown   macFilterMode = "unknown"
	macFilterModeBlacklist macFilterMode = "blacklist"
	macFilterModeWhitelist macFilterMode = "whitelist"
)

// huaweiMACFilterState is the filter configuration read from the MAC-filter page.
type huaweiMACFilterState struct {
	Mode macFilterMode
	// Enabled is nil when the page does not expose the global enable flag.
	Enabled *bool
}

// HuaweiAdapterOption configures optional HuaweiAdapter behaviour.
type HuaweiAdapterOption func(*HuaweiAdapter)

// WithRouterWrites allows features that change ONT configuration, currently
// only Wi-Fi MAC-filter blocking. Writes are disabled by default.
func WithRouterWrites(enabled bool) HuaweiAdapterOption {
	return func(h *HuaweiAdapter) {
		h.writesEnabled = enabled
	}
}

// BlockDevice adds the device's MAC address to the ONT's WLAN MAC filter.
//
// It returns an error wrapping ErrCapabilityUnsupported, without contacting the
// router, when writes are disabled. It returns ErrMACFilterNotBlacklist,
// ErrMACFilterDisabled or ErrMACFilterEntryInUse, without writing, when the
// filter configuration makes the write unsafe or ineffective. It returns an
// error after writing when the re-read page does not show the entry.
func (h *HuaweiAdapter) BlockDevice(ctx context.Context, device DeviceBlockRequest) error {
	if !h.writesEnabled {
		return fmt.Errorf("device blocking requires ROUTER_WRITES_ENABLED=true: %w", ErrCapabilityUnsupported)
	}
	if _, err := net.ParseMAC(device.MACAddress); err != nil {
		return fmt.Errorf("invalid device MAC address: %w", err)
	}
	if strings.TrimSpace(device.SSIDName) == "" {
		return fmt.Errorf("SSID name is required")
	}
	if err := h.Authenticate(ctx); err != nil {
		return err
	}
	err := h.blockDevice(ctx, device)
	if !errors.Is(err, ErrAuthenticationFailed) {
		return err
	}
	if err := h.reauthenticate(ctx); err != nil {
		return fmt.Errorf("renew Huawei router session: %w", err)
	}
	return h.blockDevice(ctx, device)
}

func (h *HuaweiAdapter) blockDevice(ctx context.Context, device DeviceBlockRequest) error {
	page, err := h.fetchPage(ctx, huaweiWLANMACFilterPagePath)
	if err != nil {
		return fmt.Errorf("fetch Huawei WLAN MAC filter page: %w", err)
	}
	if err := checkHuaweiMACFilterWritable(parseHuaweiMACFilterState(page)); err != nil {
		return err
	}
	if err := checkHuaweiMACFilterEntryFree(page, device.MACAddress); err != nil {
		return err
	}
	token, err := parseHuaweiPageToken(page)
	if err != nil {
		token, err = h.fetchLoginToken(ctx)
		if err != nil {
			return fmt.Errorf("fetch Huawei device-control token: %w", err)
		}
	}
	form := url.Values{
		"x.SourceMACAddress": {device.MACAddress},
		"x.SSIDName":         {device.SSIDName},
		"x.DeviceName":       {device.DeviceName},
		"x.Enable":           {"1"},
		"x.X_HW_Token":       {token},
	}
	if _, err := h.requestPageBodyWithReferer(ctx, http.MethodPost, huaweiWLANMACFilterSetPath, form.Encode(), huaweiWLANMACFilterPagePath); err != nil {
		return fmt.Errorf("submit Huawei WLAN MAC filter: %w", err)
	}
	// set.cgi answers 200 even when the ONT rejects the change, so confirm the
	// entry before the device is recorded as blocked.
	page, err = h.fetchPage(ctx, huaweiWLANMACFilterPagePath)
	if err != nil {
		return fmt.Errorf("confirm Huawei WLAN MAC filter entry: %w", err)
	}
	if macs := huaweiMACFilterEntryMACs(page); len(macs) != 1 || !sameMAC(macs[0], device.MACAddress) {
		return fmt.Errorf("Huawei WLAN MAC filter entry 1 does not hold %s after the write", device.MACAddress)
	}
	return nil
}

// checkHuaweiMACFilterEntryFree refuses the write when entry 1, which set.cgi
// overwrites, exists and holds anything but mac. A missing entry is allowed:
// the write then creates it, which the caller confirms by re-reading the page.
func checkHuaweiMACFilterEntryFree(page, mac string) error {
	if !huaweiMACFilterWrittenEntry.MatchString(page) {
		return nil
	}
	macs := huaweiMACFilterEntryMACs(page)
	if len(macs) == 1 && sameMAC(macs[0], mac) {
		return nil
	}
	return fmt.Errorf("%w: writing would replace it; remove it in the router UI first", ErrMACFilterEntryInUse)
}

// huaweiMACFilterEntryMACs returns the distinct MAC addresses found in the
// records for entry 1 on the MAC-filter page.
func huaweiMACFilterEntryMACs(page string) []string {
	seen := map[string]bool{}
	macs := make([]string, 0, 1)
	for _, entry := range huaweiMACFilterWrittenEntry.FindAllStringSubmatch(page, -1) {
		for _, text := range huaweiMACAddressText.FindAllString(entry[1], -1) {
			parsed, err := net.ParseMAC(text)
			if err != nil || seen[parsed.String()] {
				continue
			}
			seen[parsed.String()] = true
			macs = append(macs, parsed.String())
		}
	}
	return macs
}

func sameMAC(a, b string) bool {
	parsedA, errA := net.ParseMAC(a)
	parsedB, errB := net.ParseMAC(b)
	return errA == nil && errB == nil && parsedA.String() == parsedB.String()
}

// checkHuaweiMACFilterWritable refuses a block unless the filter is known to be
// a blacklist that is not explicitly disabled.
func checkHuaweiMACFilterWritable(state huaweiMACFilterState) error {
	switch state.Mode {
	case macFilterModeBlacklist:
	case macFilterModeWhitelist:
		return fmt.Errorf("%w: the router uses an allow-list (whitelist); adding an entry could disconnect other Wi-Fi clients", ErrMACFilterNotBlacklist)
	default:
		return fmt.Errorf("%w: the filter mode could not be read from the router page", ErrMACFilterNotBlacklist)
	}
	if state.Enabled != nil && !*state.Enabled {
		return fmt.Errorf("%w: enable blacklist MAC filtering in the router UI first", ErrMACFilterDisabled)
	}
	return nil
}

// parseHuaweiMACFilterState reads the WLAN MAC-filter mode and enable flag from
// the MAC-filter page. Missing, unrecognised or conflicting mode values yield
// macFilterModeUnknown; the same rules leave Enabled nil.
func parseHuaweiMACFilterState(page string) huaweiMACFilterState {
	state := huaweiMACFilterState{Mode: macFilterModeUnknown}
	modes := map[macFilterMode]bool{}
	for _, match := range huaweiMACFilterModeAssignment.FindAllStringSubmatch(page, -1) {
		modes[parseMACFilterModeValue(match[1])] = true
	}
	if len(modes) == 1 {
		for mode := range modes {
			state.Mode = mode
		}
	}
	enabled := map[string]bool{}
	for _, match := range huaweiMACFilterEnableAssignment.FindAllStringSubmatch(page, -1) {
		enabled[strings.ToLower(match[1])] = true
	}
	if len(enabled) == 1 {
		for value := range enabled {
			switch value {
			case "1", "true", "on", "enable", "enabled":
				on := true
				state.Enabled = &on
			case "0", "false", "off", "disable", "disabled":
				off := false
				state.Enabled = &off
			}
		}
	}
	return state
}

func parseMACFilterModeValue(value string) macFilterMode {
	switch strings.ToLower(value) {
	case "0", "black", "blacklist", "deny", "denylist", "blocklist":
		return macFilterModeBlacklist
	case "1", "white", "whitelist", "allow", "allowlist":
		return macFilterModeWhitelist
	default:
		return macFilterModeUnknown
	}
}

func parseHuaweiPageToken(page string) (string, error) {
	for _, pattern := range []*regexp.Regexp{huaweiTokenInput, huaweiTokenInputReversed, huaweiTokenVariable} {
		match := pattern.FindStringSubmatch(page)
		if len(match) != 2 {
			continue
		}
		token := strings.TrimSpace(match[1])
		if token != "" && !strings.ContainsAny(token, "<>") {
			return token, nil
		}
	}
	return "", fmt.Errorf("write token was not found on MAC-filter page")
}
