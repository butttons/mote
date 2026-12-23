package daemon

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestWebInspectorStreamRingBuffer(t *testing.T) {
	st := newWebInspectorStream()
	for i := 1; i <= 250; i++ {
		st.recordConsole(WebConsoleEntry{
			TS:    int64(i),
			Level: "log",
			Text:  fmt.Sprintf("msg-%d", i),
		})
		st.recordNetworkRequest(fmt.Sprintf("r%d", i), "GET", fmt.Sprintf("https://example.com/%d", i), int64(i*10))
	}

	gotConsole := st.consoleEntries(250)
	if len(gotConsole) != webInspectorBufferCap {
		t.Fatalf("expected %d console entries, got %d", webInspectorBufferCap, len(gotConsole))
	}
	if gotConsole[0].Text != "msg-51" || gotConsole[len(gotConsole)-1].Text != "msg-250" {
		t.Fatalf("unexpected console ring bounds: first=%q last=%q", gotConsole[0].Text, gotConsole[len(gotConsole)-1].Text)
	}

	limited := st.consoleEntries(10)
	if len(limited) != 10 || limited[0].Text != "msg-241" {
		t.Fatalf("unexpected limited console slice: len=%d first=%q", len(limited), limited[0].Text)
	}

	gotNet := st.networkEntries(200)
	if len(gotNet) != webInspectorBufferCap {
		t.Fatalf("expected %d network entries, got %d", webInspectorBufferCap, len(gotNet))
	}
	if gotNet[0].RequestID != "r51" || gotNet[len(gotNet)-1].RequestID != "r250" {
		t.Fatalf("unexpected network ring bounds: first=%q last=%q", gotNet[0].RequestID, gotNet[len(gotNet)-1].RequestID)
	}
}

func TestIngestIosInspectorRPC(t *testing.T) {
	st := newWebInspectorStream()
	ingestIosInspectorRPC(st, map[string]any{
		"method": "Console.messageAdded",
		"params": map[string]any{
			"message": map[string]any{
				"level": "warning",
				"text":  "deprecated API",
				"url":   "https://example.com/app.js",
				"line":  float64(42),
			},
		},
	}, 1000)

	ingestIosInspectorRPC(st, map[string]any{
		"method": "Network.requestWillBeSent",
		"params": map[string]any{
			"requestId": "req-1",
			"request": map[string]any{
				"method": "POST",
				"url":    "https://example.com/api",
			},
		},
	}, 2000)

	ingestIosInspectorRPC(st, map[string]any{
		"method": "Network.responseReceived",
		"params": map[string]any{
			"requestId": "req-1",
			"response": map[string]any{
				"status":   float64(201),
				"mimeType": "application/json",
			},
		},
	}, 2150)

	ce := st.consoleEntries(10)
	if len(ce) != 1 || ce[0].Level != "warning" || ce[0].Text != "deprecated API" || ce[0].Line != 42 {
		t.Fatalf("unexpected iOS console entry: %+v", ce)
	}

	ne := st.networkEntries(10)
	if len(ne) != 1 || ne[0].Method != "POST" || ne[0].Status != 201 || ne[0].MimeType != "application/json" || ne[0].DurationMs != 150 {
		t.Fatalf("unexpected iOS network entry: %+v", ne)
	}
}

func TestIngestAndroidCDPEvent(t *testing.T) {
	st := newWebInspectorStream()
	ingestAndroidCDPEvent(st, map[string]any{
		"method": "Runtime.consoleAPICalled",
		"params": map[string]any{
			"type": "error",
			"args": []any{
				map[string]any{"type": "string", "value": "boom"},
				map[string]any{"type": "number", "value": float64(500)},
			},
			"stackTrace": map[string]any{
				"callFrames": []any{
					map[string]any{"url": "https://example.com/main.js", "lineNumber": float64(19)},
				},
			},
		},
	}, 1000)

	ingestAndroidCDPEvent(st, map[string]any{
		"method": "Log.entryAdded",
		"params": map[string]any{
			"entry": map[string]any{
				"level":      "error",
				"text":       "Failed to load resource",
				"url":        "https://example.com/missing.js",
				"lineNumber": float64(1),
			},
		},
	}, 1100)

	ingestAndroidCDPEvent(st, map[string]any{
		"method": "Network.requestWillBeSent",
		"params": map[string]any{
			"requestId": "a-1",
			"request": map[string]any{
				"method": "GET",
				"url":    "https://example.com/data.json",
			},
		},
	}, 3000)

	ingestAndroidCDPEvent(st, map[string]any{
		"method": "Network.responseReceived",
		"params": map[string]any{
			"requestId": "a-1",
			"response": map[string]any{
				"status":   float64(200),
				"mimeType": "application/json",
			},
		},
	}, 3080)

	ce := st.consoleEntries(10)
	if len(ce) != 2 {
		t.Fatalf("expected 2 android console entries, got %d: %+v", len(ce), ce)
	}
	if ce[0].Text != "boom 500" || ce[0].Level != "error" || ce[0].Line != 19 {
		t.Fatalf("unexpected Runtime.consoleAPICalled entry: %+v", ce[0])
	}
	if ce[1].Text != "Failed to load resource" || ce[1].URL != "https://example.com/missing.js" {
		t.Fatalf("unexpected Log.entryAdded entry: %+v", ce[1])
	}

	ne := st.networkEntries(10)
	if len(ne) != 1 || ne[0].Status != 200 || ne[0].DurationMs != 80 {
		t.Fatalf("unexpected Android network entry: %+v", ne)
	}
}

func TestWebInspectorHubLazyStartAndStop(t *testing.T) {
	started := make(chan struct{}, 1)
	stopped := make(chan struct{}, 1)
	hub := newWebInspectorHub()
	hub.startIOS = func(ctx context.Context, udid string, st *webInspectorStream) error {
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return nil
	}

	entries := hub.Console("sess_1", "ios", "UDID-1", 50)
	if len(entries) != 0 {
		t.Fatalf("expected empty initial entries, got %v", entries)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("expected stream to start lazily")
	}

	hub.StopSession("sess_1")
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("expected stream to stop on StopSession")
	}
}
