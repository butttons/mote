package daemon

import "testing"

func TestDeviceUsageSumsLaunchdSimTree(t *testing.T) {
	out := `  10     1   0.5  1000 launchd_sim /x/Devices/UDID-A/data/var/run/launchd_bootstrap.plist
  11    10  12.0  2000 /Applications/App.app/App
  12    11   3.0   500 helper
  20     1  50.0  9000 launchd_sim /x/Devices/UDID-B/data/var/run/launchd_bootstrap.plist
  21    20  40.0  9000 other
`
	cpu, mem, _, ok := deviceUsage(parsePs(out), "ios", "UDID-A", "")
	if !ok || cpu != 15.5 || mem != 3500*1024 {
		t.Fatalf("got cpu=%v mem=%v ok=%v", cpu, mem, ok)
	}
	if _, _, _, ok := deviceUsage(parsePs(out), "ios", "UDID-C", ""); ok {
		t.Fatal("unknown udid should not match")
	}
}

func TestDeviceUsageFindsAndroidEmulatorByPort(t *testing.T) {
	out := ` 30     1  80.0 4000000 /sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64 -avd Pixel -port 5554
 31     1  10.0  100000 /sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64 -avd Other -port 5556
`
	cpu, mem, _, ok := deviceUsage(parsePs(out), "android", "", "emulator-5554")
	if !ok || cpu != 80 || mem != 4000000*1024 {
		t.Fatalf("got cpu=%v mem=%v ok=%v", cpu, mem, ok)
	}
}

func TestParsePsTimeAndCpuRate(t *testing.T) {
	for raw, want := range map[string]float64{"0:13.90": 13.9, "411:50.21": 411*60 + 50.21, "1:02:03.5": 3723.5, "2-01:00:00": 2*86400 + 3600} {
		if got, ok := parsePsTime(raw); !ok || got != want {
			t.Fatalf("%s = %v %v", raw, got, ok)
		}
	}
	procs := parsePs("  5  1  0.0  2048  0:10.50 /x/RuntimeRoot/Applications/MobileSafari.app/MobileSafari -flag\n")
	if len(procs) != 1 || procs[0].cpuSec != 10.5 || procs[0].command != "/x/RuntimeRoot/Applications/MobileSafari.app/MobileSafari -flag" {
		t.Fatalf("procs = %+v", procs)
	}
	v := &vitalsStore{cpuMarks: map[string]cpuMark{}}
	v.cpuPercent("k", 10, 7, 1000)
	if got := v.cpuPercent("k", 11, 7, 3000); got != 50 {
		t.Fatalf("1s of CPU over 2s = %v, want 50", got)
	}
}

func TestIosForegroundProcessPicksNewestAppNotInfrastructure(t *testing.T) {
	out := ` 10     1 0.0 100 0:01.00 launchd_sim /x/Devices/U/data/var/run/launchd_bootstrap.plist
 11    10 0.0 100 0:01.00 /x/RuntimeRoot/System/Library/CoreServices/SpringBoard.app/SpringBoard
 12    10 9.0 100 0:01.00 /x/RuntimeRoot/Applications/PosterBoard.app/PosterBoard
 20    10 1.0 100 0:01.00 /x/RuntimeRoot/Applications/Preferences.app/Preferences
 30    10 1.0 100 0:01.00 /x/data/Containers/Bundle/Application/ABC/Example.app/Example
 31    10 1.0 100 0:01.00 /x/RuntimeRoot/Applications/Health.app/PlugIns/W.appex/W
`
	procs := parsePs(out)
	_, _, pids, ok := deviceUsage(procs, "ios", "U", "")
	if !ok {
		t.Fatal("device tree not found")
	}
	pid, label, found := iosForegroundProcess(procs, pids)
	if !found || pid != 30 || label != "Example" {
		t.Fatalf("got %d %q %v", pid, label, found)
	}
}

func TestVitalsMetadataForPlatform(t *testing.T) {
	iosMeta := vitalsMetadataForPlatform("ios")
	if iosMeta.Scope != "app" || iosMeta.CPUCores <= 0 || iosMeta.CPUNote == "" {
		t.Fatalf("unexpected iOS vitals metadata: %+v", iosMeta)
	}
	androidMeta := vitalsMetadataForPlatform("android")
	if androidMeta.Scope != "emulator" || androidMeta.CPUCores <= 0 || androidMeta.CPUNote == "" {
		t.Fatalf("unexpected Android vitals metadata: %+v", androidMeta)
	}
	if unknown := vitalsMetadataForPlatform("desktop"); unknown.Scope != "" || unknown.CPUCores != 0 {
		t.Fatalf("unexpected unknown platform metadata: %+v", unknown)
	}
}
