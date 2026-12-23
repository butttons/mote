package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTelemetryCommandStatusOnOff(t *testing.T) {
	home := t.TempDir()
	getenv := testGetenv(home, nil)

	code, stdout, stderr := runCLI(t, []string{"telemetry", "status"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Telemetry: enabled") {
		t.Fatalf("status code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"telemetry", "off"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Telemetry: disabled") {
		t.Fatalf("off code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	configPath := filepath.Join(home, ".mote", "config.json")
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("telemetry config not written: %v", err)
	}
	if !strings.Contains(string(data), `"telemetry": false`) {
		t.Fatalf("config = %s", data)
	}

	code, stdout, stderr = runCLI(t, []string{"telemetry"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "disabled") {
		t.Fatalf("default status code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"telemetry", "on"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Telemetry: enabled") {
		t.Fatalf("on code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, _, stderr = runCLI(t, []string{"telemetry", "bogus"}, getenv)
	if code != 1 || !strings.Contains(stderr, "unknown telemetry subcommand") {
		t.Fatalf("bogus code=%d stderr=%q", code, stderr)
	}

	code, stdout, stderr = runCLI(t, []string{"telemetry", "--help"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "mote telemetry [status|on|off]") {
		t.Fatalf("help code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(usageText, "mote telemetry [status|on|off]") {
		t.Fatal("usageText is missing the telemetry command")
	}
}

func TestTelemetryCommandRespectsEnvOptOut(t *testing.T) {
	getenv := testGetenv(t.TempDir(), map[string]string{"DO_NOT_TRACK": "1"})
	code, stdout, stderr := runCLI(t, []string{"telemetry", "status"}, getenv)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Telemetry: disabled (DO_NOT_TRACK)") {
		t.Fatalf("status code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}
