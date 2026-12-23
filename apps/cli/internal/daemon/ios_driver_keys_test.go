package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeInputHubTypeTextUsesPersistentDriverKeysBatch(t *testing.T) {
	dir := t.TempDir()
	keysLog := filepath.Join(dir, "keys.log")
	driverPath := writeFakeIosDriverScript(t, fmt.Sprintf(`
udid="$1"
printf '{"ready":true,"udid":"%%s"}\n' "$udid"
while IFS= read -r line; do
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"cmd":"keys"'*)
      printf '%%s\n' "$line" >> %q
      printf '{"id":%%s,"ok":true,"elapsedMs":2}\n' "$id"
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
`, keysLog))

	driver := NewIosPersistentDriver(IosPersistentDriverOptions{HelperPath: driverPath})
	t.Cleanup(driver.Close)
	if err := driver.Warm(context.Background(), "FAKE-UDID-KEYS"); err != nil {
		t.Fatalf("warm fake driver: %v", err)
	}

	channelCreated := false
	hub := NewNativeInputHub(NativeInputHubOptions{
		Config:              &Config{},
		IosPersistentDriver: driver,
		CreateIosChannel: func(udid string) IosHidExecutor {
			channelCreated = true
			return nil
		},
	})

	target := InputSessionTarget{SessionID: "sess_keys", Platform: "ios", UDID: "FAKE-UDID-KEYS"}
	if !hub.TypeText(target, "Ada") {
		t.Fatal("expected TypeText(Ada) to succeed via persistent driver keys batch")
	}
	if !hub.SendKey(target, "enter") {
		t.Fatal("expected SendKey(enter) to succeed via persistent driver")
	}
	if channelCreated {
		t.Fatal("CreateIosChannel should not be called when persistent driver handles keys")
	}
	raw, err := os.ReadFile(keysLog)
	if err != nil {
		t.Fatalf("read keys log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected exactly 2 pipelined keys RPCs (TypeText + SendKey), got %d: %q", len(lines), string(raw))
	}
	// "Ada" => Shift down (225), 'a' (4), Shift up (225), 'd' (7), 'a' (4)
	if !strings.Contains(lines[0], `"code":225,"phase":"down"`) || !strings.Contains(lines[0], `"code":7`) {
		t.Fatalf("unexpected Ada keys payload: %s", lines[0])
	}
	// enter => 0x28 = 40
	if !strings.Contains(lines[1], `"code":40`) {
		t.Fatalf("unexpected enter keys payload: %s", lines[1])
	}
}
