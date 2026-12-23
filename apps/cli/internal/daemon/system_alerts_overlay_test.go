package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func writeFakeIosDriverScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-ios-driver")
	script := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake ios-driver: %v", err)
	}
	return path
}

func TestDismissSystemAlertsUsesOverlayProbeAfterValidIosSnapshot(t *testing.T) {
	counterDir := t.TempDir()
	dumpCountFile := filepath.Join(counterDir, "dumps")
	overlayCountFile := filepath.Join(counterDir, "overlays")
	tapCountFile := filepath.Join(counterDir, "taps")

	driverPath := writeFakeIosDriverScript(t, fmt.Sprintf(`
udid="$1"
printf '{"ready":true,"udid":"%%s"}\n' "$udid"
while IFS= read -r line; do
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"cmd":"dump"'*)
      printf 'x' >> %q
      printf '{"id":%%s,"ok":true,"elapsedMs":5,"rootPid":100,"isSpringBoard":false,"elements":[{"ref":"@e1","role":"AXApplication","label":"Settings","frame":{"x":0,"y":0,"w":402,"h":874},"enabled":true},{"ref":"@e2","role":"AXButton","label":"General","frame":{"x":16,"y":380,"w":370,"h":52},"enabled":true}]}\n' "$id"
      ;;
    *'"cmd":"overlay"'*)
      printf 'x' >> %q
      n=$(wc -c < %q | tr -d ' ')
      if [ "$n" = "2" ]; then
        printf '{"id":%%s,"ok":true,"elapsedMs":3,"rootPid":55,"isSpringBoard":true,"elements":[{"ref":"@e1","role":"AXStaticText","label":"“App” Would Like to Track Your Activity","frame":{"x":60,"y":320,"w":280,"h":40},"enabled":true},{"ref":"@e2","role":"AXButton","label":"Ask App Not to Track","frame":{"x":60,"y":420,"w":280,"h":44},"enabled":true}]}\n' "$id"
      else
        printf '{"id":%%s,"ok":true,"elapsedMs":2,"rootPid":0,"isSpringBoard":false,"elements":[]}\n' "$id"
      fi
      ;;
    *'"cmd":"tap"'*)
      printf 'x' >> %q
      printf '{"id":%%s,"ok":true,"elapsedMs":1}\n' "$id"
      ;;
    *'"cmd":"quit"'*)
      printf '{"id":%%s,"ok":true}\n' "$id"
      exit 0
      ;;
    *)
      printf '{"id":%%s,"ok":true}\n' "$id"
      ;;
  esac
done
`, dumpCountFile, overlayCountFile, overlayCountFile, tapCountFile))

	driver := NewIosPersistentDriver(IosPersistentDriverOptions{HelperPath: driverPath})
	t.Cleanup(driver.Close)
	if err := driver.Warm(context.Background(), "FAKE-UDID-1"); err != nil {
		t.Fatalf("warm fake driver: %v", err)
	}

	hub := NewAxTreeHub(AxTreeHubOptions{
		Config:              &Config{},
		IosPersistentDriver: driver,
	})
	inputHub := NewNativeInputHub(NativeInputHubOptions{
		Config:              &Config{},
		IosPersistentDriver: driver,
	})

	settleDelay := 0
	dismissed := DismissSystemAlerts(DismissSystemAlertsOptions{
		SessionID:           "sess_ios_overlay_poll",
		AxTarget:            AxSessionTarget{SessionID: "sess_ios_overlay_poll", Platform: "ios", UDID: "FAKE-UDID-1", Width: 1206, Height: 2622},
		InputTarget:         InputSessionTarget{SessionID: "sess_ios_overlay_poll", Platform: "ios", UDID: "FAKE-UDID-1", Width: 1206, Height: 2622},
		AxTreeHub:           hub,
		NativeInputHub:      inputHub,
		MaxAttempts:         5,
		SettleDelayMs:       &settleDelay,
		WaitForFirstAlertMs: 1000,
	})

	if len(dismissed) != 1 || dismissed[0] != "Ask App Not to Track" {
		t.Fatalf("dismissed = %#v; want [\"Ask App Not to Track\"]", dismissed)
	}
	readCount := func(path string) int {
		b, _ := os.ReadFile(path)
		return len(b)
	}
	dumps := readCount(dumpCountFile)
	overlays := readCount(overlayCountFile)
	taps := readCount(tapCountFile)

	// Initial dump + 1 post-dismiss refresh dump (NOT repeated full dumps while waiting).
	if dumps != 2 {
		t.Fatalf("full dump count = %d; want 2 (initial + post-dismiss refresh)", dumps)
	}
	if overlays < 2 {
		t.Fatalf("overlay probe count = %d; want >= 2", overlays)
	}
	if taps != 1 {
		t.Fatalf("tap count = %d; want 1", taps)
	}
}

