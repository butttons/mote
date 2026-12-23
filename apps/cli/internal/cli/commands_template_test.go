package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTemplateAndPoolCLICommands(t *testing.T) {
	var lastMethod, lastPath string
	var lastBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastPath = r.URL.Path
		lastBody = nil
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/templates":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":           "tmpl-1",
					"name":         "iPhone 17 Pro",
					"platform":     "ios",
					"runtime":      "iOS 26.4",
					"hasGolden":    true,
					"goldenName":   "mote-template-iPhone 17 Pro-iOS 26.4",
					"goldenUdid":   "ABCD-1234",
					"warmCount":    1,
					"bootingCount": 0,
				},
			})
		case "/api/templates/promote":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":           true,
				"templateId":   "tmpl-1",
				"device":       "iPhone 17 Pro",
				"runtime":      "iOS 26.4",
				"goldenName":   "mote-template-iPhone 17 Pro-iOS 26.4",
				"goldenUdid":   "ABCD-1234",
				"recycledPool": 1,
			})
		case "/api/templates/reset":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":           true,
				"templateId":   "tmpl-1",
				"device":       "iPhone 17 Pro",
				"runtime":      "iOS 26.4",
				"goldenName":   "mote-template-iPhone 17 Pro-iOS 26.4",
				"deleted":      true,
				"recycledPool": 1,
			})
		case "/api/warm-pool/recycle":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":           true,
				"recycledPool": 2,
			})
		}
	}))
	defer srv.Close()

	getenv := func(k string) string {
		if k == "MOTE_URL" {
			return srv.URL
		}
		if k == "MOTE_HOSTS" {
			return srv.URL
		}
		return ""
	}

	// template list
	var stdout, stderr bytes.Buffer
	code := run([]string{"template", "list"}, getenv, &stdout, &stderr)
	if code != 0 || lastMethod != "GET" || lastPath != "/api/templates" {
		t.Fatalf("template list failed: code=%d method=%s path=%s stderr=%s", code, lastMethod, lastPath, stderr.String())
	}
	if !strings.Contains(stdout.String(), "iPhone 17 Pro") || !strings.Contains(stdout.String(), "ABCD-1234") {
		t.Fatalf("unexpected template list output: %q", stdout.String())
	}

	// template promote --no-recycle
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"template", "promote", "sess_123", "--no-recycle", "--json"}, getenv, &stdout, &stderr)
	if code != 0 || lastMethod != "POST" || lastPath != "/api/templates/promote" {
		t.Fatalf("template promote failed: code=%d method=%s path=%s stderr=%s", code, lastMethod, lastPath, stderr.String())
	}
	if lastBody["sessionId"] != "sess_123" || lastBody["recyclePool"] != false {
		t.Fatalf("unexpected promote body: %#v", lastBody)
	}

	// template reset
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"template", "reset", "--device", "iPhone 17 Pro", "--runtime", "26.4"}, getenv, &stdout, &stderr)
	if code != 0 || lastMethod != "POST" || lastPath != "/api/templates/reset" {
		t.Fatalf("template reset failed: code=%d method=%s path=%s stderr=%s", code, lastMethod, lastPath, stderr.String())
	}
	if lastBody["device"] != "iPhone 17 Pro" || lastBody["runtime"] != "26.4" || lastBody["recyclePool"] != true {
		t.Fatalf("unexpected reset body: %#v", lastBody)
	}

	// pool recycle
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"pool", "recycle", "--device", "iPhone 17 Pro"}, getenv, &stdout, &stderr)
	if code != 0 || lastMethod != "POST" || lastPath != "/api/warm-pool/recycle" {
		t.Fatalf("pool recycle failed: code=%d method=%s path=%s stderr=%s", code, lastMethod, lastPath, stderr.String())
	}
	if lastBody["device"] != "iPhone 17 Pro" {
		t.Fatalf("unexpected recycle body: %#v", lastBody)
	}
}
