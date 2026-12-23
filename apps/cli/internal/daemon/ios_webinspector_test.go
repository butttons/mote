package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBplistRoundTrip(t *testing.T) {
	input := map[string]any{
		"strASCII": "hello webinspectord",
		"strUTF16": "café ☕ 日本語",
		"data":     []byte{0xde, 0xad, 0xbe, 0xef},
		"boolT":    true,
		"boolF":    false,
		"intSmall": int64(42),
		"intMed":   int64(1024),
		"arr": []any{
			"item1",
			int64(2),
			true,
			[]byte("raw"),
		},
		"nested": map[string]any{
			"k": "v",
		},
	}

	encoded, err := bplistEncode(input)
	if err != nil {
		t.Fatalf("bplistEncode failed: %v", err)
	}
	if string(encoded[:8]) != "bplist00" {
		t.Fatalf("expected bplist00 header, got %q", string(encoded[:8]))
	}

	decoded, err := bplistDecode(encoded)
	if err != nil {
		t.Fatalf("bplistDecode failed: %v", err)
	}
	m, ok := decoded.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", decoded)
	}
	if m["strASCII"] != "hello webinspectord" {
		t.Errorf("strASCII mismatch: %v", m["strASCII"])
	}
	if m["strUTF16"] != "café ☕ 日本語" {
		t.Errorf("strUTF16 mismatch: %v", m["strUTF16"])
	}
	if !bytes.Equal(m["data"].([]byte), []byte{0xde, 0xad, 0xbe, 0xef}) {
		t.Errorf("data mismatch: %v", m["data"])
	}
	if m["boolT"] != true || m["boolF"] != false {
		t.Errorf("bool mismatch: %v %v", m["boolT"], m["boolF"])
	}
	if m["intSmall"] != int64(42) || m["intMed"] != int64(1024) {
		t.Errorf("int mismatch: %v %v", m["intSmall"], m["intMed"])
	}
	arr, ok := m["arr"].([]any)
	if !ok || len(arr) != 4 || arr[0] != "item1" || arr[1] != int64(2) || arr[2] != true {
		t.Errorf("arr mismatch: %#v", m["arr"])
	}
	nested, ok := m["nested"].(map[string]any)
	if !ok || nested["k"] != "v" {
		t.Errorf("nested mismatch: %#v", m["nested"])
	}
}

func TestCaptureIosWebElementsMockSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "rwi-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "rwi.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	domItems := []webInspectorDOMItem{
		{Role: "heading", Label: "Example Domain", ID: "title", X: 32, Y: 100, Width: 326, Height: 40},
		{Role: "link", Label: "More information...", ID: "more", X: 32, Y: 220, Width: 150, Height: 22},
	}
	domJSON, _ := json.Marshal(domItems)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		// 1. Expect _rpc_reportIdentifier:
		msg, err := readPlistFrame(conn)
		if err != nil || msg["__selector"] != "_rpc_reportIdentifier:" {
			return
		}
		_ = writePlistFrame(conn, map[string]any{
			"__selector": "_rpc_reportConnectedApplicationList:",
			"__argument": map[string]any{
				"WIRApplicationDictionaryKey": map[string]any{
					"PID:123": map[string]any{
						"WIRApplicationIdentifierKey":       "PID:123",
						"WIRApplicationBundleIdentifierKey": "com.apple.mobilesafari",
						"WIRIsApplicationActiveKey":         int64(1),
					},
				},
			},
		})

		// 2. Expect _rpc_forwardGetListing:
		msg, err = readPlistFrame(conn)
		if err != nil || msg["__selector"] != "_rpc_forwardGetListing:" {
			return
		}
		// webinspectord pushes unsolicited (empty) listings for other apps.
		_ = writePlistFrame(conn, map[string]any{
			"__selector": "_rpc_applicationSentListing:",
			"__argument": map[string]any{
				"WIRApplicationIdentifierKey": "PID:999",
				"WIRListingKey":               map[string]any{},
			},
		})
		_ = writePlistFrame(conn, map[string]any{
			"__selector": "_rpc_applicationSentListing:",
			"__argument": map[string]any{
				"WIRApplicationIdentifierKey": "PID:123",
				"WIRListingKey": map[string]any{
					"1": map[string]any{
						"WIRPageIdentifierKey": int64(1),
						"WIRTypeKey":           "WIRTypeWebPage",
					},
				},
			},
		})

		// 3. Expect _rpc_forwardSocketSetup:
		msg, err = readPlistFrame(conn)
		if err != nil || msg["__selector"] != "_rpc_forwardSocketSetup:" {
			return
		}

		// 4. Expect _rpc_forwardSocketData:
		msg, err = readPlistFrame(conn)
		if err != nil || msg["__selector"] != "_rpc_forwardSocketData:" {
			return
		}
		resp, _ := json.Marshal(map[string]any{
			"id": 1,
			"result": map[string]any{
				"result": map[string]any{
					"type":  "string",
					"value": string(domJSON),
				},
			},
		})
		_ = writePlistFrame(conn, map[string]any{
			"__selector": "_rpc_applicationSentData:",
			"__argument": map[string]any{
				"WIRApplicationIdentifierKey": "PID:123",
				"WIRMessageDataKey":           resp,
			},
		})
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	els, err := CaptureIosWebElementsFromSocket(ctx, sockPath, "com.apple.mobilesafari", 390, 844)
	if err != nil {
		t.Fatalf("CaptureIosWebElementsFromSocket failed: %v", err)
	}
	if len(els) != 2 {
		t.Fatalf("expected 2 elements, got %d: %#v", len(els), els)
	}
	if els[0].Role != "heading" || els[0].Label != "Example Domain" || els[0].Frame.Y != 159 {
		t.Errorf("unexpected heading element: %#v", els[0])
	}
	if els[1].Role != "link" || els[1].Label != "More information..." || els[1].Frame.Y != 279 {
		t.Errorf("unexpected link element: %#v", els[1])
	}
}

