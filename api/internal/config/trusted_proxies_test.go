package config

import (
	"net/netip"
	"slices"
	"testing"
)

func TestParseTrustedProxies(t *testing.T) {
	tests := map[string][]string{
		"":                                nil,
		"  ":                              nil,
		"192.0.2.10":                      {"192.0.2.10/32"},
		"192.0.2.0/24, 2001:db8::1":       {"192.0.2.0/24", "2001:db8::1/128"},
		"::ffff:192.0.2.10,2001:db8::/32": {"192.0.2.10/32", "2001:db8::/32"},
	}
	for value, want := range tests {
		got, err := parseTrustedProxies(value)
		if err != nil {
			t.Errorf("parseTrustedProxies(%q): %v", value, err)
			continue
		}
		var prefixes []netip.Prefix
		for _, prefix := range want {
			prefixes = append(prefixes, netip.MustParsePrefix(prefix))
		}
		if !slices.Equal(got, prefixes) {
			t.Errorf("parseTrustedProxies(%q) = %v, want %v", value, got, prefixes)
		}
	}
}

func TestParseTrustedProxiesRejectsUnsafeValues(t *testing.T) {
	for _, value := range []string{
		"nginx",             // names are not resolved
		"192.0.2.10:80",     // port
		"192.0.2.0/33",      // invalid length
		"192.0.2.10/24",     // host bits set: one host or the whole subnet?
		"192.0.2.10,",       // empty entry
		"0.0.0.0/0",         // trusts everyone
		"::/0",              // trusts everyone
		"::ffff:0.0.0.0/96", // all of IPv4 in disguise
		"fe80::1%eth0",      // zone
	} {
		if got, err := parseTrustedProxies(value); err == nil {
			t.Errorf("parseTrustedProxies(%q) = %v, want an error", value, got)
		}
	}
}

func TestLoadValidatesTrustedProxies(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "not-an-address")
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted an invalid TRUSTED_PROXIES")
	}
	t.Setenv("TRUSTED_PROXIES", "192.0.2.10")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := []netip.Prefix{netip.MustParsePrefix("192.0.2.10/32")}; !slices.Equal(cfg.TrustedProxies, want) {
		t.Fatalf("TrustedProxies = %v, want %v", cfg.TrustedProxies, want)
	}
}
