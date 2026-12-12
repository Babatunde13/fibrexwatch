package router

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// huaweiDeviceInfoPath is the read-only ONT device-information page. On
// HG8145-family firmware it carries the system uptime next to the serial
// number and software version.
const huaweiDeviceInfoPath = "/html/ssmp/deviceinfo/deviceinfo.asp"

// huaweiUptimeRetryAfter is how long the adapter stops asking for the uptime
// after a failed or unparseable read. It keeps a firmware without the page (or
// with an unknown format) from costing an extra request on every poll.
const huaweiUptimeRetryAfter = 15 * time.Minute

// huaweiMaxUptimeSeconds rejects absurd values (about 50 years) so a misread
// field such as a timestamp is not taken as an uptime.
const huaweiMaxUptimeSeconds uint64 = 50 * 365 * 24 * 3600

// huaweiUptimeAssignment matches a JavaScript variable or object property whose
// name mentions the uptime, with a quoted or bare numeric value, e.g.
// `var SysUpTime = '86400';`, `UpTime: "1 day 2 hours"` or `uptime=3600`.
var huaweiUptimeAssignment = regexp.MustCompile(
	`(?i)["']?\b([A-Za-z_][A-Za-z0-9_]*)["']?\s*[:=]\s*(?:"([^"\r\n]*)"|'([^'\r\n]*)'|(\d+))`,
)

// huaweiUptimeTableCell matches an HTML table row labelled with the uptime, e.g.
// `<td>System Uptime:</td><td>2 days 03:04:05</td>`.
var huaweiUptimeTableCell = regexp.MustCompile(
	`(?is)>\s*(?:system\s+)?(?:up\s*time|run(?:ning)?\s*time)\s*:?\s*</t[dh]>\s*<td[^>]*>\s*([^<]+)`,
)

var huaweiUptimeName = regexp.MustCompile(`(?i)up_?time|^sys(?:tem)?_?run(?:ning)?_?time$`)

// huaweiConnectionUptimeName excludes connection-level durations (WAN, PPPoE,
// optical link), which reset without an ONT reboot.
var huaweiConnectionUptimeName = regexp.MustCompile(`(?i)wan|ppp|link|online|conn|session|wlan|wifi|setup|backup|^pon`)

var huaweiUptimeUnit = regexp.MustCompile(
	`(?i)(\d{1,9})\s*(days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)\b`,
)
var huaweiUptimeClock = regexp.MustCompile(
	`(?i)^(?:(\d{1,9})\s*(?:days?|d)\s*,?\s*)?(\d{1,9}):([0-5]?\d)(?::([0-5]?\d))?$`,
)
var huaweiUptimeFiller = regexp.MustCompile(`(?i)[\s,.]+|\band\b`)

// huaweiUptimeRebootSlack is how far a decreased uptime may exceed the wall
// time elapsed since the previous read and still count as a reboot. It absorbs
// clock granularity and minute-resolution uptime formats.
const huaweiUptimeRebootSlack = 2 * time.Minute

// huaweiUptimeState backs off from the uptime page after a failed read and
// remembers the last uptime read, to sanity-check a decrease.
type huaweiUptimeState struct {
	mu         sync.Mutex
	retryAt    time.Time
	failLogged bool
	lastUptime uint64
	lastReadAt time.Time
}

// uptimeSeconds reads the ONT system uptime. It never fails: when the uptime
// cannot be read it returns 0 (unknown), so CalculateDelta falls back to its
// wrap heuristics and the WAN reading is still recorded.
//
// The page is fetched on every poll rather than cached and extrapolated:
// extrapolating (cached + elapsed) would hide a reboot until the next real
// fetch, which defeats reboot detection. It is one small read-only GET per
// poll. After a failure the page is skipped for huaweiUptimeRetryAfter, and
// the failure is logged at warn level once, then at debug level.
func (h *HuaweiAdapter) uptimeSeconds(ctx context.Context) uint64 {
	state := &h.uptime
	state.mu.Lock()
	defer state.mu.Unlock()
	now := h.now()
	if now.Before(state.retryAt) {
		return 0
	}
	seconds, err := h.fetchUptime(ctx)
	if err == nil {
		if state.failLogged {
			slog.Info("Huawei ONT uptime is readable again")
		}
		state.retryAt = time.Time{}
		state.failLogged = false
		previous, previousAt := state.lastUptime, state.lastReadAt
		state.lastUptime, state.lastReadAt = seconds, now
		if !plausibleUptime(previous, previousAt, seconds, now) {
			// A drop to a value larger than the time since the last read is not a
			// reboot of the ONT (e.g. a connection-level uptime matched by
			// mistake). Report unknown so it cannot book a false reset.
			slog.Warn("Huawei ONT uptime decreased by less than a reboot allows; ignoring it",
				"previousSeconds", previous, "currentSeconds", seconds,
				"elapsed", now.Sub(previousAt).Round(time.Second))
			return 0
		}
		return seconds
	}
	state.retryAt = now.Add(huaweiUptimeRetryAfter)
	if !state.failLogged {
		slog.Warn("Huawei ONT uptime is unavailable; reboot detection falls back to counter heuristics",
			"error", err, "retryAfter", huaweiUptimeRetryAfter)
		state.failLogged = true
	} else {
		slog.Debug("Huawei ONT uptime is still unavailable", "error", err)
	}
	return 0
}