func TestWebInspectorKeepaliveHoldsConnection(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "rwi-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "rwi.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	accepted := make(chan net.Conn, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()

	const udid = "TEST-KEEPALIVE-UDID"
	ensureWebInspectorKeepalive(udid, sockPath)
	ensureWebInspectorKeepalive(udid, sockPath) // idempotent: no second connection

	var srv net.Conn
	select {
	case srv = <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("keepalive never connected")
	}
	msg, err := readPlistFrame(srv)
	if err != nil || msg["__selector"] != "_rpc_reportIdentifier:" {
		t.Fatalf("expected reportIdentifier, got %v err=%v", msg, err)
	}
	select {
	case <-accepted:
		t.Fatal("ensureWebInspectorKeepalive opened a second connection")
	case <-time.After(100 * time.Millisecond):
	}

	// Server-side close must drop the entry so the next call reconnects.
	srv.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		rwiKeepaliveMu.Lock()
		_, present := rwiKeepalive[udid]
		rwiKeepaliveMu.Unlock()
		if !present {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("keepalive entry not cleaned up after close")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPickPageID(t *testing.T) {
	t.Run("picks highest WIRPageIdentifierKey among web pages", func(t *testing.T) {
		listing := map[string]any{
			"1": map[string]any{"WIRPageIdentifierKey": int64(1), "WIRTypeKey": "WIRTypeWebPage"},
			"2": map[string]any{"WIRPageIdentifierKey": int64(2), "WIRTypeKey": "WIRTypeWebPage"},
			"3": map[string]any{"WIRPageIdentifierKey": int64(3), "WIRTypeKey": "WIRTypeWebPage"},
		}
		id, ok := pickPageID(listing)
		if !ok || id != int64(3) {
			t.Fatalf("expected page 3, got %v (ok=%v)", id, ok)
		}
	})

	t.Run("prefers WIRIsActiveKey when set", func(t *testing.T) {
		listing := map[string]any{
			"1": map[string]any{"WIRPageIdentifierKey": int64(1), "WIRTypeKey": "WIRTypeWebPage", "WIRIsActiveKey": true},
			"2": map[string]any{"WIRPageIdentifierKey": int64(2), "WIRTypeKey": "WIRTypeWebPage"},
		}
		id, ok := pickPageID(listing)
		if !ok || id != int64(1) {
			t.Fatalf("expected active page 1, got %v (ok=%v)", id, ok)
		}
	})

	t.Run("prefers web page over non-web page with higher ID", func(t *testing.T) {
		listing := map[string]any{
			"2": map[string]any{"WIRPageIdentifierKey": int64(2), "WIRTypeKey": "WIRTypeWebPage"},
			"5": map[string]any{"WIRPageIdentifierKey": int64(5), "WIRTypeKey": "WIRTypeJavaScript"},
		}
		id, ok := pickPageID(listing)
		if !ok || id != int64(2) {
			t.Fatalf("expected web page 2, got %v (ok=%v)", id, ok)
		}
	})

	t.Run("falls back to highest ID when no web page", func(t *testing.T) {
		listing := map[string]any{
			"1": map[string]any{"WIRPageIdentifierKey": int64(1), "WIRTypeKey": "WIRTypeJavaScript"},
			"4": map[string]any{"WIRPageIdentifierKey": int64(4), "WIRTypeKey": "WIRTypeJavaScript"},
		}
		id, ok := pickPageID(listing)
		if !ok || id != int64(4) {
			t.Fatalf("expected fallback page 4, got %v (ok=%v)", id, ok)
		}
	})

	t.Run("empty listing returns false", func(t *testing.T) {
		if id, ok := pickPageID(map[string]any{}); ok {
			t.Fatalf("expected ok=false, got id=%v", id)
		}
	})
}

func TestWebInspectordDOMExtractJSFeatures(t *testing.T) {
	for _, want := range []string{
		"var max = 500;",
		"el.closest('label')",
		"t === 'checkbox'",
		"t === 'radio'",
		"tag === 'select'",
		"select,label,",
	} {
		if !strings.Contains(webinspectordDOMExtractJS, want) {
			t.Errorf("webinspectordDOMExtractJS missing %q", want)
		}
	}
}
