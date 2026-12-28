package daemon

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIsEmptyIosAxRoot(t *testing.T) {
	cases := []struct {
		name     string
		elements []AxElement
		want     bool
	}{
		{"empty slice", nil, false},
		{"empty unlabeled 0x0 AXApplication", []AxElement{{Ref: "@e1", Role: "AXApplication", Label: "", Frame: AxElementFrame{X: 0, Y: 0, W: 0, H: 0}}}, true},
		{"whitespace label 0x0 AXApplication", []AxElement{{Ref: "@e1", Role: "AXApplication", Label: "  ", Frame: AxElementFrame{}}}, true},
		{"labeled AXApplication", []AxElement{{Ref: "@e1", Role: "AXApplication", Label: "DemoApp", Frame: AxElementFrame{}}}, false},
		{"unlabeled AXApplication with frame", []AxElement{{Ref: "@e1", Role: "AXApplication", Label: "", Frame: AxElementFrame{W: 402, H: 874}}}, false},
		{"non-application role", []AxElement{{Ref: "@e1", Role: "AXGroup", Label: "", Frame: AxElementFrame{}}}, false},
		{"multiple elements", []AxElement{{Ref: "@e1", Role: "AXApplication"}, {Ref: "@e2", Role: "AXButton", Label: "Allow"}}, false},
	}
	for _, tc := range cases {
		if got := isEmptyIosAxRoot(tc.elements); got != tc.want {
			t.Errorf("%s: isEmptyIosAxRoot() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCaptureSnapshotRestartsWedgedIosBridgeWithCooldown(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "ios-driver-wedged.sh")
	stateFile := filepath.Join(dir, "bridge-restarted")
	countFile := filepath.Join(dir, "dump-count")
	writeExecutableScript(t, scriptPath, "#!/bin/sh\nexec \"$MOTE_WEDGE_MOCK_BIN\" -test.run='^TestIosWedgedBridgeMockProcess$' \"$@\"\n")

	t.Setenv("MOTE_WEDGE_MOCK", "1")
	t.Setenv("MOTE_WEDGE_MOCK_BIN", bin)
	t.Setenv("MOTE_WEDGE_STATE", stateFile)
	t.Setenv("MOTE_WEDGE_COUNT", countFile)

	driver := NewIosPersistentDriver(IosPersistentDriverOptions{
		HelperPath: scriptPath,
	})
	defer driver.Close()

	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	restarts := 0
	var restartedUDIDs []string
	hub := NewAxTreeHub(AxTreeHubOptions{
		IosPersistentDriver: driver,
		NowFn:               func() time.Time { return now },
		SleepFn:             func(time.Duration) {},
		RestartIosBridge: func(udid string) error {
			restarts++
			restartedUDIDs = append(restartedUDIDs, udid)
			return os.WriteFile(stateFile, []byte("1"), 0o600)
		},
	})

	target := AxSessionTarget{
		SessionID: "wedge-sess",
		Platform:  "ios",
		UDID:      "C3E07FA6-E72C-4D51-A672-B30145F1BFE9",
		Width:     1206,
		Height:    2622,
	}

	res, err := hub.CaptureSnapshot(target)
	if err != nil {
		t.Fatalf("CaptureSnapshot failed: %v", err)
	}
	if restarts != 1 {
		t.Fatalf("expected 1 bridge restart, got %d (%v)", restarts, restartedUDIDs)
	}
	if len(res.Elements) != 2 || res.Elements[0].Label != "DemoApp" || res.Elements[1].Label != "Continue" {
		t.Fatalf("unexpected recovered elements: %+v", res.Elements)
	}

	// Simulate the bridge being wedged again immediately: cooldown should suppress restart.
	_ = os.Remove(stateFile)
	now = now.Add(5 * time.Second)
	res, err = hub.CaptureSnapshot(target)
	if err != nil {
		t.Fatalf("second CaptureSnapshot failed: %v", err)
	}
	if restarts != 1 {
		t.Fatalf("expected cooldown to suppress second restart, got %d", restarts)
	}
	if !isEmptyIosAxRoot(res.Elements) {
		t.Fatalf("expected wedged empty root while in cooldown, got %+v", res.Elements)
	}

	// After cooldown expires, restart should happen again and recover.
	now = now.Add(iosBridgeRestartCooldown + time.Second)
	res, err = hub.CaptureSnapshot(target)
	if err != nil {
		t.Fatalf("third CaptureSnapshot failed: %v", err)
	}
	if restarts != 2 {
		t.Fatalf("expected second restart after cooldown, got %d", restarts)
	}
	if len(res.Elements) != 2 || res.Elements[0].Label != "DemoApp" {
		t.Fatalf("expected recovery after cooldown, got %+v", res.Elements)
	}
}

func TestIosWedgedBridgeMockProcess(t *testing.T) {
	if os.Getenv("MOTE_WEDGE_MOCK") != "1" {
		return
	}
	udid := os.Args[len(os.Args)-1]
	stateFile := os.Getenv("MOTE_WEDGE_STATE")
	countFile := os.Getenv("MOTE_WEDGE_COUNT")
	write := func(payload map[string]any) {
		data, _ := json.Marshal(payload)
		_, _ = os.Stdout.Write(append(data, '\n'))
	}
	write(map[string]any{"ready": true, "udid": udid})

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req map[string]any
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			continue
		}
		id := req["id"]
		cmd, _ := req["cmd"].(string)
		switch cmd {
		case "ping":
			write(map[string]any{"id": id, "ok": true})
		case "dump":
			count := 0
			if raw, err := os.ReadFile(countFile); err == nil {
				count, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
			}
			_ = os.WriteFile(countFile, []byte(strconv.Itoa(count+1)), 0o600)
			if _, err := os.Stat(stateFile); err == nil {
				write(map[string]any{
					"id": id,
					"ok": true,
					"elements": []map[string]any{
						{"ref": "@e1", "role": "AXApplication", "label": "DemoApp", "enabled": true, "frame": map[string]any{"x": 0, "y": 0, "w": 402, "h": 874}},
						{"ref": "@e2", "role": "AXButton", "label": "Continue", "enabled": true, "frame": map[string]any{"x": 20, "y": 400, "w": 362, "h": 48}},
					},
				})
			} else {
				write(map[string]any{
					"id": id,
					"ok": true,
					"elements": []map[string]any{
						{"ref": "@e1", "role": "AXApplication", "label": "", "enabled": true, "frame": map[string]any{"x": 0, "y": 0, "w": 0, "h": 0}},
					},
				})
			}
		case "quit":
			write(map[string]any{"id": id, "ok": true})
			return
		}
	}
}