// plausibleUptime reports whether current may follow previous. An increase or
// the first read is always plausible. A decrease is a reboot only if the new
// uptime fits in the wall time elapsed since the previous read (plus slack).
func plausibleUptime(previous uint64, previousAt time.Time, current uint64, now time.Time) bool {
	if previous == 0 || current >= previous {
		return true
	}
	elapsed := now.Sub(previousAt) + huaweiUptimeRebootSlack
	return elapsed > 0 && current <= uint64(elapsed/time.Second)
}

func (h *HuaweiAdapter) fetchUptime(ctx context.Context) (uint64, error) {
	page, err := h.fetchPage(ctx, huaweiDeviceInfoPath)
	if err != nil {
		return 0, fmt.Errorf("fetch Huawei device information: %w", err)
	}
	seconds, ok := parseHuaweiUptime(page)
	if !ok {
		return 0, fmt.Errorf("Huawei device information page has no recognizable uptime")
	}
	return seconds, nil
}

// parseHuaweiUptime extracts the system uptime in seconds from a device
// information page. It accepts a JavaScript assignment or property whose name
// contains "uptime" (or is SysRunTime-like), or an HTML row labelled "Uptime",
// with a value in seconds or a duration such as "1 day 2 hours 3 min 4 s",
// "1d 2h 3m 4s" or "2 days, 03:04:05". Connection-level uptimes (WAN, PPP,
// link) are ignored. It returns false when no positive uptime is found.
func parseHuaweiUptime(document string) (uint64, bool) {
	for _, match := range huaweiUptimeAssignment.FindAllStringSubmatch(document, -1) {
		name := match[1]
		if !huaweiUptimeName.MatchString(name) || huaweiConnectionUptimeName.MatchString(name) {
			continue
		}
		if seconds, ok := parseHuaweiUptimeValue(match[2] + match[3] + match[4]); ok {
			return seconds, true
		}
	}
	for _, match := range huaweiUptimeTableCell.FindAllStringSubmatch(document, -1) {
		if seconds, ok := parseHuaweiUptimeValue(match[1]); ok {
			return seconds, true
		}
	}
	return 0, false
}

// parseHuaweiUptimeValue converts one uptime value to seconds. It returns false
// for anything it does not fully understand, and for zero.
func parseHuaweiUptimeValue(raw string) (uint64, bool) {
	value := strings.TrimSpace(parseHuaweiString(raw))
	if value == "" {
		return 0, false
	}
	var seconds uint64
	if isDigits(value) {
		parsed, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return 0, false
		}
		seconds = parsed
	} else if match := huaweiUptimeClock.FindStringSubmatch(value); match != nil {
		seconds = atoiOrZero(match[1])*86400 + atoiOrZero(match[2])*3600 +
			atoiOrZero(match[3])*60 + atoiOrZero(match[4])
	} else {
		matches := huaweiUptimeUnit.FindAllStringSubmatch(value, -1)
		if len(matches) == 0 {
			return 0, false
		}
		// Every character must belong to a "<number> <unit>" pair or a
		// separator, so text such as "Uptime: 3 h (approx)" is rejected.
		if huaweiUptimeFiller.ReplaceAllString(huaweiUptimeUnit.ReplaceAllString(value, ""), "") != "" {
			return 0, false
		}
		for _, unit := range matches {
			seconds += atoiOrZero(unit[1]) * huaweiUnitSeconds(unit[2])
		}
	}
	if seconds == 0 || seconds > huaweiMaxUptimeSeconds {
		return 0, false
	}
	return seconds, true
}

func huaweiUnitSeconds(unit string) uint64 {
	switch strings.ToLower(unit)[0] {
	case 'd':
		return 86400
	case 'h':
		return 3600
	case 'm':
		return 60
	default:
		return 1
	}
}

func isDigits(value string) bool {
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return value != ""
}

// atoiOrZero parses a regexp-validated decimal of at most nine digits; an empty
// optional group is zero.
func atoiOrZero(value string) uint64 {
	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0
	}
	return parsed
}
