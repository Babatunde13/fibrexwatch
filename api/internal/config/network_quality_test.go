package config

import "testing"

func TestValidHostPort(t *testing.T) {
	tests := map[string]bool{
		"1.1.1.1:443":        true,
		"resolver.test:53":   true,
		"[2001:db8::1]:443":  true,
		"":                   false,
		"1.1.1.1":            false,
		":443":               false,
		"1.1.1.1:":           false,
		"1.1.1.1:0":          false,
		"1.1.1.1:65536":      false,
		"https://safe.test/": false,
	}
	for value, want := range tests {
		if got := validHostPort(value); got != want {
			t.Errorf("validHostPort(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestValidWebhookURL(t *testing.T) {
	tests := map[string]bool{
		"https://hooks.test/path?token=example": true,
		"http://localhost:9000/alerts":          true,
		"hooks.test/path":                       false,
		"ftp://hooks.test/path":                 false,
		"https://":                              false,
		"https://:443/path":                     false,
	}
	for value, want := range tests {
		if got := validWebhookURL(value); got != want {
			t.Errorf("validWebhookURL(%q) = %v, want %v", value, got, want)
		}
	}
}
