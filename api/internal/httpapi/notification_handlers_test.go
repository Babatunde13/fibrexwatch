package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func parseAlertReadBody(body string) (alertReadRequest, error) {
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/alerts/read", strings.NewReader(body))
	return parseAlertReadRequest(httptest.NewRecorder(), request)
}

func TestParseAlertReadRequestWatermark(t *testing.T) {
	got, err := parseAlertReadBody(`{"read":true,"readUpTo":"2026-08-15T10:00:00Z"}`)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 8, 15, 10, 0, 0, 0, time.UTC)
	if !got.Read || len(got.AlertKeys) != 0 || got.ReadUpTo == nil || !got.ReadUpTo.Equal(want) {
		t.Fatalf("unexpected request: %+v", got)
	}
}

func TestParseAlertReadRequestKeys(t *testing.T) {
	got, err := parseAlertReadBody(`{"read":false,"alertKeys":["alert:1"," alert:1 ","alert:2"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if got.Read || got.ReadUpTo != nil || strings.Join(got.AlertKeys, ",") != "alert:1,alert:2" {
		t.Fatalf("unexpected request: %+v", got)
	}
}

func TestParseAlertReadRequestRejectsInvalidBodies(t *testing.T) {
	tooMany := `{"read":true,"alertKeys":["a"` + strings.Repeat(`,"a"`, 500) + `]}`
	for name, body := range map[string]string{
		"neither keys nor watermark": `{"read":true}`,
		"watermark with read=false":  `{"read":false,"readUpTo":"2026-08-15T10:00:00Z"}`,
		"zero watermark":             `{"read":true,"readUpTo":"0001-01-01T00:00:00Z"}`,
		"malformed watermark":        `{"read":true,"readUpTo":"yesterday"}`,
		"blank key":                  `{"read":true,"alertKeys":[" "]}`,
		"long key":                   `{"read":true,"alertKeys":["` + strings.Repeat("a", 241) + `"]}`,
		"too many keys":              tooMany,
		"unknown field":              `{"read":true,"alertKeys":["a"],"extra":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseAlertReadBody(body); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}
