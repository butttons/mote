package daemon

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEvalIosWebJSFromSocket(t *testing.T) {
	dir := t.TempDir()
	sockPath := filepath.Join(dir, "rwi.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		// 1. Read _rpc_reportIdentifier:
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
						"WIRIsApplicationActiveKey":         true,
					},
				},
			},
		})

		// 2. Read _rpc_forwardGetListing:
		msg, err = readPlistFrame(conn)
		if err != nil || msg["__selector"] != "_rpc_forwardGetListing:" {
			return
		}
		_ = writePlistFrame(conn, map[string]any{
			"__selector": "_rpc_applicationSentListing:",
			"__argument": map[string]any{
				"WIRApplicationIdentifierKey": "PID:123",
				"WIRListingKey": map[string]any{
					"1": map[string]any{
						"WIRPageIdentifierKey": int64(1),
						"WIRTypeKey":           "WIRTypeWebPage",
						"WIRIsActiveKey":       true,
					},
				},
			},
		})

		// 3. Read _rpc_forwardSocketSetup:
		_, _ = readPlistFrame(conn)
		// 4. Read _rpc_forwardSocketData: (unwrapped Runtime.evaluate)
		_, _ = readPlistFrame(conn)

		// Simulate iOS 16+ Target.targetCreated
		created, _ := json.Marshal(map[string]any{
			"method": "Target.targetCreated",
			"params": map[string]any{
				"targetInfo": map[string]any{
					"targetId": "page-1",
					"type":     "page",
				},
			},
		})
		_ = writePlistFrame(conn, map[string]any{
			"__selector": "_rpc_applicationSentData:",
			"__argument": map[string]any{
				"WIRMessageDataKey": created,
			},
		})

		// Read Target.sendMessageToTarget
		_, _ = readPlistFrame(conn)

		inner, _ := json.Marshal(map[string]any{
			"id": 1,
			"result": map[string]any{
				"result": map[string]any{
					"type":  "string",
					"value": "Hacker News",
				},
			},
		})
		dispatch, _ := json.Marshal(map[string]any{
			"method": "Target.dispatchMessageFromTarget",
			"params": map[string]any{
				"targetId": "page-1",
				"message":  string(inner),
			},
		})
		_ = writePlistFrame(conn, map[string]any{
			"__selector": "_rpc_applicationSentData:",
			"__argument": map[string]any{
				"WIRMessageDataKey": dispatch,
			},
		})
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := EvalIosWebJSFromSocket(ctx, sockPath, "com.apple.mobilesafari", "document.title")
	if err != nil {
		t.Fatalf("EvalIosWebJSFromSocket error: %v", err)
	}
	if !res.OK || res.Value != "Hacker News" || res.Type != "string" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestEvalAndroidWebJSFromEndpoint(t *testing.T) {
	mux := http.NewServeMux()
	var srv *httptest.Server

	mux.HandleFunc("/json", func(w http.ResponseWriter, r *http.Request) {
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/page/1"
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]cdpTarget{
			{ID: "bg", Type: "service_worker", WebSocketDebuggerURL: "ws://invalid"},
			{ID: "1", Type: "page", Title: "Example", WebSocketDebuggerURL: wsURL},
		})
	})

	mux.HandleFunc("/devtools/page/1", func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Sec-WebSocket-Key")
		sum := sha1.Sum([]byte(key + wsGUID))
		accept := base64.StdEncoding.EncodeToString(sum[:])

		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "no hijack", 500)
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()

		_, _ = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)

		// Read masked client text frame
		_, reqBytes, err := readWSServerFrame(bufio.NewReader(buf.Reader))
		if err != nil {
			return
		}
		var req map[string]any
		if err := json.Unmarshal(reqBytes, &req); err != nil {
			return
		}
		respBytes, _ := json.Marshal(map[string]any{
			"id": 1,
			"result": map[string]any{
				"result": map[string]any{
					"type":  "string",
					"value": "Example Domain",
				},
			},
		})
		writeWSServerTextFrame(conn, respBytes)
	})

	srv = httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := evalAndroidWebJSFromEndpoint(ctx, srv.URL, "document.title")
	if err != nil {
		t.Fatalf("evalAndroidWebJSFromEndpoint error: %v", err)
	}
	if !res.OK || res.Value != "Example Domain" || res.Type != "string" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func writeWSServerTextFrame(w io.Writer, payload []byte) {
	var hdr [10]byte
	hdr[0] = 0x81 // FIN + text
	n := len(payload)
	idx := 2
	switch {
	case n < 126:
		hdr[1] = byte(n)
	case n <= 0xffff:
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		idx = 4
	default:
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		idx = 10
	}
	_, _ = w.Write(hdr[:idx])
	_, _ = w.Write(payload)
}
