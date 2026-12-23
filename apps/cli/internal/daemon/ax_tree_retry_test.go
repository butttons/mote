package daemon

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCaptureSnapshotIosColdBootRetry(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "ios-driver-coldboot.sh")
	logPath := filepath.Join(dir, "driver.log")
	countFile := filepath.Join(dir, "dump-count")
	writeExecutableScript(t, scriptPath, "#!/bin/sh\nexec \"$MOTE_COLDBOOT_MOCK_BIN\" -test.run='^TestIosColdBootMockProcess$' \"$@\"\n")

	t.Setenv("MOTE_COLDBOOT_MOCK", "1")
	t.Setenv("MOTE_COLDBOOT_MOCK_BIN", bin)
	t.Setenv("MOTE_COLDBOOT_MOCK_LOG", logPath)
	t.Setenv("MOTE_COLDBOOT_MOCK_COUNT", countFile)

	driver := NewIosPersistentDriver(IosPersistentDriverOptions{
		HelperPath: scriptPath,
	})
	defer driver.Close()

	hub := NewAxTreeHub(AxTreeHubOptions{
		IosPersistentDriver: driver,
	})

	target := AxSessionTarget{
		SessionID: "cold-boot-sess",
		Platform:  "ios",
		UDID:      "00000000-0000-0000-0000-000000000001",
		Width:     393,
		Height:    852,
	}

	res, err := hub.CaptureSnapshot(target)
	if err != nil {
		t.Fatalf("CaptureSnapshot failed: %v", err)
	}
	if len(res.Elements) != 2 {
		t.Fatalf("expected 2 elements after retry, got %d: %+v", len(res.Elements), res.Elements)
	}
	if res.Elements[1].Label != "Continue" {
		t.Fatalf("expected second element label Continue, got %q", res.Elements[1].Label)
	}

	logText := readMockLog(t, logPath)
	starts := countMockLogLines(logText, "START ")
	if starts != 2 {
		t.Fatalf("expected driver to restart once (2 START lines), got %d; log:\n%s", starts, logText)
	}
}

func TestIosColdBootMockProcess(t *testing.T) {
	if os.Getenv("MOTE_COLDBOOT_MOCK") != "1" {
		return
	}
	udid := "unknown"
	if len(os.Args) > 0 {
		udid = os.Args[len(os.Args)-1]
	}
	logPath := os.Getenv("MOTE_COLDBOOT_MOCK_LOG")
	countFile := os.Getenv("MOTE_COLDBOOT_MOCK_COUNT")
	logLine := func(line string) {
		if logPath == "" {
			return
		}
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString(line + "\n")
			_ = f.Close()
		}
	}
	write := func(payload map[string]any) {
		data, err := json.Marshal(payload)
		if err != nil {
			os.Exit(2)
		}
		_, _ = os.Stdout.Write(append(data, '\n'))
	}

	logLine("START " + udid)
	write(map[string]any{"ready": true, "udid": udid})

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req map[string]any
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			write(map[string]any{"id": nil, "ok": false, "error": "invalid json"})
			continue
		}
		id := req["id"]
		cmd, _ := req["cmd"].(string)
		switch cmd {
		case "ping":
			write(map[string]any{"id": id, "ok": true})
		case "dump":
			if _, err := os.Stat(countFile); os.IsNotExist(err) {
				_ = os.WriteFile(countFile, []byte("1"), 0o600)
				write(map[string]any{
					"id": id,
					"ok": true,
					"elements": []map[string]any{
						{"ref": "@e1", "role": "application", "label": "App", "enabled": true, "frame": map[string]any{"x": 0, "y": 0, "width": 393, "height": 852}},
					},
				})
			} else {
				write(map[string]any{
					"id": id,
					"ok": true,
					"elements": []map[string]any{
						{"ref": "@e1", "role": "application", "label": "App", "enabled": true, "frame": map[string]any{"x": 0, "y": 0, "width": 393, "height": 852}},
						{"ref": "@e2", "role": "button", "label": "Continue", "enabled": true, "frame": map[string]any{"x": 20, "y": 400, "width": 353, "height": 48}},
					},
				})
			}
		case "quit":
			write(map[string]any{"id": id, "ok": true})
			return
		default:
			write(map[string]any{"id": id, "ok": false, "error": "unsupported command"})
		}
	}
	os.Exit(0)
}
