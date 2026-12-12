package alerts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/local/mtn-fibrex/api/internal/store"
)

func testWebhook(url string) *Webhook {
	webhook := NewWebhook(url)
	webhook.retryDelay = time.Millisecond
	return webhook
}

func TestWebhookPayload(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request = %s %s", r.Method, r.Header.Get("Content-Type"))
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	alert := store.Alert{ID: 5, Kind: KindDeviceNew, Severity: "info", Title: "New device detected", Data: json.RawMessage(`{"deviceId":7}`)}
	if err := testWebhook(server.URL).Notify(context.Background(), EventOpened, alert); err != nil {
		t.Fatal(err)
	}
	sent, _ := body["alert"].(map[string]any)
	if body["event"] != "alert.opened" || body["sentAt"] == nil || sent["id"] != float64(5) || sent["kind"] != "device_new" {
		t.Fatalf("body = %v", body)
	}
	if data, _ := sent["data"].(map[string]any); data["deviceId"] != float64(7) {
		t.Fatalf("data = %v", sent["data"])
	}
}

func TestWebhookRetriesOnce(t *testing.T) {
	for name, failures := range map[string]int32{"recovers": 1, "keeps failing": 5} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) <= failures {
					w.WriteHeader(http.StatusBadGateway)
				}
			}))
			defer server.Close()
			err := testWebhook(server.URL).Notify(context.Background(), EventResolved, store.Alert{})
			if (err != nil) != (failures > 1) {
				t.Fatalf("err = %v", err)
			}
			if calls.Load() != 2 {
				t.Fatalf("calls = %d, want 2", calls.Load())
			}
		})
	}
}

func TestWebhookTimeoutDoesNotExposeURL(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	webhook := testWebhook(server.URL + "/secret-path?token=secret-token")
	webhook.client.Timeout = 20 * time.Millisecond
	err := webhook.Notify(context.Background(), EventOpened, store.Alert{})
	if err == nil {
		t.Fatal("expected a timeout")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("error exposes the URL: %v", err)
	}
}

func TestWebhookDoesNotFollowRedirects(t *testing.T) {
	var followed atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Store(true) }))
	defer target.Close()
	server := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer server.Close()
	if err := testWebhook(server.URL).Notify(context.Background(), EventOpened, store.Alert{}); err == nil {
		t.Fatal("expected a redirect to be reported as a failure")
	}
	if followed.Load() {
		t.Fatal("alert was sent to the redirect target")
	}
}
