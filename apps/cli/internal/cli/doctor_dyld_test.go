package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/butttons/mote/apps/cli/internal/daemon/simslim"
)

func TestCheckIosDyldCache(t *testing.T) {
	origGOOS := doctorGOOS
	origDyld := probeIosDyldCache
	origUnshared := probeSharedCacheUnshared
	defer func() {
		doctorGOOS = origGOOS
		probeIosDyldCache = origDyld
		probeSharedCacheUnshared = origUnshared
	}()
	doctorGOOS = "darwin"

	t.Run("missing cache reports runnable update command", func(t *testing.T) {
		probeIosDyldCache = func(context.Context) ([]simslim.RuntimeDyldStatus, error) {
			return []simslim.RuntimeDyldStatus{
				{
					RuntimeID:     "com.apple.CoreSimulator.SimRuntime.iOS-26-4",
					Name:          "iOS 26.4",
					Missing:       true,
					UpdateCommand: "xcrun simctl runtime dyld_shared_cache update com.apple.CoreSimulator.SimRuntime.iOS-26-4",
				},
			}, nil
		}
		probeSharedCacheUnshared = func(context.Context) (bool, bool, int64) { return false, false, 0 }

		chk := checkIosDyldCache(false)
		if chk.OK {
			t.Fatalf("expected OK=false when dyld cache missing")
		}
		if !strings.Contains(chk.Hint, "xcrun simctl runtime dyld_shared_cache update com.apple.CoreSimulator.SimRuntime.iOS-26-4") {
			t.Errorf("expected exact update command in Hint, got %q", chk.Hint)
		}
	})

	t.Run("shared cache unshared warns with dirty MB", func(t *testing.T) {
		probeIosDyldCache = func(context.Context) ([]simslim.RuntimeDyldStatus, error) {
			return []simslim.RuntimeDyldStatus{{RuntimeID: "com.apple.CoreSimulator.SimRuntime.iOS-27-2", Name: "iOS 27.2", Missing: false}}, nil
		}
		probeSharedCacheUnshared = func(context.Context) (bool, bool, int64) { return true, true, 88 << 20 }

		chk := checkIosDyldCache(false)
		if chk.OK {
			t.Fatalf("expected OK=false when shared cache is unshared")
		}
		if !strings.Contains(chk.Detail, "88.0 MB") {
			t.Errorf("expected dirty MB in detail, got %q", chk.Detail)
		}
	})

	t.Run("healthy cache passes", func(t *testing.T) {
		probeIosDyldCache = func(context.Context) ([]simslim.RuntimeDyldStatus, error) {
			return []simslim.RuntimeDyldStatus{{RuntimeID: "com.apple.CoreSimulator.SimRuntime.iOS-27-3", Name: "iOS 27.3", Missing: false}}, nil
		}
		probeSharedCacheUnshared = func(context.Context) (bool, bool, int64) { return true, false, 848 << 10 }

		chk := checkIosDyldCache(false)
		if !chk.OK {
			t.Fatalf("expected OK=true when healthy, got detail=%q", chk.Detail)
		}
	})
}