func TestDismissSystemAlertsSkipsRepeatedFullDumpsWhenNoAlertAppears(t *testing.T) {
	dir := t.TempDir()
	dumpFile := filepath.Join(dir, "d")
	ovFile := filepath.Join(dir, "o")
	driverPath := writeFakeIosDriverScript(t, fmt.Sprintf(`
udid="$1"
printf '{"ready":true,"udid":"%%s"}\n' "$udid"
while IFS= read -r line; do
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"cmd":"dump"'*)
      printf 'x' >> %q
      printf '{"id":%%s,"ok":true,"elapsedMs":5,"rootPid":100,"isSpringBoard":false,"elements":[{"ref":"@e1","role":"AXApplication","label":"Settings","frame":{"x":0,"y":0,"w":402,"h":874},"enabled":true},{"ref":"@e2","role":"AXButton","label":"General","frame":{"x":16,"y":380,"w":370,"h":52},"enabled":true}]}\n' "$id"
      ;;
    *'"cmd":"overlay"'*)
      printf 'x' >> %q
      printf '{"id":%%s,"ok":true,"elapsedMs":2,"rootPid":0,"isSpringBoard":false,"elements":[]}\n' "$id"
      ;;
    *'"cmd":"quit"'*)
      printf '{"id":%%s,"ok":true}\n' "$id"
      exit 0
      ;;
  esac
done
`, dumpFile, ovFile))

	driver := NewIosPersistentDriver(IosPersistentDriverOptions{HelperPath: driverPath})
	t.Cleanup(driver.Close)
	if err := driver.Warm(context.Background(), "FAKE-UDID-2"); err != nil {
		t.Fatalf("warm fake driver: %v", err)
	}

	hub := NewAxTreeHub(AxTreeHubOptions{
		Config:              &Config{},
		IosPersistentDriver: driver,
	})
	inputHub := NewNativeInputHub(NativeInputHubOptions{
		Config:              &Config{},
		IosPersistentDriver: driver,
	})

	settleDelay := 0
	dismissed := DismissSystemAlerts(DismissSystemAlertsOptions{
		SessionID:           "sess_ios_no_alert",
		AxTarget:            AxSessionTarget{SessionID: "sess_ios_no_alert", Platform: "ios", UDID: "FAKE-UDID-2", Width: 1206, Height: 2622},
		InputTarget:         InputSessionTarget{SessionID: "sess_ios_no_alert", Platform: "ios", UDID: "FAKE-UDID-2", Width: 1206, Height: 2622},
		AxTreeHub:           hub,
		NativeInputHub:      inputHub,
		MaxAttempts:         5,
		SettleDelayMs:       &settleDelay,
		WaitForFirstAlertMs: 1000,
	})

	if len(dismissed) != 0 {
		t.Fatalf("dismissed = %#v; want []", dismissed)
	}
	dBytes, _ := os.ReadFile(dumpFile)
	oBytes, _ := os.ReadFile(ovFile)
	if len(dBytes) != 1 {
		t.Fatalf("full dump count = %d; want exactly 1", len(dBytes))
	}
	if len(oBytes) < 2 {
		t.Fatalf("overlay probe count = %d; want >= 2", len(oBytes))
	}
}

func TestShouldFallbackToAlertOcr(t *testing.T) {
	if shouldFallbackToAlertOcr(nil) {
		t.Fatal("nil error should not trigger OCR fallback")
	}
	if shouldFallbackToAlertOcr(fmt.Errorf("ios-driver overlay failed for UDID: read timed out")) {
		t.Fatal("transient overlay timeout must not trigger ~1s Vision OCR fallback")
	}
	if !shouldFallbackToAlertOcr(fmt.Errorf("iOS persistent driver is unavailable.")) {
		t.Fatal("unavailable persistent driver should fall back to OCR")
	}
	if !shouldFallbackToAlertOcr(fmt.Errorf("ios-driver client for UDID is closed")) {
		t.Fatal("closed persistent driver should fall back to OCR")
	}
	if !shouldFallbackToAlertOcr(fmt.Errorf("unsupported command \"overlay\"")) {
		t.Fatal("unsupported overlay command should fall back to OCR")
	}
}
