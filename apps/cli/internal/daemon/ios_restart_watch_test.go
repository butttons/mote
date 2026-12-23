package daemon

import (
	"reflect"
	"testing"
)

func TestIosUserspaceRestartDetection(t *testing.T) {
	ps := func(pid string) string {
		return " 123 1 /usr/bin/other\n" + pid + " 1 launchd_sim /Users/x/Library/Developer/CoreSimulator/Devices/A0F15074-8291-4759-82DC-3934E1995248/data/var/run/launchd_bootstrap.plist\n"
	}
	tr := &iosRestartTracker{}
	udids := []string{"a0f15074-8291-4759-82dc-3934e1995248"}
	if got := tr.observe(udids, parseLaunchdSimPids(ps("24002"))); len(got) != 0 {
		t.Fatalf("first observation should not report a restart: %v", got)
	}
	if got := tr.observe(udids, parseLaunchdSimPids(ps("24002"))); len(got) != 0 {
		t.Fatalf("same pid is not a restart: %v", got)
	}
	// launchd_sim briefly absent mid-restart: remember the old pid, no report.
	if got := tr.observe(udids, map[string]int{}); len(got) != 0 {
		t.Fatalf("missing pid is not a restart: %v", got)
	}
	if got := tr.observe(udids, parseLaunchdSimPids(ps("25500"))); !reflect.DeepEqual(got, udids) {
		t.Fatalf("expected restart for %v, got %v", udids, got)
	}
}

func TestIosBackboarddRestartDetection(t *testing.T) {
	ps := func(launchdPid, backboardPid string) string {
		lines := " 123 1 /usr/bin/other\n" +
			launchdPid + " 1 launchd_sim /Users/x/Library/Developer/CoreSimulator/Devices/A0F15074-8291-4759-82DC-3934E1995248/data/var/run/launchd_bootstrap.plist\n"
		if backboardPid != "" {
			lines += backboardPid + " " + launchdPid + " /RuntimeRoot/usr/libexec/backboardd\n"
		}
		return lines
	}
	tr := &iosRestartTracker{}
	udids := []string{"a0f15074-8291-4759-82dc-3934e1995248"}
	if got := tr.observeUserspace(udids, parseIosUserspacePids(ps("4772", "4797"))); len(got) != 0 {
		t.Fatalf("first observation should not report a restart: %v", got)
	}
	if got := tr.observeUserspace(udids, parseIosUserspacePids(ps("4772", "4797"))); len(got) != 0 {
		t.Fatalf("same backboardd pid should not report a restart: %v", got)
	}
	// backboardd briefly absent mid-restart: remember the old pid, no report yet.
	if got := tr.observeUserspace(udids, parseIosUserspacePids(ps("4772", ""))); len(got) != 0 {
		t.Fatalf("missing backboardd pid should not report a restart: %v", got)
	}
	if got := tr.observeUserspace(udids, parseIosUserspacePids(ps("4772", "5102"))); !reflect.DeepEqual(got, udids) {
		t.Fatalf("expected backboardd restart for %v, got %v", udids, got)
	}
}
