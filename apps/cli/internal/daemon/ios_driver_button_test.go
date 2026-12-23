package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeInputHubSendButtonPrefersIosPersistentDriver(t *testing.T) {
	dir := t.TempDir()
	btnLog := filepath.Join(dir, "buttons.log")
	driverPath := writeFakeIosDriverScript(t, fmt.Sprintf(`
udid="$1"
printf '{"ready":true,"udid":"%%s"}\n' "$udid"
while IFS= read -r line; do
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"cmd":"button"'*)
      name=$(printf '%%s' "$line" | sed -n 's/.*"name":"\([^"]*\)".*/\1/p')
      printf '%%s\n' "$name" >> %q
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
`, btnLog))

	driver := NewIosPersistentDriver(IosPersistentDriverOptions{HelperPath: driverPath})
	t.Cleanup(driver.Close)
	if err := driver.Warm(context.Background(), "FAKE-UDID-BTN"); err != nil {
		t.Fatalf("warm fake driver: %v", err)
	}

	channelCreated := false
	launchHomeCalled := false
	hub := NewNativeInputHub(NativeInputHubOptions{
		Config:              &Config{},
		IosPersistentDriver: driver,
		CreateIosChannel: func(udid string) IosHidExecutor {
			channelCreated = true
			return nil
		},
		LaunchIosHome: func(udid string) bool {
			launchHomeCalled = true
			return true
		},
	})

	target := InputSessionTarget{SessionID: "sess_btn", Platform: "ios", UDID: "FAKE-UDID-BTN"}
	if !hub.SendButton(target, "home") {
		t.Fatal("expected SendButton(home) to succeed via persistent driver")
	}
	if !hub.SendButton(target, "lock") {
		t.Fatal("expected SendButton(lock) to succeed via persistent driver")
	}
	if channelCreated {
		t.Fatal("CreateIosChannel should not be called when persistent driver handles button")
	}
	if launchHomeCalled {
		t.Fatal("LaunchIosHome fallback should not be called when persistent driver succeeds")
	}
	data, err := os.ReadFile(btnLog)
	if err != nil {
		t.Fatalf("read button log: %v", err)
	}
	if got := string(data); got != "home\nlock\n" {
		t.Fatalf("button log = %q; want %q", got, "home\nlock\n")
	}
}
